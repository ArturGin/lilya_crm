package openrouter

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"

	"github.com/lilya/practice/internal/analysis"
)

// DefaultTagModel is the model used for tagging when TAG_MODEL is not set.
const DefaultTagModel = "anthropic/claude-haiku-5.5"

// LLM implements analysis.LLM with structured outputs.
type LLM struct {
	Client    *Client
	ModelName string
	// Effort is the optional reasoning effort ("low", "medium", "high", ...).
	// Empty leaves the model's default.
	Effort string
}

func (l *LLM) Provider() string { return "openrouter" }
func (l *LLM) Model() string    { return l.ModelName }

func (l *LLM) GenerateJSON(ctx context.Context, req analysis.LLMRequest) (*analysis.LLMResponse, error) {
	parts := make([]contentPart, 0, len(req.Parts))
	for _, p := range req.Parts {
		if len(p.JPEG) > 0 {
			parts = append(parts, contentPart{Type: "image_url", ImageURL: &imageURL{
				URL: "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(p.JPEG),
			}})
			continue
		}
		parts = append(parts, contentPart{Type: "text", Text: p.Text})
	}
	cr := chatRequest{
		Model: l.ModelName,
		Messages: []message{
			{Role: "system", Content: req.System},
			{Role: "user", Content: parts},
		},
		MaxTokens: req.MaxTokens,
		ResponseFormat: &responseFormat{Type: "json_schema", JSONSchema: jsonSchema{
			Name: req.SchemaName, Strict: true, Schema: req.Schema,
		}},
		Provider: &providerPrefs{RequireParameters: true},
	}
	if l.Effort != "" {
		cr.Reasoning = &reasoning{Effort: l.Effort}
	}
	text, usage, err := l.Client.chat(ctx, cr)
	if err != nil {
		return nil, err
	}
	out := []byte(stripFences(text))
	if !json.Valid(out) {
		return nil, fmt.Errorf("model returned invalid JSON: %s", truncate(string(out), 200)) // transient: retry
	}
	return &analysis.LLMResponse{JSON: out, Usage: usage}, nil
}
