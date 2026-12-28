package httpapi

import (
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/lilya/practice/internal/analysis"
	"github.com/lilya/practice/internal/config"
	"github.com/lilya/practice/internal/pipeline"
	"github.com/lilya/practice/internal/videohost"
)

// The size limit protects our disk, so it must not apply to direct uploads.
func TestVideoLimitOnlyForServerUploads(t *testing.T) {
	for _, tc := range []struct {
		name string
		host videohost.Host
		want int64
	}{
		{"server", nil, 4 << 30},
		{"direct", struct{ videohost.Host }{}, 0},
	} {
		s := &Server{Cfg: config.Config{MaxVideoBytes: 4 << 30},
			Pipeline: &pipeline.Pipeline{Video: tc.host, Analysis: &analysis.Runner{}}}
		w := httptest.NewRecorder()
		s.publicConfig(w, httptest.NewRequest("GET", "/api/v1/config", nil))
		var got struct {
			Max  int64  `json:"max_video_bytes"`
			Mode string `json:"video_upload"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if got.Max != tc.want || got.Mode != tc.name {
			t.Errorf("%s: got %+v, want limit %d", tc.name, got, tc.want)
		}
	}
}
