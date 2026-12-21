package analysis

// ─────────────────────────────────────────────────────────────────────────────
// STABLE CONTRACTS — owner-reviewed (see AGENTS.md, .github/CODEOWNERS).
//
// These interfaces are the seam between the business logic in this package
// (what to analyse, prompts, vocabularies, merge rules) and the external
// services that do the work (internal/integrations/...). Business code
// depends only on these types; integrations implement them.
//
// Changing a signature here means changing every integration and fake, so
// prefer adding a new optional field over changing an existing one. Edits
// are allowed, but GitHub automatically requests review from the owner.
// ─────────────────────────────────────────────────────────────────────────────

import (
	"context"
	"encoding/json"
)

// Step is one pluggable analysis stage. To add a new tool, model or approach
// (pose estimation, another LLM, a human-review import, ...), implement Step
// and register it in cmd/lilya — nothing else needs to change.
type Step interface {
	Info() StepInfo
	Run(ctx context.Context, sc *StepContext) (*StepOutput, error)
}

// Transcriber turns an audio file into text with timestamps.
// Implementations: internal/integrations/openrouter (an audio-capable LLM),
// internal/integrations/whisperapi (any OpenAI-compatible Whisper endpoint)
// and internal/integrations/fake (canned text for development and tests).
//
// Errors: wrap failures that retrying cannot fix (bad key, unsupported input)
// with ErrPermanent; anything else is retried with the job.
type Transcriber interface {
	Provider() string
	Model() string
	// Transcribe transcribes one audio file (an MP3 chunk of the video).
	// Segment times are relative to the start of that file. language is a
	// hint such as "ru"; "" means auto-detect.
	Transcribe(ctx context.Context, audioPath, language string) (*Transcript, error)
}

// LLM sends a multimodal prompt (text and images) to a language model and
// returns a JSON document that matches the requested schema.
// Implementations: internal/integrations/openrouter and
// internal/integrations/fake.
//
// Errors: wrap failures that retrying cannot fix (bad key, refusal,
// truncated output, unsupported request) with ErrPermanent; anything else is
// retried with the job.
type LLM interface {
	Provider() string
	Model() string
	GenerateJSON(ctx context.Context, req LLMRequest) (*LLMResponse, error)
}

// LLMRequest is a single-turn request: a system prompt plus one user message
// made of ordered parts.
type LLMRequest struct {
	System     string
	Parts      []Part
	SchemaName string          // short identifier, e.g. "practice_analysis"
	Schema     json.RawMessage // JSON Schema the answer must follow
	MaxTokens  int             // upper bound for the answer (0 = provider default)
}

// Part is one piece of the user message: text, or a JPEG image when JPEG is set.
type Part struct {
	Text string
	JPEG []byte
}

// LLMResponse is the model's answer.
type LLMResponse struct {
	JSON  []byte // the JSON document (no markdown fences)
	Usage Usage
}

// TranscriptCache stores transcripts per asset so re-analysis does not pay
// for transcription again.
type TranscriptCache interface {
	GetTranscript(ctx context.Context, assetID int64, provider, model string) (*Transcript, error)
	PutTranscript(ctx context.Context, assetID int64, t *Transcript) error
}
