// Package bunny stores, encodes and streams videos with Bunny Stream
// (https://bunny.net/stream/). It implements videohost.Host.
//
// How it is used: the server (or the admin's browser, via TUS) uploads the
// source; Bunny encodes HLS renditions plus MP4 fallbacks; members watch the
// HLS stream from Bunny's CDN through URLs signed with the library's CDN
// token key, so links expire and can't be shared for long. Analysis
// downloads a small MP4 rendition.
//
// Bunny library settings this code expects (see "Video hosting" in README.md):
//   - "MP4 fallback" enabled (otherwise analysis falls back to the original),
//   - "CDN token authentication" enabled, with its key in BUNNY_TOKEN_KEY,
//   - allowed referrers / direct play as you prefer.
//
// INTEGRATION BOUNDARY — owner-reviewed (see AGENTS.md). Business code uses
// the videohost.Host interface, never this package directly; it is wired up
// only in cmd/lilya. Changes are allowed, but GitHub automatically requests
// review from the owner, and the PR description must explain them.
package bunny

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/lilya/practice/internal/videohost"
)

const (
	DefaultAPIBase = "https://video.bunnycdn.com"
	TUSEndpoint    = "https://video.bunnycdn.com/tusupload"
)

// Client implements videohost.Host for one Bunny Stream library.
type Client struct {
	LibraryID string
	APIKey    string // the library's API key (Stream → API)
	CDNHost   string // pull zone hostname, e.g. vz-1234abcd-567.b-cdn.net
	TokenKey  string // CDN token authentication key; "" = unsigned URLs
	APIBase   string // default DefaultAPIBase (tests override)
	HTTP      *http.Client
	now       func() time.Time
}

var _ videohost.Host = (*Client)(nil)

func (c *Client) Name() string { return "bunny" }

func (c *Client) Origins() []string {
	return []string{"https://" + c.CDNHost, "https://video.bunnycdn.com"}
}

func (c *Client) clock() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

func (c *Client) client() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: 0} // uploads/downloads can be long; callers pass deadlines via ctx
}

func (c *Client) api(path string) string {
	base := c.APIBase
	if base == "" {
		base = DefaultAPIBase
	}
	return strings.TrimRight(base, "/") + "/library/" + c.LibraryID + path
}

// do sends an API request and decodes a JSON answer into out (if non-nil).
func (c *Client) do(ctx context.Context, method, url string, body io.Reader, size int64, contentType string, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return fmt.Errorf("%w: %v", videohost.ErrPermanent, err)
	}
	req.Header.Set("AccessKey", c.APIKey)
	req.Header.Set("Accept", "application/json")
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if size >= 0 && body != nil {
		req.ContentLength = size
	}
	resp, err := c.client().Do(req)
	if err != nil {
		return fmt.Errorf("bunny %s: %w", method, err) // network: retry
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 300 {
		return classify(resp.StatusCode, method, raw)
	}
	if out != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("bunny: decode response: %w", err)
		}
	}
	return nil
}

func classify(code int, method string, raw []byte) error {
	var body struct {
		Message string `json:"message"`
		Title   string `json:"title"`
	}
	_ = json.Unmarshal(raw, &body)
	msg := body.Message
	if msg == "" {
		msg = body.Title
	}
	if msg == "" {
		msg = truncate(string(raw), 300)
	}
	err := fmt.Errorf("bunny %s: HTTP %d: %s", method, code, msg)
	if code >= 400 && code < 500 && code != 408 && code != 429 {
		return fmt.Errorf("%w: %v", videohost.ErrPermanent, err)
	}
	return err
}

func (c *Client) Create(ctx context.Context, title string) (string, error) {
	body, _ := json.Marshal(map[string]any{"title": title})
	var out struct {
		GUID string `json:"guid"`
	}
	if err := c.do(ctx, http.MethodPost, c.api("/videos"), bytes.NewReader(body), int64(len(body)), "application/json", &out); err != nil {
		return "", err
	}
	if out.GUID == "" {
		return "", errors.New("bunny: create video returned no guid")
	}
	return out.GUID, nil
}

func (c *Client) Upload(ctx context.Context, id, path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	return c.do(ctx, http.MethodPut, c.api("/videos/"+id), f, st.Size(), "application/octet-stream", nil)
}

func (c *Client) Delete(ctx context.Context, id string) error {
	err := c.do(ctx, http.MethodDelete, c.api("/videos/"+id), nil, -1, "", nil)
	if err != nil && strings.Contains(err.Error(), "HTTP 404") {
		return nil
	}
	return err
}

// DirectUpload signs a TUS upload: SHA256(library_id + api_key + expiration_time + video_id).
func (c *Client) DirectUpload(id, title, filetype string, ttl time.Duration) videohost.DirectUpload {
	exp := c.clock().Add(ttl)
	expires := strconv.FormatInt(exp.Unix(), 10)
	sum := sha256.Sum256([]byte(c.LibraryID + c.APIKey + expires + id))
	return videohost.DirectUpload{
		Endpoint: TUSEndpoint,
		Headers: map[string]string{
			"AuthorizationSignature": hex.EncodeToString(sum[:]),
			"AuthorizationExpire":    expires,
			"VideoId":                id,
			"LibraryId":              c.LibraryID,
		},
		Metadata:  map[string]string{"filetype": filetype, "title": title},
		ExpiresAt: exp,
	}
}

// video is the subset of Bunny's video object we use.
type video struct {
	GUID                 string  `json:"guid"`
	Status               int     `json:"status"`
	Length               float64 `json:"length"`
	Width                int     `json:"width"`
	Height               int     `json:"height"`
	EncodeProgress       int     `json:"encodeProgress"`
	AvailableResolutions string  `json:"availableResolutions"`
	HasMP4Fallback       bool    `json:"hasMP4Fallback"`
	HasOriginal          bool    `json:"hasOriginal"`
	ThumbnailFileName    string  `json:"thumbnailFileName"`
}

// Bunny video statuses.
const (
	statusCreated       = 0
	statusUploaded      = 1
	statusProcessing    = 2
	statusTranscoding   = 3
	statusFinished      = 4
	statusError         = 5
	statusUploadFailed  = 6
	statusJitSegmenting = 7
	statusJitPlaylists  = 8
)

func (c *Client) Status(ctx context.Context, id string) (videohost.Status, error) {
	var v video
	if err := c.do(ctx, http.MethodGet, c.api("/videos/"+id), nil, -1, "", &v); err != nil {
		return videohost.Status{}, err
	}
	st := videohost.Status{
		State:           videohost.StateProcessing,
		Progress:        v.EncodeProgress,
		DurationSeconds: int(v.Length + 0.5),
		Width:           v.Width,
		Height:          v.Height,
		Renditions:      parseResolutions(v.AvailableResolutions),
		Extra: map[string]string{
			"thumbnail": v.ThumbnailFileName,
			"mp4":       strconv.FormatBool(v.HasMP4Fallback),
			"original":  strconv.FormatBool(v.HasOriginal),
		},
	}
	switch v.Status {
	case statusFinished:
		st.State = videohost.StateReady
		st.Progress = 100
	case statusError:
		st.State, st.Error = videohost.StateFailed, "Bunny could not encode the video"
	case statusUploadFailed:
		st.State, st.Error = videohost.StateFailed, "upload to Bunny failed"
	}
	return st, nil
}

// parseResolutions turns "240p,360p,720p" into [240 360 720].
func parseResolutions(s string) []int {
	var out []int
	for _, p := range strings.Split(s, ",") {
		if n, err := strconv.Atoi(strings.TrimSuffix(strings.TrimSpace(p), "p")); err == nil && n > 0 {
			out = append(out, n)
		}
	}
	slices.Sort(out)
	return out
}

// mp4Height picks the MP4 fallback rendition to use: the preferred heights
// in order, else the closest available. Bunny creates MP4 fallbacks up to
// 720p for the renditions it encodes.
func mp4Height(renditions []int, prefer ...int) int {
	for _, h := range prefer {
		if slices.Contains(renditions, h) {
			return h
		}
	}
	best := 0
	for _, h := range renditions {
		if h <= 720 && h > best {
			best = h
		}
	}
	return best
}

func (c *Client) Playback(id string, st videohost.Status, ttl time.Duration) videohost.Playback {
	exp := c.clock().Add(ttl)
	pb := videohost.Playback{HLS: c.signed(id, "playlist.m3u8", exp), ExpiresAt: exp}
	if st.Extra["mp4"] == "true" {
		if h := mp4Height(st.Renditions, 720, 480, 360); h > 0 {
			pb.MP4 = c.signed(id, fmt.Sprintf("play_%dp.mp4", h), exp)
		}
	}
	if t := st.Extra["thumbnail"]; t != "" {
		pb.Poster = c.signed(id, t, exp)
	}
	return pb
}

func (c *Client) FetchForAnalysis(ctx context.Context, id string, st videohost.Status, dst string) error {
	exp := c.clock().Add(6 * time.Hour)
	var url string
	if h := mp4Height(st.Renditions, 480, 720, 360); st.Extra["mp4"] == "true" && h > 0 {
		url = c.signed(id, fmt.Sprintf("play_%dp.mp4", h), exp) // ~480p is plenty for frames and audio
	} else if st.Extra["original"] == "true" {
		url = c.signed(id, "original", exp)
	} else {
		return fmt.Errorf("%w: no downloadable rendition (enable MP4 fallback or keep originals in the Bunny library)", videohost.ErrPermanent)
	}
	return c.download(ctx, url, dst)
}

func (c *Client) FetchThumbnail(ctx context.Context, id string, st videohost.Status) ([]byte, error) {
	name := st.Extra["thumbnail"]
	if name == "" {
		name = "thumbnail.jpg"
	}
	var buf bytes.Buffer
	if err := c.get(ctx, c.signed(id, name, c.clock().Add(time.Hour)), &buf, 10<<20); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func (c *Client) download(ctx context.Context, url, dst string) error {
	f, err := os.Create(dst)
	if err != nil {
		return err
	}
	if err := c.get(ctx, url, f, -1); err != nil {
		f.Close()
		os.Remove(dst)
		return err
	}
	return f.Close()
}

// get streams a CDN URL into w (at most limit bytes when limit > 0).
func (c *Client) get(ctx context.Context, url string, w io.Writer, limit int64) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := c.client().Do(req)
	if err != nil {
		return fmt.Errorf("bunny CDN: %w", redact(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		// 403 usually means a wrong BUNNY_TOKEN_KEY; 404 a missing rendition.
		// Both may be transient right after encoding, so let the job retry.
		return fmt.Errorf("bunny CDN: HTTP %d for %s", resp.StatusCode, redactURL(url))
	}
	var r io.Reader = resp.Body
	if limit > 0 {
		r = io.LimitReader(resp.Body, limit)
	}
	_, err = io.Copy(w, r)
	return err
}

// signed returns the CDN URL of a file in the video's folder. With a token
// key it carries a directory token for /{id}/, so an HLS playlist's relative
// segment URLs are authorised by the same token.
func (c *Client) signed(id, file string, expires time.Time) string {
	path := "/" + id + "/" + file
	if c.TokenKey == "" {
		return "https://" + c.CDNHost + path
	}
	return signDirectory("https://"+c.CDNHost, path, "/"+id+"/", c.TokenKey, expires.Unix())
}

func redactURL(u string) string {
	if i := strings.Index(u, "/bcdn_token="); i >= 0 {
		if j := strings.Index(u[i+1:], "/"); j >= 0 {
			return u[:i] + "/<token>" + u[i+1+j:]
		}
	}
	return u
}

func redact(err error) error { return errors.New(redactURL(err.Error())) }

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
