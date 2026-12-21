package httpapi

import (
	"errors"
	"net/http"
	"time"

	"github.com/lilya/practice/internal/pipeline"
	"github.com/lilya/practice/internal/store"
	"github.com/lilya/practice/internal/videohost"
)

// playbackTTL is how long signed streaming URLs stay valid. Long enough to
// watch a class with pauses; the page fetches fresh URLs on every load.
const playbackTTL = 6 * time.Hour

// playback returns signed streaming URLs for a ready hosted video, or nil
// for videos served by this server.
func (s *Server) playback(a store.Asset) *videohost.Playback {
	host, id, ok := a.HostedID()
	if !ok || a.Status != store.AssetReady || s.Pipeline.Video == nil || s.Pipeline.Video.Name() != host {
		return nil
	}
	pb := s.Pipeline.Video.Playback(id, videohost.Status{}, playbackTTL)
	return &pb
}

// addPlayback fills in the post video's streaming URLs (hosted videos).
func (s *Server) addPlayback(p *store.PostDetail) {
	if p.Video == nil {
		return
	}
	if pb := s.playback(*p.Video); pb != nil {
		p.Video.Playback = pb
	}
}

// adminCreateVideoUpload registers a video on the host and returns what the
// browser needs to upload the file there directly (TUS).
// Body: {"filename": "class.mp4", "size": 123456789}.
func (s *Server) adminCreateVideoUpload(w http.ResponseWriter, r *http.Request) {
	u, _ := userFrom(r.Context())
	id, ok := idParam(w, r, "id")
	if !ok {
		return
	}
	var in struct {
		Filename string `json:"filename"`
		Size     int64  `json:"size"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if in.Size > s.Cfg.MaxVideoBytes {
		writeError(w, http.StatusRequestEntityTooLarge, "too_large", "file is too large")
		return
	}
	asset, upload, err := s.Pipeline.CreateDirectUpload(r.Context(), id, &u.ID, in.Filename, in.Size)
	switch {
	case errors.Is(err, pipeline.ErrNotHosted):
		writeError(w, http.StatusConflict, "not_supported", "direct uploads are not configured; upload to /video")
	case errors.Is(err, pipeline.ErrUnsupportedVideo):
		writeError(w, http.StatusBadRequest, "unsupported_type", err.Error())
	case errors.Is(err, pipeline.ErrEmptyFile):
		writeError(w, http.StatusBadRequest, "bad_upload", err.Error())
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "post not found")
	case errors.Is(err, videohost.ErrPermanent): // e.g. wrong API key or library id
		s.Log.Error("video host rejected the upload", "post_id", id, "err", err)
		writeError(w, http.StatusBadGateway, "video_host_error", "the video host rejected the request; check its settings")
	case err != nil:
		s.internalError(w, r, err)
	default:
		writeJSON(w, http.StatusCreated, map[string]any{"asset_id": asset.ID, "upload": upload})
	}
}

// adminCompleteVideoUpload is called by the browser once the TUS upload has
// finished: the video replaces the post's previous one and encoding is tracked.
func (s *Server) adminCompleteVideoUpload(w http.ResponseWriter, r *http.Request) {
	id, ok := idParam(w, r, "id")
	if !ok {
		return
	}
	assetID, ok := idParam(w, r, "assetId")
	if !ok {
		return
	}
	err := s.Pipeline.CompleteDirectUpload(r.Context(), id, assetID)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "post or upload not found")
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	s.writeAdminPost(w, r, id, http.StatusAccepted)
}
