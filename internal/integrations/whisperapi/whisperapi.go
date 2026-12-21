// Package whisperapi transcribes audio through any OpenAI-compatible
// POST {BaseURL}/audio/transcriptions endpoint (OpenAI Whisper, Groq,
// self-hosted faster-whisper via speaches, ...). It returns precise
// per-phrase timestamps, unlike LLM-based transcription.
//
// INTEGRATION BOUNDARY — owner-reviewed (see AGENTS.md). Business code uses
// the analysis.Transcriber interface, never this package directly; it is
// wired up only in cmd/lilya. Changes are allowed, but GitHub automatically
// requests review from the owner, and the PR description must explain them.
package whisperapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/lilya/practice/internal/analysis"
)

// Transcriber implements analysis.Transcriber. Works with:
//   - OpenAI          BaseURL=https://api.openai.com/v1   Model=whisper-1
//   - Groq            BaseURL=https://api.groq.com/openai/v1 Model=whisper-large-v3-turbo
//   - speaches (self-hosted faster-whisper) BaseURL=http://whisper:8000/v1 Model=Systran/faster-whisper-small
type Transcriber struct {
	ProviderName   string // label stored with transcripts, e.g. "openai", "groq"
	BaseURL        string
	APIKey         string
	ModelName      string
	Prompt         string // vocabulary hint (Whisper "prompt": ≤ ~224 tokens)
	ResponseFormat string // "verbose_json" (segments) or "json" (text only)
	HTTP           *http.Client
}

func (t *Transcriber) Provider() string { return t.ProviderName }
func (t *Transcriber) Model() string    { return t.ModelName }

func (t *Transcriber) Transcribe(ctx context.Context, audioPath, language string) (*analysis.Transcript, error) {
	body := &bytes.Buffer{}
	mw := multipart.NewWriter(body)
	fields := map[string]string{"model": t.ModelName, "response_format": t.ResponseFormat, "temperature": "0"}
	if fields["response_format"] == "" {
		fields["response_format"] = "verbose_json"
	}
	if language != "" {
		fields["language"] = language
	}
	if t.Prompt != "" {
		fields["prompt"] = t.Prompt
	}
	for k, v := range fields {
		_ = mw.WriteField(k, v)
	}
	if fields["response_format"] == "verbose_json" {
		_ = mw.WriteField("timestamp_granularities[]", "segment")
	}
	fw, err := mw.CreateFormFile("file", filepath.Base(audioPath))
	if err != nil {
		return nil, err
	}
	f, err := os.Open(audioPath)
	if err != nil {
		return nil, err
	}
	_, err = io.Copy(fw, f)
	f.Close()
	if err != nil {
		return nil, err
	}
	if err := mw.Close(); err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(t.BaseURL, "/")+"/audio/transcriptions", body)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", analysis.ErrPermanent, err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if t.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+t.APIKey)
	}
	client := t.HTTP
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Minute} // CPU whisper can be slow
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("transcription request: %w", err) // network: retry
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if resp.StatusCode != http.StatusOK {
		msg := fmt.Errorf("transcription API %s: %s", resp.Status, truncate(string(raw), 400))
		if resp.StatusCode >= 400 && resp.StatusCode < 500 && resp.StatusCode != 408 && resp.StatusCode != 429 {
			return nil, fmt.Errorf("%w: %v", analysis.ErrPermanent, msg)
		}
		return nil, msg
	}

	var parsed struct {
		Text     string             `json:"text"`
		Language string             `json:"language"`
		Segments []analysis.Segment `json:"segments"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("%w: decode transcription response: %v", analysis.ErrPermanent, err)
	}
	out := &analysis.Transcript{Provider: t.ProviderName, Model: t.ModelName, Language: normLang(parsed.Language), Text: strings.TrimSpace(parsed.Text)}
	for _, s := range parsed.Segments {
		s.Text = strings.TrimSpace(s.Text)
		if s.Text != "" {
			out.Segments = append(out.Segments, s)
		}
	}
	return out, nil
}

// normLang maps "russian" → "ru" etc. (verbose_json returns full names).
func normLang(l string) string {
	switch strings.ToLower(l) {
	case "russian":
		return "ru"
	case "english":
		return "en"
	}
	return strings.ToLower(l)
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
