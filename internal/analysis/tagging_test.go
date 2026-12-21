package analysis_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/lilya/practice/internal/analysis"
	"github.com/lilya/practice/internal/integrations/fake"
)

// recordingLLM wraps the fake LLM and keeps the last request.
type recordingLLM struct {
	fake.LLM
	req analysis.LLMRequest
}

func (r *recordingLLM) GenerateJSON(ctx context.Context, req analysis.LLMRequest) (*analysis.LLMResponse, error) {
	r.req = req
	return r.LLM.GenerateJSON(ctx, req)
}

func TestTagStepBuildsPromptAndParsesResult(t *testing.T) {
	llm := &recordingLLM{}
	step := &analysis.TagStep{LLM: llm, Lang: "ru", UseTranscript: true}
	sc := &analysis.StepContext{
		Title: "Утренняя практика", DurationSeconds: 1800, Lang: "ru",
		Transcript: &analysis.Transcript{Text: "Поза голубя", Segments: []analysis.Segment{{Start: 65, End: 70, Text: "Поза голубя"}}},
		Current:    analysis.Result{Poses: []analysis.Pose{{Slug: "pigeon", Sources: []string{"keywords"}}}},
	}
	out, err := step.Run(context.Background(), sc)
	if err != nil {
		t.Fatal(err)
	}
	if out.Mode != analysis.Refine || out.Result == nil || len(out.Result.Poses) != 3 || out.Note != "used transcript" {
		t.Fatalf("output = %+v", out)
	}
	var prompt strings.Builder
	for _, p := range llm.req.Parts {
		prompt.WriteString(p.Text + "\n")
	}
	for _, want := range []string{"Утренняя практика", "30:00", "[1:05] Поза голубя", "pose pigeon at 0:00 (from keywords)", "answer with the JSON object"} {
		if !strings.Contains(prompt.String(), want) {
			t.Errorf("prompt is missing %q:\n%s", want, prompt.String())
		}
	}
	if !json.Valid(llm.req.Schema) || llm.req.SchemaName != "practice_analysis" || !strings.Contains(llm.req.System, "Russian") {
		t.Errorf("request = %+v", llm.req)
	}
}

func TestTagStepSkipsWithoutInputs(t *testing.T) {
	step := &analysis.TagStep{LLM: fake.LLM{}, UseTranscript: true}
	if _, err := step.Run(context.Background(), &analysis.StepContext{}); err == nil || !strings.Contains(err.Error(), "no transcript") {
		t.Fatalf("expected skip, got %v", err)
	}
}

func TestLegacyClaudeStepName(t *testing.T) {
	r, err := analysis.NewRunner([]analysis.Step{analysis.KeywordStep{}, &analysis.TagStep{LLM: fake.LLM{}}}, []string{"keywords", "claude"})
	if err != nil {
		t.Fatal(err)
	}
	if d := r.Defaults(); len(d) != 2 || d[1] != "tagging" {
		t.Fatalf("defaults = %v", d)
	}
	steps, err := r.Resolve([]string{"claude"})
	if err != nil || len(steps) != 1 || steps[0].Info().Name != "tagging" {
		t.Fatalf("resolve(claude) = %v, %v", steps, err)
	}
}
