// Package fake provides offline stand-ins for the AI integrations so the
// whole app, analysis included, runs without API keys or network access.
// Select them with TRANSCRIBE_PROVIDER=fake and TAG_PROVIDER=fake.
//
// The fakes return fixed, plausible data (a hip-opening practice). They
// exercise the same code paths as the real providers, so business logic,
// merging, tags and the UI can be developed and tested against them.
//
// INTEGRATION BOUNDARY — owner-reviewed (see AGENTS.md). Business code uses
// the analysis interfaces, never this package directly; it is wired up only
// in cmd/lilya and in tests.
package fake

import (
	"context"
	"encoding/json"
	"fmt"
	"os"

	"github.com/lilya/practice/internal/analysis"
)

// Transcriber implements analysis.Transcriber with a canned transcript.
type Transcriber struct{}

func (Transcriber) Provider() string { return "fake" }
func (Transcriber) Model() string    { return "fake-transcriber" }

func (Transcriber) Transcribe(_ context.Context, audioPath, language string) (*analysis.Transcript, error) {
	if st, err := os.Stat(audioPath); err != nil || st.Size() == 0 {
		return nil, fmt.Errorf("audio chunk missing: %v", err)
	}
	segs := []analysis.Segment{
		{Start: 1, End: 5, Text: "Начинаем в позе ребёнка, спокойно дышим."},
		{Start: 5, End: 10, Text: "Переходим в собаку мордой вниз, вытягиваем спину."},
		{Start: 10, End: 16, Text: "Теперь поза голубя, раскрываем тазобедренные суставы."},
	}
	lang := "ru"
	if language == "en" {
		lang = "en"
		segs = []analysis.Segment{
			{Start: 1, End: 5, Text: "We start in child's pose and breathe calmly."},
			{Start: 5, End: 10, Text: "Move into downward-facing dog and lengthen the spine."},
			{Start: 10, End: 16, Text: "Now pigeon pose, opening the hips."},
		}
	}
	t := &analysis.Transcript{Provider: "fake", Model: "fake-transcriber", Language: lang, Segments: segs}
	for i, s := range segs {
		if i > 0 {
			t.Text += " "
		}
		t.Text += s.Text
	}
	return t, nil
}

// LLM implements analysis.LLM. It ignores the prompt and answers with a
// fixed analysis that satisfies the tagging schema.
type LLM struct{}

func (LLM) Provider() string { return "fake" }
func (LLM) Model() string    { return "fake-llm" }

func (LLM) GenerateJSON(_ context.Context, req analysis.LLMRequest) (*analysis.LLMResponse, error) {
	if req.SchemaName != "practice_analysis" {
		return nil, fmt.Errorf("%w: fake LLM only knows the practice_analysis schema, got %q", analysis.ErrPermanent, req.SchemaName)
	}
	images := 0
	for _, p := range req.Parts {
		if len(p.JPEG) > 0 {
			images++
		}
	}
	res := analysis.Result{
		Summary:      fmt.Sprintf("Тестовый анализ (фейковая модель, кадров: %d). Мягкая практика на раскрытие тазобедренных суставов.", images),
		PracticeType: "хатха",
		Level:        "beginner",
		Intensity:    "low",
		Focus:        []analysis.Emphasis{{Slug: "hip-opening", Primary: true}, {Slug: "relaxation"}},
		BodyAreas:    []analysis.Emphasis{{Slug: "hips", Primary: true}, {Slug: "lower-back"}},
		Poses: []analysis.Pose{
			{Slug: "childs-pose", Name: "Поза ребёнка", NameEN: "Child's pose", Sanskrit: "Balasana", StartSeconds: 1, BodyAreas: []string{"lower-back", "hips"}},
			{Slug: "downward-facing-dog", Name: "Собака мордой вниз", NameEN: "Downward-facing dog", Sanskrit: "Adho Mukha Svanasana", StartSeconds: 5, BodyAreas: []string{"hamstrings", "shoulders"}},
			{Slug: "pigeon", Name: "Голубь", NameEN: "Pigeon", Sanskrit: "Eka Pada Rajakapotasana", StartSeconds: 10, BodyAreas: []string{"hips", "glutes"}},
		},
		Props:    []string{"коврик"},
		Cautions: "Осторожно при травмах колен.",
	}
	b, err := json.Marshal(res)
	if err != nil {
		return nil, err
	}
	return &analysis.LLMResponse{JSON: b, Usage: analysis.Usage{InputTokens: 1000 + 500*images, OutputTokens: 300}}, nil
}
