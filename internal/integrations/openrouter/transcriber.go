package openrouter

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/lilya/practice/internal/analysis"
)

// DefaultTranscribeModel is the audio-capable model used when
// TRANSCRIBE_MODEL is not set.
const DefaultTranscribeModel = "google/gemini-3.1-flash-lite"

// Transcriber implements analysis.Transcriber by sending each audio chunk to
// an audio-capable chat model and asking for timestamped segments as JSON.
// Timestamps come from the model, so they are approximate (usually within a
// few seconds), unlike a dedicated Whisper endpoint.
type Transcriber struct {
	Client    *Client
	ModelName string
	// Prompt is an optional vocabulary hint (pose names etc.) that helps the
	// model spell domain terms.
	Prompt string
}

func (t *Transcriber) Provider() string { return "openrouter" }
func (t *Transcriber) Model() string    { return t.ModelName }

const transcribeInstructions = `You are a precise speech-to-text engine. Transcribe everything spoken in the audio verbatim, in the language it is spoken. Do not translate, summarise, correct or add anything. Skip silence and music.

Split the transcript into segments of one phrase or sentence each (usually 2–15 seconds). For every segment give start and end in seconds from the beginning of this audio file, as accurately as you can. If nothing is spoken, return an empty segments list.`

func transcriptSchema() json.RawMessage {
	b, _ := json.Marshal(map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"required":             []string{"language", "segments"},
		"properties": map[string]any{
			"language": map[string]any{"type": "string", "description": "ISO 639-1 code of the spoken language, e.g. ru"},
			"segments": map[string]any{
				"type": "array",
				"items": map[string]any{
					"type":                 "object",
					"additionalProperties": false,
					"required":             []string{"start", "end", "text"},
					"properties": map[string]any{
						"start": map[string]any{"type": "number"},
						"end":   map[string]any{"type": "number"},
						"text":  map[string]any{"type": "string"},
					},
				},
			},
		},
	})
	return b
}

func (t *Transcriber) Transcribe(ctx context.Context, audioPath, language string) (*analysis.Transcript, error) {
	data, err := os.ReadFile(audioPath)
	if err != nil {
		return nil, err
	}
	format := strings.TrimPrefix(strings.ToLower(filepath.Ext(audioPath)), ".")
	if format == "" {
		format = "mp3"
	}
	var hint strings.Builder
	if language != "" {
		fmt.Fprintf(&hint, "The audio is most likely in language %q. ", language)
	}
	if t.Prompt != "" {
		hint.WriteString("Context and vocabulary that may occur (use these spellings): " + t.Prompt)
	}
	userParts := []contentPart{}
	if hint.Len() > 0 {
		userParts = append(userParts, contentPart{Type: "text", Text: hint.String()})
	}
	userParts = append(userParts, contentPart{Type: "input_audio", InputAudio: &inputAudio{
		Data: base64.StdEncoding.EncodeToString(data), Format: format,
	}})

	text, _, err := t.Client.chat(ctx, chatRequest{
		Model: t.ModelName,
		Messages: []message{
			{Role: "system", Content: transcribeInstructions},
			{Role: "user", Content: userParts},
		},
		MaxTokens: 32000,
		ResponseFormat: &responseFormat{Type: "json_schema", JSONSchema: jsonSchema{
			Name: "transcript", Strict: true, Schema: transcriptSchema(),
		}},
		Provider: &providerPrefs{RequireParameters: true},
	})
	if err != nil {
		return nil, err
	}
	var parsed struct {
		Language string             `json:"language"`
		Segments []analysis.Segment `json:"segments"`
	}
	if err := json.Unmarshal([]byte(stripFences(text)), &parsed); err != nil {
		return nil, fmt.Errorf("decode transcript JSON: %w", err) // transient: retry
	}
	return buildTranscript(t.ModelName, language, parsed.Language, parsed.Segments), nil
}

// buildTranscript cleans model-produced segments (order, negative or
// inverted times, blanks) and joins them into the full text.
func buildTranscript(model, hintLang, gotLang string, segs []analysis.Segment) *analysis.Transcript {
	out := &analysis.Transcript{Provider: "openrouter", Model: model, Language: strings.ToLower(strings.TrimSpace(gotLang))}
	if out.Language == "" {
		out.Language = hintLang
	}
	sort.SliceStable(segs, func(i, j int) bool { return segs[i].Start < segs[j].Start })
	var texts []string
	for _, s := range segs {
		s.Text = strings.TrimSpace(s.Text)
		if s.Text == "" {
			continue
		}
		s.Start = max(s.Start, 0)
		if s.End < s.Start {
			s.End = s.Start
		}
		out.Segments = append(out.Segments, s)
		texts = append(texts, s.Text)
	}
	out.Text = strings.Join(texts, " ")
	return out
}
