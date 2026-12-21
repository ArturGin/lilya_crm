package analysis

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Prompts and the output schema of the tagging step. This is business logic:
// edit the wording, add fields or tighten rules here. The integration that
// calls the model (internal/integrations/openrouter) only transports them.
//
// If you add a field to the schema, also add it to Result (analysis.go) and,
// if members should see it, to the web UI.

// tagSystemPrompt tells the model who it is and how to fill each field.
func tagSystemPrompt(lang string) string {
	language := "Russian (use the names Russian-speaking yoga teachers commonly use)"
	if lang == "en" {
		language = "English"
	}
	return `You are an experienced yoga and movement teacher who catalogues recorded practices for a members-only video library. Students use your analysis to find practices by what they work on (e.g. hip opening, backbends, chest opening) and by the poses included, so accuracy matters more than completeness.

You may receive the teacher's spoken instructions as a transcript, still frames sampled from the video, and findings from earlier automatic steps. Use the transcript for what the teacher names and intends; use the frames to confirm what is actually practised. Work out what the practice actually does.

How to fill the fields:
- summary: 2–4 sentences for students: what the practice focuses on, how it is structured (warm-up, main part, final relaxation), and who it suits. No marketing language.
- practice_type: a short label such as "hatha", "vinyasa", "yin", "stretching", "joint mobility", "strength", "breathwork".
- focus and body_areas: choose only from the allowed slugs. Mark primary=true only for the one to three things the practice is mainly about; other clearly worked items are primary=false. Leave out anything only touched on in passing.
- poses: list each distinct pose that is actually practised (held or flowed through), once, without left/right duplicates. Use the known-pose slug when one fits; otherwise a canonical English kebab-case slug without sides or variations. name is the pose name in the output language, name_en the English name, sanskrit the Sanskrit name or "" if none is standard. start_seconds is when it is first practised (from transcript timestamps or frame labels). body_areas are the main areas that pose targets (allowed slugs only).
- Prefer omitting a pose to guessing. A pose that is only mentioned (e.g. "we will not do headstand today") is not practised.
- props: equipment visible or required (mat, blocks, strap, bolster, blanket, chair, wall), in the output language; [] if none.
- cautions: one short sentence about who should be careful (e.g. knee or lower-back issues), or "" if nothing notable.

Answer with the JSON object only. Write summary, practice_type, name, props and cautions in ` + language + `.`
}

// describePractice is the first part of the user message: what we know about
// the video and the pose dictionary to draw slugs from.
func describePractice(sc *StepContext, hasTranscript, hasFrames bool) string {
	var b strings.Builder
	b.WriteString("Practice title: " + sc.Title + "\n")
	if strings.TrimSpace(sc.Description) != "" {
		b.WriteString("Teacher's description (may be partial):\n" + sc.Description + "\n")
	}
	fmt.Fprintf(&b, "Total duration: %s.\n", fmtClock(sc.DurationSeconds))
	if hasTranscript {
		b.WriteString("A speech-to-text transcript of the teacher follows (automatic, may contain recognition errors, timestamps in [m:ss]).\n")
	}
	if hasFrames {
		b.WriteString("Frames sampled at regular intervals follow after the transcript, each labelled with its timestamp.\n")
	}
	b.WriteString("\nKnown poses (use these slugs when a pose matches one of them; otherwise invent a canonical English kebab-case slug):\n")
	b.WriteString(poseSlugList())
	return b.String()
}

// describeHints renders earlier steps' findings for the model to verify.
func describeHints(r Result) string {
	if r.IsEmpty() {
		return ""
	}
	var b strings.Builder
	b.WriteString("<earlier_findings>\nAutomatic findings from earlier analysis steps (e.g. keyword matching on the transcript). They can contain false positives — a pose that is only mentioned, not practised — and miss poses that are shown but not named. Confirm, correct or drop them.\n")
	for _, p := range r.Poses {
		fmt.Fprintf(&b, "- pose %s at %s (from %s)\n", p.Slug, fmtClock(p.StartSeconds), strings.Join(p.Sources, ","))
	}
	for _, f := range r.Focus {
		fmt.Fprintf(&b, "- focus %s (from %s)\n", f.Slug, strings.Join(f.Sources, ","))
	}
	for _, a := range r.BodyAreas {
		fmt.Fprintf(&b, "- body area %s (from %s)\n", a.Slug, strings.Join(a.Sources, ","))
	}
	b.WriteString("</earlier_findings>")
	return b.String()
}

func fmtClock(sec int) string {
	if sec >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", sec/3600, sec/60%60, sec%60)
	}
	return fmt.Sprintf("%d:%02d", sec/60, sec%60)
}

// resultSchema is the JSON schema the model's answer must follow.
func resultSchema() []byte {
	emphasis := func(vocab []Term) map[string]any {
		return map[string]any{
			"type": "array",
			"items": map[string]any{
				"type":                 "object",
				"additionalProperties": false,
				"required":             []string{"slug", "primary"},
				"properties": map[string]any{
					"slug":    map[string]any{"type": "string", "enum": slugs(vocab)},
					"primary": map[string]any{"type": "boolean"},
				},
			},
		}
	}
	str := map[string]any{"type": "string"}
	schema := map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"required":             []string{"summary", "practice_type", "level", "intensity", "focus", "body_areas", "poses", "props", "cautions"},
		"properties": map[string]any{
			"summary":       str,
			"practice_type": str,
			"level":         map[string]any{"type": "string", "enum": slugs(Levels)},
			"intensity":     map[string]any{"type": "string", "enum": []string{"low", "moderate", "high"}},
			"focus":         emphasis(Focuses),
			"body_areas":    emphasis(BodyAreas),
			"poses": map[string]any{
				"type": "array",
				"items": map[string]any{
					"type":                 "object",
					"additionalProperties": false,
					"required":             []string{"slug", "name", "name_en", "sanskrit", "start_seconds", "body_areas"},
					"properties": map[string]any{
						"slug":          str,
						"name":          str,
						"name_en":       str,
						"sanskrit":      str,
						"start_seconds": map[string]any{"type": "integer"},
						"body_areas": map[string]any{
							"type":  "array",
							"items": map[string]any{"type": "string", "enum": slugs(BodyAreas)},
						},
					},
				},
			},
			"props":    map[string]any{"type": "array", "items": str},
			"cautions": str,
		},
	}
	b, _ := json.Marshal(schema)
	return b
}
