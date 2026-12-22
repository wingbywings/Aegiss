package execution

import (
	"errors"
	"strings"
	"testing"

	db "github.com/wingbywings/Aegiss/db/runstore"
)

func TestResearchFeedbackKeepsDecodeAndSaveCausesShort(t *testing.T) {
	decode := researchFeedback(nil, db.ResearchValidation{Issues: []db.ResearchIssue{{
		Code: "invalid_json", Message: `invalid research request: json: unknown field "artifact_ids"`,
	}}}, db.ErrResearch)
	if !decode.IsError || !strings.Contains(decode.Flatten(), "artifact_ids") || !strings.Contains(decode.Flatten(), "receipt_ids") {
		t.Fatal(decode.Flatten())
	}
	if strings.Contains(decode.Flatten(), "Submit failed") || len([]rune(decode.Flatten())) > 240 {
		t.Fatal(decode.Flatten())
	}

	saved := researchFeedback(nil, db.ResearchValidation{}, errors.New("task is paused"))
	if !saved.IsError || !strings.Contains(saved.Flatten(), "task is paused") || len([]rune(saved.Flatten())) > 240 {
		t.Fatal(saved.Flatten())
	}
}

func TestClipToolErrorKeepsCauseWithoutOverflow(t *testing.T) {
	got := clipToolError(toolError("Library unavailable", errors.New(strings.Repeat("store ", 80))), 200)
	if !strings.HasPrefix(got, "Library unavailable:") || len([]rune(got)) > 200 {
		t.Fatal(got)
	}
}
