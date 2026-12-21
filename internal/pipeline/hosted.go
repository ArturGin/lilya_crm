package pipeline

// Hosted videos: when a video host (Bunny Stream) is configured, videos are
// stored, encoded and streamed by the host instead of our server.
//
//	server upload (web form, Telegram)      browser upload (TUS, any size)
//	  IngestVideo → video.process             CreateDirectUpload → browser → host
//	  → upload the original to the host       CompleteDirectUpload
//	              ↘                          ↙
//	          video.sync: poll the host until encoded, store the poster,
//	          mark the video ready, start analysis
//	          video.analyze: download a small rendition, run the steps
//
// The host is only reached through the videohost.Host interface.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/lilya/practice/internal/storage"
	"github.com/lilya/practice/internal/store"
	"github.com/lilya/practice/internal/videohost"
	"github.com/lilya/practice/internal/worker"
)

const JobSyncVideo = "video.sync"

// syncTimeout bounds how long we wait for the host to encode a video.
const syncTimeout = 24 * time.Hour

type SyncPayload struct {
	AssetID int64 `json:"asset_id"`
	Since   int64 `json:"since"` // unix time the wait started
}

// ErrNotHosted is returned by the direct-upload methods without a host.
var ErrNotHosted = errors.New("direct uploads need a video host")

func hostErr(err error) error {
	if errors.Is(err, videohost.ErrPermanent) {
		return permanent(err)
	}
	return err
}

// uploadToHost sends a locally stored original to the host, then waits for
// encoding via video.sync. Called by video.process when a host is set.
func (p *Pipeline) uploadToHost(ctx context.Context, log *slog.Logger, asset store.Asset) error {
	if _, _, hosted := asset.HostedID(); !hosted {
		title := asset.OriginalFilename
		if ids, err := p.Store.PostIDsByVideo(ctx, asset.ID); err == nil && len(ids) > 0 {
			if post, err := p.Store.GetPost(ctx, ids[0], 0); err == nil {
				title = post.Title
			}
		}
		id, err := p.Video.Create(ctx, title)
		if err != nil {
			return hostErr(err)
		}
		if err := p.Store.SetAssetHosted(ctx, asset.ID, p.Video.Name(), id); err != nil {
			return err
		}
		h, ext := p.Video.Name(), id
		asset.Host, asset.ExternalID = &h, &ext
	}
	_, id, _ := asset.HostedID()

	src, release, err := p.Storage.LocalPath(ctx, asset.StorageKey)
	if err != nil {
		return permanent(fmt.Errorf("original upload missing: %w", err))
	}
	start := time.Now()
	log.Info("uploading video to host", "host", p.Video.Name(), "video_id", id, "size_mb", mb(asset.SizeBytes))
	err = p.Video.Upload(ctx, id, src)
	release()
	if err != nil {
		return hostErr(err)
	}
	log.Info("video uploaded to host", "took", time.Since(start).Round(time.Second).String())
	// The host keeps the original; drop our copy.
	if err := p.Storage.Delete(ctx, asset.StorageKey); err != nil {
		log.Warn("delete local original", "key", asset.StorageKey, "err", err)
	}
	return p.Worker.Enqueue(ctx, JobSyncVideo, SyncPayload{AssetID: asset.ID, Since: time.Now().Unix()})
}

// CreateDirectUpload registers a video on the host and returns the asset
// (not yet attached to the post) plus what the browser needs to upload it.
func (p *Pipeline) CreateDirectUpload(ctx context.Context, postID int64, uploaderID *int64, filename string, size int64) (store.Asset, videohost.DirectUpload, error) {
	var du videohost.DirectUpload
	if p.Video == nil {
		return store.Asset{}, du, ErrNotHosted
	}
	filename = filepath.Base(filename)
	ext := strings.ToLower(filepath.Ext(filename))
	if !VideoExts[ext] {
		return store.Asset{}, du, ErrUnsupportedVideo
	}
	if size <= 0 {
		return store.Asset{}, du, ErrEmptyFile
	}
	post, err := p.Store.GetPost(ctx, postID, 0)
	if err != nil {
		return store.Asset{}, du, err
	}
	id, err := p.Video.Create(ctx, post.Title)
	if err != nil {
		return store.Asset{}, du, err
	}
	host := p.Video.Name()
	ctype := "video/" + strings.TrimPrefix(ext, ".")
	asset, err := p.Store.CreateAsset(ctx, store.NewAsset{
		Kind: store.AssetVideo, StorageKey: "host:" + host + "/" + id, OriginalFilename: truncateRunes(filename, 255),
		ContentType: ctype, SizeBytes: size, Status: store.AssetUploaded, UploadedBy: uploaderID,
		Host: &host, ExternalID: &id,
	})
	if err != nil {
		_ = p.Video.Delete(ctx, id)
		return store.Asset{}, du, err
	}
	p.Log.Info("direct upload created", "post_id", postID, "asset_id", asset.ID, "host", host, "video_id", id,
		"file", filename, "size_mb", mb(size))
	return asset, p.Video.DirectUpload(id, post.Title, ctype, 24*time.Hour), nil
}

// CompleteDirectUpload attaches a browser-uploaded video to the post
// (replacing the previous one) and starts waiting for the host to encode it.
func (p *Pipeline) CompleteDirectUpload(ctx context.Context, postID, assetID int64) error {
	asset, err := p.Store.AssetByID(ctx, assetID)
	if err != nil {
		return err
	}
	if _, _, hosted := asset.HostedID(); !hosted || asset.Kind != store.AssetVideo {
		return store.ErrNotFound
	}
	oldID, err := p.Store.AttachExistingVideo(ctx, postID, assetID)
	if err != nil {
		return err
	}
	if oldID != nil {
		p.deleteAssets(ctx, []int64{*oldID})
	}
	if err := p.Store.SetAssetStatus(ctx, assetID, store.AssetProcessing, nil); err != nil {
		return err
	}
	p.Log.Info("direct upload completed, waiting for the host to encode", "post_id", postID, "asset_id", assetID,
		"replaced_asset_id", oldID)
	return p.Worker.Enqueue(ctx, JobSyncVideo, SyncPayload{AssetID: assetID, Since: time.Now().Unix()})
}

// ---- video.sync ----

type syncHandler struct{ p *Pipeline }

func (h syncHandler) Handle(ctx context.Context, raw json.RawMessage) error {
	p := h.p
	var in SyncPayload
	if err := json.Unmarshal(raw, &in); err != nil {
		return permanent(err)
	}
	asset, err := p.Store.AssetByID(ctx, in.AssetID)
	if errors.Is(err, store.ErrNotFound) {
		return nil // deleted meanwhile
	}
	if err != nil {
		return err
	}
	_, id, hosted := asset.HostedID()
	if !hosted || p.Video == nil {
		return permanent(errors.New("video is not on a configured video host"))
	}
	log := p.Log.With("asset_id", asset.ID, "video_id", id)
	st, err := p.Video.Status(ctx, id)
	if err != nil {
		return hostErr(err)
	}
	waited := time.Since(time.Unix(in.Since, 0))
	switch st.State {
	case videohost.StateFailed:
		return permanent(errors.New(st.Error))
	case videohost.StateProcessing:
		if waited > syncTimeout {
			return permanent(fmt.Errorf("the video host did not finish encoding within %s", syncTimeout))
		}
		log.Info("video still encoding on host", "progress", st.Progress, "waited", waited.Round(time.Second).String())
		return worker.Later(pollInterval(waited))
	}

	// Ready: keep a copy of the host's thumbnail as our poster image, so
	// cards and the Telegram bot work the same as for local videos.
	var posterID *int64
	if jpg, err := p.Video.FetchThumbnail(ctx, id, st); err == nil && len(jpg) > 0 {
		key := fmt.Sprintf("videos/%s/poster-%s.jpg", storage.NewID(), storage.NewID())
		if n, err := p.Storage.Put(ctx, key, bytesReader(jpg)); err == nil {
			poster, err := p.Store.CreateAsset(ctx, store.NewAsset{
				Kind: store.AssetImage, StorageKey: key, ContentType: "image/jpeg",
				SizeBytes: n, Status: store.AssetReady, OriginalFilename: "poster.jpg",
			})
			if err != nil {
				return err
			}
			posterID = &poster.ID
		}
	} else if err != nil {
		log.Warn("thumbnail download failed", "err", err)
	}
	if err := p.Store.MarkVideoReady(ctx, asset.ID, store.ProcessedVideo{
		PlaybackKey: id, SizeBytes: asset.SizeBytes, DurationSeconds: st.DurationSeconds,
		Width: st.Width, Height: st.Height, PosterAssetID: posterID,
	}); err != nil {
		return err
	}
	return p.videoReady(ctx, log, asset, st.DurationSeconds, st.Width, st.Height, waited)
}

// pollInterval checks often at first (short clips encode in seconds), then
// backs off.
func pollInterval(waited time.Duration) time.Duration {
	switch {
	case waited < 2*time.Minute:
		return 10 * time.Second
	case waited < 15*time.Minute:
		return 30 * time.Second
	default:
		return 2 * time.Minute
	}
}

func (h syncHandler) OnFinalFailure(ctx context.Context, raw json.RawMessage, err error) {
	var in SyncPayload
	if json.Unmarshal(raw, &in) == nil {
		processHandler(h).OnFinalFailure(ctx, mustJSON(ProcessPayload{AssetID: in.AssetID}), err)
	}
}

func mustJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

// fetchHosted downloads a rendition of a hosted video for analysis and
// returns its path and a cleanup function.
func (p *Pipeline) fetchHosted(ctx context.Context, log *slog.Logger, id string) (string, func(), error) {
	if p.Video == nil {
		return "", nil, permanent(errors.New("video is on a video host, but none is configured"))
	}
	st, err := p.Video.Status(ctx, id)
	if err != nil {
		return "", nil, hostErr(err)
	}
	dst := filepath.Join(p.TempDir, "analysis-"+storage.NewID()+".mp4")
	start := time.Now()
	if err := p.Video.FetchForAnalysis(ctx, id, st, dst); err != nil {
		return "", nil, hostErr(err)
	}
	if fi, err := os.Stat(dst); err == nil {
		log.Info("video downloaded for analysis", "size_mb", mb(fi.Size()), "took", time.Since(start).Round(time.Second).String())
	}
	return dst, func() { os.Remove(dst) }, nil
}
