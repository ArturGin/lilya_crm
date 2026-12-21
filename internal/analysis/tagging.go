package analysis

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// TagStep asks a language model for the final structured analysis from the
// transcript (what the teacher says), sampled frames (what is shown) and the
// findings of earlier steps (as hints it may confirm or reject). Its output
// refines (replaces) earlier findings.
//
// Which model and provider answer is decided by the LLM implementation wired
// in cmd/lilya; this step only decides what to ask (see prompts.go).
type TagStep struct {
	LLM           LLM
	Lang          string
	UseFrames     bool
	UseTranscript bool
	MaxFrames     int
	FrameWidth    int
}

func (t *TagStep) Info() StepInfo {
	var uses []string
	if t.UseTranscript {
		uses = append(uses, "transcript")
	}
	if t.UseFrames {
		uses = append(uses, "frames")
	}
	uses = append(uses, "hints")
	return StepInfo{
		Name:        "tagging",
		Title:       "AI tagging",
		Description: "A language model reads the transcript and looks at frames sampled from the video, checks earlier findings, and writes the summary, focus, body areas and pose list.",
		Provider:    t.LLM.Provider(),
		Model:       t.LLM.Model(),
		Uses:        uses,
		Produces:    []string{"summary", "tags"},
	}
}

func (t *TagStep) Run(ctx context.Context, sc *StepContext) (*StepOutput, error) {
	hasTranscript := t.UseTranscript && !sc.Transcript.Empty()
	if !hasTranscript && !t.UseFrames {
		return nil, skipf("no transcript and frames are disabled")
	}

	parts := []Part{{Text: describePractice(sc, hasTranscript, t.UseFrames)}}
	if hasTranscript {
		parts = append(parts, Part{Text: "<transcript>\n" + sc.Transcript.ForPrompt() + "</transcript>"})
	}
	if hints := describeHints(sc.Current); hints != "" {
		parts = append(parts, Part{Text: hints})
	}
	nFrames := 0
	if t.UseFrames {
		frames, err := sc.Frames(ctx, t.MaxFrames, t.FrameWidth)
		if err != nil {
			return nil, err
		}
		nFrames = len(frames)
		for _, f := range frames {
			parts = append(parts,
				Part{Text: fmt.Sprintf("Frame at %s (%d s):", fmtClock(int(f.AtSeconds)), int(f.AtSeconds))},
				Part{JPEG: f.JPEG},
			)
		}
	}
	parts = append(parts, Part{Text: "Analyse the practice now and answer with the JSON object."})

	log := sc.Logger()
	log.Info("calling LLM", "provider", t.LLM.Provider(), "model", t.LLM.Model(), "transcript", hasTranscript, "frames", nFrames)
	t0 := time.Now()
	resp, err := t.LLM.GenerateJSON(ctx, LLMRequest{
		System:     tagSystemPrompt(t.Lang),
		Parts:      parts,
		SchemaName: "practice_analysis",
		Schema:     json.RawMessage(resultSchema()),
		MaxTokens:  32000,
	})
	if err != nil {
		return nil, err
	}
	log.Info("LLM responded", "input_tokens", resp.Usage.InputTokens, "output_tokens", resp.Usage.OutputTokens,
		"cost_usd", resp.Usage.CostUSD, "took", time.Since(t0).Round(time.Millisecond).String())

	var res Result
	if err := json.Unmarshal(resp.JSON, &res); err != nil {
		return nil, fmt.Errorf("decode analysis JSON: %w", err) // transient: a retry usually returns valid JSON
	}
	var used []string
	if hasTranscript {
		used = append(used, "transcript")
	}
	if nFrames > 0 {
		used = append(used, fmt.Sprintf("%d frames", nFrames))
	}
	return &StepOutput{Result: &res, Mode: Refine, Usage: resp.Usage, Note: "used " + strings.Join(used, " + ")}, nil
}
