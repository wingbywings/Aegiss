package runtimeapi

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"regexp"
	"strings"
	"time"
	"unicode"

	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/agentrt"
	"github.com/wingbywings/Aegiss/internal/toolguard"
)

const uncertainPauseNoticeMark = "uncertain-operation-pause"
const inspectableInterruptNoticeMark = "inspectable-interrupt"

var workspacePathPattern = regexp.MustCompile(`(?:/workspace/|(?:^|[\s"'=]))((?:i\d+/)?[A-Za-z0-9._][A-Za-z0-9._/\-]{1,180})`)

type uncertainCheckItem struct {
	Cause     string
	ReceiptID int64
	AttemptID int64
	IntentID  int64
	Owner     string
	Tool      string
	State     string
	Target    string
	Command   string
	Files     []string
	Started   time.Time
}

func uncertainPauseSummary(exp *db.Exploration) bool {
	return exp != nil && exp.Status == "paused" && exp.Summary == db.UnconfirmedOperationSummary
}

func noticeUsesChinese(exp *db.Exploration) bool {
	if exp == nil {
		return false
	}
	if agentrt.NormalizeLocale(exp.OutputLocale) == "zh" {
		return true
	}
	if agentrt.NormalizeLocale(exp.OutputLocale) == "en" {
		return false
	}
	for _, r := range exp.Goal + exp.Description {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}

func extractCommand(detail string) string {
	detail = strings.TrimSpace(detail)
	if detail == "" {
		return ""
	}
	var payload map[string]any
	if json.Unmarshal([]byte(detail), &payload) == nil {
		for _, key := range []string{"command", "path", "file_path", "target"} {
			if value, ok := payload[key].(string); ok && strings.TrimSpace(value) != "" {
				return strings.TrimSpace(value)
			}
		}
	}
	return detail
}

func extractCheckFiles(tool, target, command string) []string {
	seen := map[string]bool{}
	var files []string
	add := func(path string) {
		path = strings.TrimSpace(strings.Trim(path, `"'`))
		path = strings.TrimPrefix(path, "/workspace/")
		if path == "" || seen[path] || strings.Contains(path, "..") {
			return
		}
		if tool == "Bash" && !strings.Contains(path, "/") && !strings.Contains(path, ".") {
			return
		}
		seen[path] = true
		files = append(files, path)
	}
	if tool != "Bash" && target != "" && !isHexDigest(target) {
		add(target)
	}
	for _, match := range workspacePathPattern.FindAllStringSubmatch(command, 24) {
		if len(match) > 1 {
			add(match[1])
		}
	}
	return files
}

func isHexDigest(value string) bool {
	if len(value) != 64 {
		return false
	}
	for _, r := range value {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

func matchToolUse(uses []db.Activity, receipt db.UncertainReceipt) string {
	var best string
	var bestDelta time.Duration = -1
	for _, use := range uses {
		if use.Tool != receipt.Tool {
			continue
		}
		delta := use.CreatedAt.Sub(receipt.Started)
		if delta < 0 {
			delta = -delta
		}
		if bestDelta < 0 || delta < bestDelta {
			bestDelta = delta
			best = extractCommand(use.Detail)
			if best == "" {
				best = strings.TrimSpace(use.Summary)
			}
		}
	}
	return best
}

func clipNoticeText(text string, limit int) string {
	text = strings.Join(strings.Fields(text), " ")
	if limit <= 0 || len(text) <= limit {
		return text
	}
	return text[:limit] + "…"
}

func interruptReason(zh bool, cause string, workerLimit time.Duration) string {
	switch cause {
	case "recovery":
		if zh {
			return "服务启动恢复时发现仍在执行、但结果没有完整回执的写入或命令，因此暂停任务，避免在结果不明时重放。"
		}
		return "Startup recovery found a write or command that was still running without a complete receipt, so the task was paused instead of replaying it."
	case "operator_kill":
		if zh {
			return "用户终止了 Worker，操作结果未确认。"
		}
		return "The operator stopped a worker before its result was confirmed."
	case "planner_kill":
		if zh {
			return "Planner 终止了正在执行工具的 Worker，操作结果未确认。"
		}
		return "Planner stopped a worker before its tool result was confirmed."
	case "cascade_pause":
		if zh {
			return "任务保护性暂停，其他 Worker 连带中断。"
		}
		return "A protective task pause interrupted another worker."
	case "user_pause":
		if zh {
			return "用户暂停了任务。"
		}
		return "The operator paused the task."
	case "task_timeout":
		if zh {
			return "任务达到整体执行时限。"
		}
		return "The task reached its deadline."
	case "server_shutdown":
		if zh {
			return "服务关闭时工具仍在执行。"
		}
		return "The server shut down during execution."
	case "timeout", "worker_timeout":
		if zh {
			if workerLimit > 0 {
				return fmt.Sprintf("Worker 达到执行时限（%s）时，正在执行的工具被中断，系统没有观察到完整结果。", workerLimit)
			}
			return "Worker 达到执行时限时，正在执行的工具被中断，系统没有观察到完整结果。"
		}
		if workerLimit > 0 {
			return fmt.Sprintf("The worker hit its time limit (%s) while a tool was still running, so the final result was not observed.", workerLimit)
		}
		return "The worker hit its time limit while a tool was still running, so the final result was not observed."
	case "cancel", "canceled":
		if zh {
			return "执行被取消时，正在运行的工具没有留下完整回执。"
		}
		return "Execution was cancelled before the running tool left a complete receipt."
	default:
		if zh {
			return "有写入或命令在结束前被打断，系统无法确认它是否已经生效。"
		}
		return "A write or command was interrupted before its result could be confirmed."
	}
}

func buildUncertainPauseNotice(exp *db.Exploration, items []uncertainCheckItem, cause string, workerLimit time.Duration) (summary, detail string) {
	zh := noticeUsesChinese(exp)
	// Publish order can differ from settlement order. The first durable
	// interrupt owns the cause, including after a process restart.
	if len(items) > 0 && items[0].Cause != "" {
		cause = items[0].Cause
	}
	reason := interruptReason(zh, cause, workerLimit)
	if zh {
		summary = "任务已暂停：存在结果未确认的工具操作，请先核对后再恢复。"
		var b strings.Builder
		b.WriteString(summary)
		b.WriteString("\n\n打断原因：")
		b.WriteString(reason)
		b.WriteString("\n\n需要核对：")
		if len(items) == 0 {
			b.WriteString("\n- 打开任务的「审批」页签核对待处理事项，并在「会话」中检查相关执行者的工具调用结果。")
		}
		for _, item := range items {
			fmt.Fprintf(&b, "\n- 回执 #%d · 意图 #%d · %s · %s · 状态 %s", item.ReceiptID, item.IntentID, item.Owner, item.Tool, item.State)
			if item.AttemptID > 0 {
				fmt.Fprintf(&b, " · 执行 #%d", item.AttemptID)
			}
			if item.Cause != "" {
				fmt.Fprintf(&b, " · %s", item.Cause)
			}
			if item.Cause == "cascade_pause" {
				b.WriteString("（连带中断）")
			}
			if item.Command != "" {
				fmt.Fprintf(&b, "\n  命令或目标：%s", clipNoticeText(item.Command, 400))
			} else if item.Target != "" && !isHexDigest(item.Target) {
				fmt.Fprintf(&b, "\n  目标：%s", item.Target)
			}
			if len(item.Files) > 0 {
				fmt.Fprintf(&b, "\n  请检查文件：%s", strings.Join(item.Files, "、"))
			} else {
				b.WriteString("\n  请核对该操作是否已经改写工作区、外部数据或后台进程。")
			}
		}
		b.WriteString("\n\n核对完成后，可在主对话中确认并要求恢复任务。")
		return summary, b.String()
	}
	summary = "Task paused: a tool result is unconfirmed. Inspect the listed items before resuming."
	var b strings.Builder
	b.WriteString(summary)
	b.WriteString("\n\nReason: ")
	b.WriteString(reason)
	b.WriteString("\n\nPlease check:")
	if len(items) == 0 {
		b.WriteString("\n- Open the task's Approvals tab to check pending items, and inspect the related workers' tool results in Sessions.")
	}
	for _, item := range items {
		fmt.Fprintf(&b, "\n- Receipt #%d · intent #%d · %s · %s · state %s", item.ReceiptID, item.IntentID, item.Owner, item.Tool, item.State)
		if item.AttemptID > 0 {
			fmt.Fprintf(&b, " · attempt #%d", item.AttemptID)
		}
		if item.Cause != "" {
			fmt.Fprintf(&b, " · %s", item.Cause)
		}
		if item.Command != "" {
			fmt.Fprintf(&b, "\n  Command or target: %s", clipNoticeText(item.Command, 400))
		} else if item.Target != "" && !isHexDigest(item.Target) {
			fmt.Fprintf(&b, "\n  Target: %s", item.Target)
		}
		if len(item.Files) > 0 {
			fmt.Fprintf(&b, "\n  Files to inspect: %s", strings.Join(item.Files, ", "))
		} else {
			b.WriteString("\n  Confirm whether this operation already changed the workspace, external data, or a background process.")
		}
	}
	b.WriteString("\n\nAfter you confirm these items, ask the main session to resume the task.")
	return summary, b.String()
}

func buildInspectableInterruptNotice(exp *db.Exploration, items []uncertainCheckItem, cause string, workerLimit time.Duration) (summary, detail string) {
	zh := noticeUsesChinese(exp)
	hasLocalWrite := false
	for _, item := range items {
		if !toolguard.InspectableInterruptedTool(item.Tool, item.Command) {
			hasLocalWrite = true
			break
		}
	}
	reason := interruptReason(zh, cause, workerLimit)
	if cause == "recovery" || cause == "interrupted" {
		reason = "This is an earlier worker receipt. The current planner turn was not cancelled."
		if zh {
			reason = "这是此前 Worker 的只读回执，当前 Planner 回合未被取消。"
		}
	}
	if hasLocalWrite {
		if zh {
			summary = "Worker 超时，存在未确认的本地工作区写入或命令，Planner 将自检后自动恢复，无需人工恢复。"
			var b strings.Builder
			b.WriteString(summary)
			b.WriteString("\n\n打断原因：")
			b.WriteString(reason)
			b.WriteString("\n\n请核对：")
			for _, item := range items {
				fmt.Fprintf(&b, "\n- 回执 #%d · 意图 #%d · %s · %s · 状态 %s", item.ReceiptID, item.IntentID, item.Owner, item.Tool, item.State)
				if item.Command != "" {
					fmt.Fprintf(&b, "\n  命令或目标：%s", clipNoticeText(item.Command, 400))
				} else if item.Target != "" && !isHexDigest(item.Target) {
					fmt.Fprintf(&b, "\n  目标：%s", item.Target)
				}
				if len(item.Files) > 0 {
					fmt.Fprintf(&b, "\n  请检查文件：%s", strings.Join(item.Files, "、"))
				}
			}
			b.WriteString("\n\n不要把 unknown 回执当作成功证据。请先检查工作区文件、日志与进程状态确认已完成部分，再拆分或调整方案继续执行，避免盲目重跑耗时命令。")
			return summary, b.String()
		}
		summary = "Worker timed out with an unconfirmed local workspace operation. Planner will inspect and recover automatically without operator pause."
		var b strings.Builder
		b.WriteString(summary)
		b.WriteString("\n\nReason: ")
		b.WriteString(reason)
		b.WriteString("\n\nPlease inspect:")
		for _, item := range items {
			fmt.Fprintf(&b, "\n- Receipt #%d · intent #%d · %s · %s · state %s", item.ReceiptID, item.IntentID, item.Owner, item.Tool, item.State)
			if item.Command != "" {
				fmt.Fprintf(&b, "\n  Command or target: %s", clipNoticeText(item.Command, 400))
			} else if item.Target != "" && !isHexDigest(item.Target) {
				fmt.Fprintf(&b, "\n  Target: %s", item.Target)
			}
			if len(item.Files) > 0 {
				fmt.Fprintf(&b, "\n  Files to inspect: %s", strings.Join(item.Files, ", "))
			}
		}
		b.WriteString("\n\nDo not treat unknown receipts as successful evidence. Inspect workspace files, logs, and processes first to verify partial progress, then split or adjust the approach instead of blindly re-running slow commands.")
		return summary, b.String()
	}
	if zh {
		summary = "只读命令被中断，Planner 将核对工作区后继续，无需人工恢复。"
		var b strings.Builder
		b.WriteString(summary)
		b.WriteString("\n\n打断原因：")
		b.WriteString(reason)
		b.WriteString("\n\n请核对：")
		if len(items) == 0 {
			b.WriteString("\n- 查看中断的只读命令及其工作区输出，再决定是否重跑。")
		}
		for _, item := range items {
			fmt.Fprintf(&b, "\n- 回执 #%d · 意图 #%d · %s · %s · 状态 %s", item.ReceiptID, item.IntentID, item.Owner, item.Tool, item.State)
			if item.Command != "" {
				fmt.Fprintf(&b, "\n  命令或目标：%s", clipNoticeText(item.Command, 400))
			}
			if len(item.Files) > 0 {
				fmt.Fprintf(&b, "\n  请检查文件：%s", strings.Join(item.Files, "、"))
			}
		}
		b.WriteString("\n\n不要把 unknown 回执当作成功证据。确认已有结果后继续规划；如需重跑，只重复只读检查。")
		return summary, b.String()
	}
	summary = "A read-only command was interrupted. Planner will inspect the workspace and continue."
	var b strings.Builder
	b.WriteString(summary)
	b.WriteString("\n\nReason: ")
	b.WriteString(reason)
	b.WriteString("\n\nPlease inspect:")
	if len(items) == 0 {
		b.WriteString("\n- Review the interrupted read-only command and its workspace output before deciding whether to rerun it.")
	}
	for _, item := range items {
		fmt.Fprintf(&b, "\n- Receipt #%d · intent #%d · %s · %s · state %s", item.ReceiptID, item.IntentID, item.Owner, item.Tool, item.State)
		if item.Command != "" {
			fmt.Fprintf(&b, "\n  Command or target: %s", clipNoticeText(item.Command, 400))
		}
		if len(item.Files) > 0 {
			fmt.Fprintf(&b, "\n  Files to inspect: %s", strings.Join(item.Files, ", "))
		}
	}
	b.WriteString("\n\nDo not treat unknown receipts as successful evidence. Continue from observed files, and rerun only the read-only check if needed.")
	return summary, b.String()
}

func noticeItems(receipts []db.ClassifiedUncertainReceipt) []uncertainCheckItem {
	items := make([]uncertainCheckItem, 0, len(receipts))
	for _, receipt := range receipts {

		command := receipt.Command
		items = append(items, uncertainCheckItem{
			Cause:     receipt.Cause,
			ReceiptID: receipt.ID,
			AttemptID: receipt.Attempt,
			IntentID:  receipt.IntentID,
			Owner:     receipt.Owner,
			Tool:      receipt.Tool,
			State:     receipt.State,
			Target:    receipt.Target,
			Command:   command,
			Files:     extractCheckFiles(receipt.Tool, receipt.Target, command),
			Started:   receipt.Started,
		})
	}
	return items
}

func (le *LiveEngine) deliverInterrupts(ctx context.Context, exp *db.Exploration, attempt int64, cause string, inspect bool) {
	_, limit := workerRunLimits()
	a, err := le.store.ExplorationGraph(exp.ID).AppendInterruptNotice(ctx, exp.Revision, attempt, inspect, func(receipts []db.ClassifiedUncertainReceipt, approvals []int64) db.Activity {
		items := noticeItems(receipts)
		act := db.Activity{Worker: "planner", Kind: "result", IsError: !inspect}
		if inspect {
			act.Tool = inspectableInterruptNoticeMark
			act.Summary, act.Detail = buildInspectableInterruptNotice(exp, items, cause, limit)
		} else {
			act.Tool = uncertainPauseNoticeMark
			act.Summary, act.Detail = buildUncertainPauseNotice(exp, items, cause, limit)
			if len(approvals) > 0 {
				act.Detail += fmt.Sprintf("\nPending approvals / 待审批 %v", approvals)
			}
		}
		return act
	})
	if err != nil {
		log.Printf("[live-engine] task %d interrupt notice: %v", exp.ID, err)
		return
	}
	if a != nil {
		le.bc.Publish(expStreamKey(exp.ID), *a)
	}
}

func (le *LiveEngine) notifyUncertainPause(ctx context.Context, exp *db.Exploration, cause string) {
	if !uncertainPauseSummary(exp) {
		return
	}
	le.deliverInterrupts(ctx, exp, 0, cause, false)
	le.bc.PublishStatus(expStreamKey(exp.ID), StreamStatus{Status: "paused"})
	le.bc.PublishGlobal(GlobalEvent{Type: "exploration_status", ExplorationID: exp.ID, Status: "paused"})
}

func (le *LiveEngine) holdUncertainPause(rt *expRuntime, expID int64, cause string) bool {
	if le == nil || le.store == nil {
		return false
	}
	exp, key, err := le.store.ExplorationGraph(expID).PauseNoticeSnapshot(context.Background())
	if err != nil || !uncertainPauseSummary(exp) {
		return false
	}
	if rt != nil {
		rt.execMu.Lock()
		alreadyPaused := rt.paused
		rt.paused = true
		rt.plannerPhase = "waiting"
		// Capture this execution's cancel handle before a concurrent resume
		// can replace it. Later workers only update the existing notice.
		cancel := rt.execCancel
		rt.execMu.Unlock()
		if alreadyPaused {
			le.deliverInterrupts(context.Background(), exp, 0, cause, false)
			return true
		}
		if cancel != nil {
			ac := *agentrt.AbortCascadePause
			ac.PauseID = key
			cancel(&ac)
		}
	}
	le.observePauseResources(exp.ID, key)
	le.stopTaskSandboxWhenIdle(expID)
	le.notifyUncertainPause(context.Background(), exp, cause)
	return true
}
