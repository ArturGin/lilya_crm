// Package openrouter calls language models through OpenRouter
// (https://openrouter.ai), one account and API key for every model:
//
//   - Transcriber: an audio-capable model (default Gemini Flash-Lite) writes
//     a timestamped transcript of each audio chunk.
//   - LLM: a multimodal model (default Claude Haiku) answers the tagging
//     prompt with JSON that follows a schema (structured outputs).
//
// INTEGRATION BOUNDARY — owner-reviewed (see AGENTS.md). Business code uses
// the analysis.Transcriber and analysis.LLM interfaces, never this package
// directly; it is wired up only in cmd/lilya. Prompts and schemas belong to
// internal/analysis, not here. Changes are allowed, but GitHub automatically
// requests review from the owner, and the PR description must explain them.
package openrouter

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/lilya/practice/internal/analysis"
)

const DefaultBaseURL = "https://openrouter.ai/api/v1"

// Client sends Chat Completions requests to OpenRouter.
type Client struct {
	APIKey  string
	BaseURL string // default DefaultBaseURL
	// AppURL and AppTitle are optional attribution headers shown in the
	// OpenRouter dashboard.
	AppURL   string
	AppTitle string
	HTTP     *http.Client
}

// ---- request / response wire types (OpenAI-compatible) ----

type chatRequest struct {
	Model          string          `json:"model"`
	Messages       []message       `json:"messages"`
	MaxTokens      int             `json:"max_tokens,omitempty"`
	ResponseFormat *responseFormat `json:"response_format,omitempty"`
	Reasoning      *reasoning      `json:"reasoning,omitempty"`
	Provider       *providerPrefs  `json:"provider,omitempty"`
}

type message struct {
	Role    string `json:"role"`
	Content any    `json:"content"` // string or []contentPart
}

type contentPart struct {
	Type       string      `json:"type"`
	Text       string      `json:"text,omitempty"`
	ImageURL   *imageURL   `json:"image_url,omitempty"`
	InputAudio *inputAudio `json:"input_audio,omitempty"`
}

type imageURL struct {
	URL string `json:"url"`
}

type inputAudio struct {
	Data   string `json:"data"`   // base64
	Format string `json:"format"` // "mp3", "wav", ...
}

type responseFormat struct {
	Type       string     `json:"type"` // "json_schema"
	JSONSchema jsonSchema `json:"json_schema"`
}

type jsonSchema struct {
	Name   string          `json:"name"`
	Strict bool            `json:"strict"`
	Schema json.RawMessage `json:"schema"`
}

type reasoning struct {
	Effort string `json:"effort,omitempty"`
}

type providerPrefs struct {
	// RequireParameters routes only to providers that support every
	// parameter we send (here: structured outputs), instead of silently
	// ignoring the schema.
	RequireParameters bool `json:"require_parameters"`
}

type chatResponse struct {
	ID      string `json:"id"`
	Model   string `json:"model"`
	Choices []struct {
		FinishReason string `json:"finish_reason"`
		Message      struct {
			Content string `json:"content"`
			Refusal string `json:"refusal"`
		} `json:"message"`
	} `json:"choices"`
	Usage struct {
		PromptTokens     int     `json:"prompt_tokens"`
		CompletionTokens int     `json:"completion_tokens"`
		Cost             float64 `json:"cost"`
	} `json:"usage"`
	Error *apiError `json:"error"`
}

type apiError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Meta    json.RawMessage `json:"metadata,omitempty"`
}

// chat sends one request and returns the first choice's text and usage.
// Errors are classified: analysis.ErrPermanent for problems a retry cannot
// fix, plain errors for transient ones (rate limits, outages, network).
func (c *Client) chat(ctx context.Context, req chatRequest) (string, analysis.Usage, error) {
	var usage analysis.Usage
	body, err := json.Marshal(req)
	if err != nil {
		return "", usage, fmt.Errorf("%w: encode request: %v", analysis.ErrPermanent, err)
	}
	base := c.BaseURL
	if base == "" {
		base = DefaultBaseURL
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(base, "/")+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return "", usage, fmt.Errorf("%w: %v", analysis.ErrPermanent, err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+c.APIKey)
	if c.AppURL != "" {
		httpReq.Header.Set("HTTP-Referer", c.AppURL)
	}
	if c.AppTitle != "" {
		httpReq.Header.Set("X-Title", c.AppTitle)
	}
	client := c.HTTP
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Minute}
	}
	resp, err := client.Do(httpReq)
	if err != nil {
		return "", usage, fmt.Errorf("openrouter request: %w", err) // network: retry
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 32<<20))

	var parsed chatResponse
	decodeErr := json.Unmarshal(raw, &parsed)
	// OpenRouter reports some errors with HTTP 200 and an "error" object.
	if parsed.Error != nil {
		code := parsed.Error.Code
		if code == 0 {
			code = resp.StatusCode
		}
		return "", usage, classify(code, parsed.Error.Message)
	}
	if resp.StatusCode != http.StatusOK {
		return "", usage, classify(resp.StatusCode, truncate(string(raw), 400))
	}
	if decodeErr != nil {
		return "", usage, fmt.Errorf("decode openrouter response: %w", decodeErr)
	}
	usage = analysis.Usage{InputTokens: parsed.Usage.PromptTokens, OutputTokens: parsed.Usage.CompletionTokens, CostUSD: parsed.Usage.Cost}
	if len(parsed.Choices) == 0 {
		return "", usage, errors.New("openrouter returned no choices")
	}
	ch := parsed.Choices[0]
	switch ch.FinishReason {
	case "length":
		return "", usage, fmt.Errorf("%w: response truncated (max_tokens)", analysis.ErrPermanent)
	case "content_filter", "refusal":
		return "", usage, fmt.Errorf("%w: model declined the request (%s)", analysis.ErrPermanent, ch.FinishReason)
	case "error":
		return "", usage, errors.New("openrouter: provider error during generation")
	}
	if ch.Message.Refusal != "" {
		return "", usage, fmt.Errorf("%w: model declined the request: %s", analysis.ErrPermanent, truncate(ch.Message.Refusal, 200))
	}
	return ch.Message.Content, usage, nil
}

// classify maps an HTTP/OpenRouter error code to a retryable or permanent error.
func classify(code int, msg string) error {
	err := fmt.Errorf("openrouter %d: %s", code, msg)
	switch code {
	case 408, 429, 500, 502, 503, 504:
		return err // transient: rate limit, timeout, provider outage
	case 402:
		return fmt.Errorf("%w: %v (add credits at openrouter.ai and re-run the analysis)", analysis.ErrPermanent, err)
	default:
		if code >= 400 && code < 500 {
			return fmt.Errorf("%w: %v", analysis.ErrPermanent, err)
		}
		return err
	}
}

// stripFences removes a ```json … ``` wrapper some models add despite
// structured outputs.
func stripFences(s string) string {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "```") {
		return s
	}
	s = strings.TrimPrefix(s, "```")
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[i+1:]
	}
	return strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(s), "```"))
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
