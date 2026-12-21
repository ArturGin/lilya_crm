package openrouter

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/lilya/practice/internal/analysis"
)

// server returns a fake OpenRouter that records the last request and
// answers with status/body.
func server(t *testing.T, status int, body string, got *map[string]any) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" || r.Header.Get("Authorization") != "Bearer k" {
			t.Errorf("unexpected request %s auth=%q", r.URL.Path, r.Header.Get("Authorization"))
		}
		b, _ := io.ReadAll(r.Body)
		if got != nil {
			_ = json.Unmarshal(b, got)
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return &Client{APIKey: "k", BaseURL: srv.URL}
}

func TestLLMGenerateJSON(t *testing.T) {
	var req map[string]any
	c := server(t, 200, `{"choices":[{"finish_reason":"stop","message":{"content":"`+"```json\\n{\\\"a\\\":1}\\n```"+`"}}],
		"usage":{"prompt_tokens":10,"completion_tokens":5,"cost":0.0012}}`, &req)
	l := &LLM{Client: c, ModelName: "anthropic/claude-haiku-5.5", Effort: "low"}
	resp, err := l.GenerateJSON(context.Background(), analysis.LLMRequest{
		System: "sys", SchemaName: "s", Schema: json.RawMessage(`{"type":"object"}`), MaxTokens: 100,
		Parts: []analysis.Part{{Text: "hello"}, {JPEG: []byte{0xff, 0xd8}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if string(resp.JSON) != `{"a":1}` || resp.Usage.InputTokens != 10 || resp.Usage.CostUSD != 0.0012 {
		t.Fatalf("resp = %s %+v", resp.JSON, resp.Usage)
	}
	msgs := req["messages"].([]any)
	user := msgs[1].(map[string]any)["content"].([]any)
	img := user[1].(map[string]any)["image_url"].(map[string]any)["url"].(string)
	if img != "data:image/jpeg;base64,/9g=" {
		t.Errorf("image part = %q", img)
	}
	if req["response_format"].(map[string]any)["type"] != "json_schema" ||
		req["provider"].(map[string]any)["require_parameters"] != true ||
		req["reasoning"].(map[string]any)["effort"] != "low" {
		t.Errorf("request = %v", req)
	}
}

func TestErrorClassification(t *testing.T) {
	cases := []struct {
		status    int
		body      string
		permanent bool
	}{
		{402, `{"error":{"code":402,"message":"no credits"}}`, true},
		{401, `{"error":{"code":401,"message":"bad key"}}`, true},
		{429, `{"error":{"code":429,"message":"slow down"}}`, false},
		{502, `bad gateway`, false},
		{200, `{"error":{"code":503,"message":"provider down"}}`, false}, // error inside a 200
		{200, `{"choices":[{"finish_reason":"length","message":{"content":"{"}}]}`, true},
	}
	for _, tc := range cases {
		l := &LLM{Client: server(t, tc.status, tc.body, nil), ModelName: "m"}
		_, err := l.GenerateJSON(context.Background(), analysis.LLMRequest{SchemaName: "s", Schema: json.RawMessage(`{}`)})
		if err == nil {
			t.Fatalf("%d %s: expected error", tc.status, tc.body)
		}
		if got := errors.Is(err, analysis.ErrPermanent); got != tc.permanent {
			t.Errorf("%d %s: permanent=%v want %v (%v)", tc.status, tc.body, got, tc.permanent, err)
		}
	}
}

func TestTranscribe(t *testing.T) {
	var req map[string]any
	c := server(t, 200, `{"choices":[{"finish_reason":"stop","message":{"content":
		"{\"language\":\"RU\",\"segments\":[{\"start\":7,\"end\":9,\"text\":\" Потом голубь. \"},{\"start\":-1,\"end\":-2,\"text\":\"Начинаем\"},{\"start\":3,\"end\":4,\"text\":\"  \"}]}"}}]}`, &req)
	path := filepath.Join(t.TempDir(), "chunk.mp3")
	if err := os.WriteFile(path, []byte("ID3"), 0o600); err != nil {
		t.Fatal(err)
	}
	tr := &Transcriber{Client: c, ModelName: "google/gemini-3.1-flash-lite"}
	got, err := tr.Transcribe(context.Background(), path, "ru")
	if err != nil {
		t.Fatal(err)
	}
	if got.Language != "ru" || len(got.Segments) != 2 || got.Segments[0].Text != "Начинаем" ||
		got.Segments[0].Start != 0 || got.Segments[0].End != 0 || got.Text != "Начинаем Потом голубь." {
		t.Fatalf("transcript = %+v", got)
	}
	user := req["messages"].([]any)[1].(map[string]any)["content"].([]any)
	audio := user[len(user)-1].(map[string]any)["input_audio"].(map[string]any)
	if audio["format"] != "mp3" || audio["data"] != "SUQz" {
		t.Errorf("audio part = %v", audio)
	}
}
