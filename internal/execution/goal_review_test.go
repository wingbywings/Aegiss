package execution

import (
	"strings"
	"testing"

	"github.com/wingbywings/Aegiss/internal/taskplan"
)

func TestOnlyDeliveredGoalEvidenceCounts(t *testing.T) {
	p := proofRequest{Targets: map[string]string{"goal": "compare", "description": "prices"}, Delivery: map[string]string{"artifact:result.md": "Comparison: A costs 5"}}
	if prompt := p.prompt(); !strings.Contains(prompt, `"target":"description"`) || !strings.Contains(prompt, `"target":"goal"`) || strings.Contains(prompt, "Comparison: A costs 5") {
		t.Fatal(prompt)
	}
	passthrough := func(s string) string { return s }
	a := `{"target":"goal","evidence_id":"artifact:result.md","quote":"Comparison","reason":"A"}`
	b := `{"target":"description","evidence_id":"artifact:result.md","quote":"A costs 5","reason":"price"}`
	for _, reply := range []string{`{"proofs":[]}`, `{"proofs":[` + a + `]}`, `{"proofs":[` + a + "," + a + `]}`, `{"proofs":[` + a + "," + b + `],"gaps":["missing B"]}`, `{"proofs":[` + a + `,{"target":"description","evidence_id":"input:1","quote":"A costs 5","reason":"price"}]}`, `{"proofs":[` + a + `,{"target":"description","evidence_id":"artifact:result.md","quote":"A costs 6","reason":"price"}]}`} {
		for _, check := range p.verify(reply, passthrough) {
			if check.Passed {
				t.Fatalf("accepted %s", reply)
			}
		}
	}
	ok := `{"proofs":[` + a + "," + b + `]}`
	checks := p.verify(ok, passthrough)
	if len(checks) != 2 || !checks[0].Passed || !checks[1].Passed {
		t.Fatal(checks)
	}
	if s := SummarizeTurn(ok, "", passthrough); s.Kind != "goal_review" || len(s.Items) != 2 {
		t.Fatal(s)
	}
}

func TestInputRequestIsNotDelivery(t *testing.T) {
	steps := []taskplan.Step{{Operation: "write_text", Text: "需要读取项目资料。请提供描述文件和订阅价格数据。"}}
	if !requestsInsteadOfDelivery(steps, "订阅计划对比") || requestsInsteadOfDelivery(steps, "写一封询价邮件") {
		t.Fatal("misclassified request")
	}
	def := taskplan.Definition{Goal: "compare"}
	if !def.OpenGoal() {
		t.Fatal("expected an open goal")
	}
	def.Evaluation.Judge = true
	if def.OpenGoal() {
		t.Fatal("explicit evidence review ignored")
	}
}

func TestReviewRetrySelectsExactArtifactLine(t *testing.T) {
	const text = "# Header\n\n- A 和 B 均已覆盖\r\n"
	r := proofRequest{Targets: map[string]string{"goal": "compare"}, Delivery: map[string]string{"artifact:a": text, "artifact:b": "other"}}
	verify := func(quote string) bool {
		reply := `{"proofs":[{"target":"goal","evidence_id":"artifact:a","quote":"` + quote + `","reason":"both entries"}]}`
		checks := r.verify(reply, func(s string) string { return s })
		return len(checks) == 1 && checks[0].Passed
	}
	if verify("[L3]") {
		t.Fatal("accepted an unissued line number")
	}
	view := r.numberedCopy()
	if r.Delivery["artifact:a"] != text || !strings.Contains(view.Delivery["artifact:a"], "[L3] - A 和 B") || !verify("[L3]") || !verify("均已覆盖") {
		t.Fatal("expected a real source line or verbatim text")
	}
	for _, bad := range []string{"[L2]", "[L9]", "[L3] extra", "[L1][L3]", "A 或 B", "other"} {
		if verify(bad) {
			t.Fatalf("accepted invalid proof %q", bad)
		}
	}
}
