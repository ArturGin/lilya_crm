package telegram

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestClientRedactsToken(t *testing.T) {
	c := &Client{BaseURL: "http://127.0.0.1:1", Token: "123:SECRET"}
	_, err := c.GetMe(context.Background())
	if err == nil || strings.Contains(err.Error(), "SECRET") {
		t.Fatalf("expected a redacted error, got %v", err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"ok":false,"error_code":401,"description":"Unauthorized"}`)
	}))
	defer srv.Close()
	c.BaseURL = srv.URL
	var apiErr *APIError
	if _, err := c.GetMe(context.Background()); !errors.As(err, &apiErr) || apiErr.Code != 401 {
		t.Fatalf("expected APIError 401, got %v", err)
	}
	if c.IsCloud() || !(&Client{}).IsCloud() {
		t.Error("IsCloud")
	}
}

func TestOpenFileLocalPath(t *testing.T) {
	p := filepath.Join(t.TempDir(), "file_0.mov")
	if err := os.WriteFile(p, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	rc, local, err := (&Client{}).OpenFile(context.Background(), File{FilePath: p})
	if err != nil || local != p {
		t.Fatalf("OpenFile: %v %q", err, local)
	}
	rc.Close()
}
