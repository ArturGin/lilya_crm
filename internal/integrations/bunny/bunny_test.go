package bunny

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lilya/practice/internal/videohost"
)

// Expected value produced by Bunny's reference implementation (v2.1.0):
// SignUrl("https://token-tester.b-cdn.net/abc123/playlist.m3u8", "SecurityKey", 0, "", true, "/abc123/", "", "", false, &1598024587, 0)
func TestSignDirectoryMatchesReference(t *testing.T) {
	got := signDirectory("https://token-tester.b-cdn.net", "/abc123/playlist.m3u8", "/abc123/", "SecurityKey", 1598024587)
	want := "https://token-tester.b-cdn.net/bcdn_token=HS256-Cni46vWM21hcNK99ywgMnQJr0wRd0lySHVw_ZkkROmk&token_path=%2Fabc123%2F&expires=1598024587/abc123/playlist.m3u8"
	if got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
	if r := redactURL(got); strings.Contains(r, "HS256") || !strings.HasSuffix(r, "/<token>/abc123/playlist.m3u8") {
		t.Errorf("redactURL = %s", r)
	}
}

func TestDirectUploadSignature(t *testing.T) {
	c := &Client{LibraryID: "123", APIKey: "key", now: func() time.Time { return time.Unix(1000, 0) }}
	du := c.DirectUpload("guid-1", "Title", "video/mp4", time.Hour)
	sum := sha256.Sum256([]byte("123" + "key" + "4600" + "guid-1"))
	if du.Headers["AuthorizationSignature"] != hex.EncodeToString(sum[:]) || du.Headers["AuthorizationExpire"] != "4600" ||
		du.Headers["VideoId"] != "guid-1" || du.Headers["LibraryId"] != "123" || du.Endpoint != TUSEndpoint ||
		du.Metadata["filetype"] != "video/mp4" || du.Metadata["title"] != "Title" {
		t.Fatalf("direct upload = %+v", du)
	}
}

func TestAPIAndPlayback(t *testing.T) {
	var uploaded []byte
	mux := http.NewServeMux()
	mux.HandleFunc("POST /library/7/videos", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("AccessKey") != "k" {
			w.WriteHeader(401)
			return
		}
		_, _ = io.WriteString(w, `{"guid":"g1"}`)
	})
	mux.HandleFunc("PUT /library/7/videos/g1", func(w http.ResponseWriter, r *http.Request) {
		uploaded, _ = io.ReadAll(r.Body)
		_, _ = io.WriteString(w, `{"success":true}`)
	})
	mux.HandleFunc("GET /library/7/videos/g1", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"guid":"g1","status":4,"length":61.6,"width":1920,"height":1080,"encodeProgress":100,
			"availableResolutions":"360p,240p,720p,1080p","hasMP4Fallback":true,"thumbnailFileName":"thumbnail_2.jpg"}`)
	})
	mux.HandleFunc("GET /library/7/videos/bad", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"guid":"bad","status":5}`)
	})
	mux.HandleFunc("DELETE /library/7/videos/gone", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(404) })
	mux.HandleFunc("GET /library/7/videos/nokey", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(401)
		_, _ = io.WriteString(w, `{"message":"Unauthorized"}`)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	c := &Client{LibraryID: "7", APIKey: "k", APIBase: srv.URL, CDNHost: "vz-x.b-cdn.net", TokenKey: "tk",
		now: func() time.Time { return time.Unix(1000, 0) }}
	ctx := context.Background()
	id, err := c.Create(ctx, "T")
	if err != nil || id != "g1" {
		t.Fatalf("create: %q %v", id, err)
	}
	src := filepath.Join(t.TempDir(), "v.mp4")
	_ = os.WriteFile(src, []byte("video-bytes"), 0o600)
	if err := c.Upload(ctx, id, src); err != nil || string(uploaded) != "video-bytes" {
		t.Fatalf("upload: %v %q", err, uploaded)
	}
	st, err := c.Status(ctx, id)
	if err != nil || st.State != videohost.StateReady || st.DurationSeconds != 62 || len(st.Renditions) != 4 || st.Renditions[0] != 240 {
		t.Fatalf("status: %+v %v", st, err)
	}
	pb := c.Playback(id, st, time.Hour)
	if !strings.HasPrefix(pb.HLS, "https://vz-x.b-cdn.net/bcdn_token=HS256-") || !strings.HasSuffix(pb.HLS, "&expires=4600/g1/playlist.m3u8") ||
		!strings.HasSuffix(pb.MP4, "/g1/play_720p.mp4") || !strings.HasSuffix(pb.Poster, "/g1/thumbnail_2.jpg") {
		t.Fatalf("playback: %+v", pb)
	}
	if h := mp4Height(st.Renditions, 480, 720, 360); h != 720 {
		t.Errorf("analysis rendition = %d", h)
	}
	if st, _ := c.Status(ctx, "bad"); st.State != videohost.StateFailed {
		t.Errorf("status 5 → %+v", st)
	}
	if err := c.Delete(ctx, "gone"); err != nil {
		t.Errorf("delete of a missing video: %v", err)
	}
	if _, err := c.Status(ctx, "nokey"); !errors.Is(err, videohost.ErrPermanent) {
		t.Errorf("401 should be permanent: %v", err)
	}

	unsigned := &Client{CDNHost: "vz-x.b-cdn.net"}
	if got := unsigned.Playback("g1", videohost.Status{}, time.Hour).HLS; got != "https://vz-x.b-cdn.net/g1/playlist.m3u8" {
		t.Errorf("unsigned HLS = %s", got)
	}
}
