package execution

import (
	"context"
	"encoding/json"
	actool "github.com/Autumn-27/norma/tool"
	"regexp"
)

type plannerWaitGuard struct{ actool.CoreTool }

var pureWait = regexp.MustCompile(`^\s*(?:/bin/|/usr/bin/)?sleep\s+(?:[0-9]+(?:\.[0-9]+)?[smhd]?\s*)+;?\s*$`)

func (t plannerWaitGuard) Call(ctx context.Context, in json.RawMessage, tc *actool.ToolContext) (actool.Result, error) {
	var args struct{ Command string }
	if t.Name() == "sleep" || json.Unmarshal(in, &args) == nil && pureWait.MatchString(args.Command) {
		return actool.Errorf("planner_wait: end this round with a brief summary. Worker completion wakes you automatically"), nil
	}
	return t.CoreTool.Call(ctx, in, tc)
}
