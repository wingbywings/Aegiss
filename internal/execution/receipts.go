package execution

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/Autumn-27/norma/llm"
	actool "github.com/Autumn-27/norma/tool"
	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/toolreceipt"
)

type receiptTool struct {
	actool.CoreTool
	graph  *db.ExplorationStore
	intent int64
}

func (t receiptTool) Call(ctx context.Context, in json.RawMessage, tc *actool.ToolContext) (actool.Result, error) {
	// Searches do not imply that a particular document was read.
	if t.Name() == "domain_library" {
		var q struct {
			ID   int64 `json:"id"`
			Task int64 `json:"source_task"`
		}
		if json.Unmarshal(in, &q) != nil || q.ID == 0 && q.Task == 0 {
			return t.CoreTool.Call(ctx, in, tc)
		}
	}
	var id int64
	var err error
	if t.Name() == "Bash" {
		var args struct{ Command string }
		_ = json.Unmarshal(in, &args)
		id, err = t.graph.BeginBashReceipt(ctx, t.intent, args.Command)
	} else {
		id, err = t.graph.BeginReceipt(ctx, t.intent, t.Name())
	}
	if err != nil {
		return actool.Errorf("Receipt unavailable. Tool was not started."), nil
	}
	var observation toolreceipt.Result
	result, err := t.CoreTool.Call(toolreceipt.Capture(ctx, &observation), in, tc)
	state := "ok"
	if result.IsError || err != nil {
		state = "failed"
	}
	switch t.Name() {
	case "Bash":
		if observation.ExitCode == nil || *observation.ExitCode != 0 {
			state = "failed"
		}
	case "WebFetch":
		if observation.HTTPStatus == nil || *observation.HTTPStatus < 200 || *observation.HTTPStatus >= 300 {
			state = "failed"
		}
	case "Read", "Edit", "Write", "MultiEdit", "domain_library":
		if observation.Digest == "" || observation.Target == "" {
			state = "failed"
		}
	default:
		if observation.HTTPStatus != nil && (*observation.HTTPStatus < 200 || *observation.HTTPStatus >= 300) {
			state = "failed"
		}
		if observation.Digest == "" {
			observation.Data([]byte(result.Flatten()))
		}
	}
	if ctx.Err() != nil {
		state = "unknown"
	}
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if e := t.graph.FinishReceipt(finish, id, state, observation); e != nil {
		return actool.Errorf("Tool ran but the receipt could not be saved. Check the outcome before retrying."), nil
	}
	if t.Name() == "domain_library" && state == "ok" {
		var m map[string]json.RawMessage
		if json.Unmarshal([]byte(result.Flatten()), &m) == nil && m != nil {
			m["receipt_id"], _ = json.Marshal(id)
			data, _ := json.Marshal(m)
			return actool.Text(string(data)), nil
		}
	}
	result.Content = append(result.Content, llm.TextBlock(fmt.Sprintf("\n[system receipt_id=%d state=%s]", id, state)))
	return result, err
}
