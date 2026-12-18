package execution

import (
	"context"
	"iter"
	"strings"
	"testing"

	"github.com/Autumn-27/norma/llm"
	"github.com/wingbywings/Aegiss/internal/taskplan"
)

type planningProvider struct {
	message string
	request llm.CompletionRequest
}

func (p *planningProvider) Complete(_ context.Context, request llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	p.request = request
	return llm.Message{Content: []llm.ContentBlock{llm.TextBlock(p.message)}}, "", llm.Usage{}, nil
}

func (*planningProvider) Stream(context.Context, llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	panic("planner must use the bounded completion path")
}

func TestFilePlannerUsesFileOperationsOnly(t *testing.T) {
	mock := &planningProvider{message: `[{"key":"one","operation":"copy","inputs":["input:7"],"outputs":["result.txt"]}]`}
	engine := Engine{Planner: mock}
	definition := taskplan.Definition{Goal: "copy my file", Inputs: []string{"7"}, Outputs: []string{"result.txt"}}
	steps, err := engine.Plan(context.Background(), definition)
	if err != nil || len(steps) != 1 || steps[0].Operation != "copy" {
		t.Fatalf("plan: %+v, %v", steps, err)
	}
	if !hasTool(mock.request.Tools, "copy") || hasTool(mock.request.Tools, "add_intent") || len(mock.request.Messages) != 1 || !strings.Contains(mock.request.Messages[0].Text(), "copy my file") {
		t.Fatal("model request did not use the bounded planning contract")
	}
	mock.message = `[{"key":"one","operation":"copy","inputs":["input:9"],"outputs":["result.txt"]}]`
	if _, err := engine.Plan(context.Background(), definition); err == nil {
		t.Fatal("planner accepted an invented upload identifier")
	}
}
