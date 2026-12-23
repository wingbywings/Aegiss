package execution

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	actool "github.com/Autumn-27/norma/tool"
	"github.com/wingbywings/Aegiss/internal/toolguard"
)

const plannerMaxCompoundSleep = 5 * time.Second

type plannerWaitGuard struct{ actool.CoreTool }

var pureWait = regexp.MustCompile(`^\s*(?:/bin/|/usr/bin/)?sleep\s+(?:[0-9]+(?:\.[0-9]+)?[smhd]?\s*)+;?\s*$`)
var sleepDurRe = regexp.MustCompile(`^([0-9]+(?:\.[0-9]+)?)([smhd]?)$`)

func (t plannerWaitGuard) Call(ctx context.Context, in json.RawMessage, tc *actool.ToolContext) (actool.Result, error) {
	var args struct{ Command string }
	if t.Name() == "sleep" || json.Unmarshal(in, &args) == nil && plannerWaitBlocked(args.Command) {
		return actool.Errorf("planner_wait: end this round with a brief summary. Worker completion wakes you automatically"), nil
	}
	if t.Name() == "Bash" {
		capDur := toolguard.PlannerTimeoutCapFromEnv()
		hint := fmt.Sprintf("Planner Bash is capped at %s for quick inspection; delegate data collection or long-running scripts to a Worker via create_intent.", capDur)
		ctx = toolguard.WithTimeoutCap(ctx, capDur, hint)
	}
	return t.CoreTool.Call(ctx, in, tc)
}

func plannerWaitBlocked(command string) bool {
	if pureWait.MatchString(command) {
		return true
	}
	segments := splitShellSegments(command)
	inLoop := false
	var totalSleep time.Duration
	for _, seg := range segments {
		tokens := tokenizeShellSegment(seg)
		if len(tokens) == 0 {
			continue
		}
		head := tokens[0]
		if head == "while" || head == "until" {
			inLoop = true
			continue
		}
		if head == "done" {
			inLoop = false
			continue
		}
		idx := 0
		for idx < len(tokens) && isEnvAssignment(tokens[idx]) {
			idx++
		}
		for idx < len(tokens) && tokens[idx] == "exec" {
			idx++
		}
		if idx >= len(tokens) {
			continue
		}
		if filepath.Base(tokens[idx]) != "sleep" {
			continue
		}
		dur, ok := parseSleepArgs(tokens[idx+1:])
		if !ok {
			continue
		}
		if inLoop {
			return true
		}
		totalSleep += dur
		if totalSleep > plannerMaxCompoundSleep {
			return true
		}
	}
	return false
}

func splitShellSegments(cmd string) []string {
	var out []string
	var cur strings.Builder
	flush := func() {
		s := strings.TrimSpace(cur.String())
		if s != "" {
			out = append(out, s)
		}
		cur.Reset()
	}
	var quote byte
	escaped := false
	for i := 0; i < len(cmd); i++ {
		c := cmd[i]
		if escaped {
			cur.WriteByte(c)
			escaped = false
			continue
		}
		if quote == '\'' {
			cur.WriteByte(c)
			if c == '\'' {
				quote = 0
			}
			continue
		}
		if c == '\\' {
			cur.WriteByte(c)
			escaped = true
			continue
		}
		if quote == '"' {
			cur.WriteByte(c)
			if c == '"' {
				quote = 0
			}
			continue
		}
		if c == '\'' || c == '"' {
			quote = c
			cur.WriteByte(c)
			continue
		}
		if c == ';' || c == '\n' {
			flush()
			continue
		}
		if (c == '&' || c == '|') && i+1 < len(cmd) && cmd[i+1] == c {
			flush()
			i++
			continue
		}
		if c == '&' || c == '|' {
			flush()
			continue
		}
		cur.WriteByte(c)
	}
	flush()
	var expanded []string
	for _, seg := range out {
		toks := tokenizeShellSegment(seg)
		if len(toks) > 1 && (toks[0] == "do" || toks[0] == "then") {
			expanded = append(expanded, strings.Join(toks[1:], " "))
			continue
		}
		expanded = append(expanded, seg)
	}
	return expanded
}

func tokenizeShellSegment(seg string) []string {
	var toks []string
	var cur strings.Builder
	var quote byte
	escaped := false
	flush := func() {
		if cur.Len() > 0 {
			toks = append(toks, cur.String())
			cur.Reset()
		}
	}
	for i := 0; i < len(seg); i++ {
		c := seg[i]
		if escaped {
			cur.WriteByte(c)
			escaped = false
			continue
		}
		if quote == '\'' {
			if c == '\'' {
				quote = 0
			} else {
				cur.WriteByte(c)
			}
			continue
		}
		if c == '\\' {
			escaped = true
			continue
		}
		if quote == '"' {
			if c == '"' {
				quote = 0
			} else {
				cur.WriteByte(c)
			}
			continue
		}
		if c == '\'' || c == '"' {
			quote = c
			continue
		}
		if c == ' ' || c == '\t' || c == '\r' {
			flush()
			continue
		}
		cur.WriteByte(c)
	}
	flush()
	return toks
}

func isEnvAssignment(tok string) bool {
	eq := strings.IndexByte(tok, '=')
	if eq <= 0 {
		return false
	}
	for i := 0; i < eq; i++ {
		c := tok[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_' || (i > 0 && c >= '0' && c <= '9')) {
			return false
		}
	}
	return true
}

func parseSleepArgs(args []string) (time.Duration, bool) {
	if len(args) == 0 {
		return 0, false
	}
	var total time.Duration
	for _, a := range args {
		m := sleepDurRe.FindStringSubmatch(a)
		if m == nil {
			return 0, false
		}
		v, err := strconv.ParseFloat(m[1], 64)
		if err != nil {
			return 0, false
		}
		unit := time.Second
		switch m[2] {
		case "", "s":
			unit = time.Second
		case "m":
			unit = time.Minute
		case "h":
			unit = time.Hour
		case "d":
			unit = 24 * time.Hour
		}
		total += time.Duration(v * float64(unit))
	}
	return total, true
}
