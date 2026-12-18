package execution

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/wingbywings/Aegiss/internal/taskplan"
)

// Rebuild the working list from committed records. Never treat text produced
// by a model (including an earlier proposal) as evidence of completed work.
type planningState struct {
	retry            decisionRetry
	ProposedQuestion string   `json:"proposed_question,omitempty"`
	IntentOnly       bool     `json:"intent_only,omitempty"`
	Role             string   `json:"role"`
	Nudges           int      `json:"empty_followups,omitempty"`
	Trigger          string   `json:"trigger"`
	Attempt          int      `json:"attempt"`
	Completed        []string `json:"completed_step_keys,omitempty"`
	Pending          []string `json:"pending_outputs,omitempty"`
	Issues           []string `json:"previous_issues,omitempty"`
	WorkerSlots      int      `json:"worker_slots,omitempty"`
}

func (p layerPlanner) planningState(ctx context.Context, def taskplan.Definition) (*planningState, error) {
	state := &planningState{Role: "planner", IntentOnly: true, Trigger: "start", Pending: missingOutputs(def.Outputs, p.claim.Prior), WorkerSlots: p.workerSlots()}
	for _, step := range p.claim.Prior {
		state.Completed = append(state.Completed, step.Key)
	}
	if p.claim.Run.Round > 0 {
		state.Trigger = "results_available"
	}
	if p.claim.Run.Feedback != "" && p.claim.Run.Feedback != "intermediate_results_ready" {
		state.Trigger = "review_feedback"
	}
	if p.claim.RetrySeq > 0 {
		err := p.engine.Store.VisitInterruptedPlan(ctx, *p.claim, func(reply string) {
			state.Trigger = "resume"
			d, err := decodeDecision(reply)
			if err != nil {
				state.Issues = append(state.Issues, decisionIssue(reply, err.Error()))
				return
			}
			if d.Wait != "" {
				if !slices.Contains(state.Issues, "previous_input_request") {
					state.Issues = append(state.Issues, "previous_input_request")
				}
				return
			}
			if issue := checkAssignment(def, d, stepOutputs(p.claim.Prior)); issue != "" {
				state.Issues = append(state.Issues, issue)
			}
		})
		if err != nil {
			return nil, err
		}
	}
	return state, nil
}

// Return fixed classification codes only. Never feed malformed prose, provider
// reasoning or arbitrary response keys back into a higher-privilege prompt.
func decisionIssue(raw, fallback string) string {
	if strings.TrimSpace(raw) == "" {
		return "empty_reply"
	}
	if raw == rejectedTool {
		return "invalid_tool"
	}
	if strings.Count(raw, "```") >= 4 {
		return "multiple_answers"
	}
	if fallback == "invalid_planner_fields" {
		if body, err := plannerJSON(raw); err == nil {
			var obj struct {
				Workers []map[string]json.RawMessage `json:"workers"`
			}
			if json.Unmarshal([]byte(body), &obj) == nil {
				for _, w := range obj.Workers {
					for field := range w {
						switch strings.ToLower(field) {
						case "inputs", "operation", "text", "column", "after", "steps", "children":
							return "worker_step_fields"
						}
					}
				}
			}
		}
	}
	return fallback
}

// A routing label or empty template is not an answerable question. Request
// a shorter decision instead of cutting off the missing condition mid-sentence.
func validInputQuestion(text string) bool {
	text = strings.TrimSpace(text)
	if utf8.RuneCountInString(text) > 600 {
		return false
	}
	key := strings.ToLower(strings.TrimFunc(text, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r)
	}))
	switch key {
	case "", "user", "human", "owner", "wait", "input", "request_input", "user_input", "user input", "waiting for user", "null", "none", "n/a",
		"用户", "人工", "等待", "等待用户", "等待用户输入", "等待用户回复", "需要用户输入", "请具体说明缺少的条件", "需要补充的具体内容":
		return false
	}
	return utf8.RuneCountInString(key) > 1
}

func correction(issue string) string {
	switch issue {
	case "invalid_input_question":
		return "上次的 wait 不是有效问题。不能只写 user、等待状态或示例。先自行补查、改派或继续交付。确需本人决定时用 600 字以内说清唯一缺少的条件。"
	case "previous_input_request":
		return "此前已提出过补充请求。先核对 owner_hints 中最新的答复，向 Worker 转达相关更正。若答复仍不足，只问未解决且不可替代的关键点。"
	case "invalid_upload_reference":
		return "input: 后只能填写本轮 input_versions 中的附件编号，不能填文件名。同批其他 Worker 的输出尚不可读。根据已有资料继续，若依赖其他交付请向 Planner 说明。"
	case "invalid_read_request":
		return "已取得 read_results。请使用已返回的片段继续，不能再次请求读取。"
	case "intermediate_overwrites_delivery":
		return "中间步骤不能占用最终文件名。改用独立临时文件名，或已能完整交付时去掉 more。"
	case "round_limit_reached":
		return "已无法再开后续轮次。若能够完整交付，本轮完成并去掉 more，不得省略必需内容。"
	case "delegate_required":
		return "执行操作必须委派给 Worker。若已有合格提案，用 execute_plan 批准，不得附带 steps。需要修改时用 steer_work。"
	case "request_is_not_delivery":
		return "索取资料的说明不能作为交付。先核对可用证据，只有无法完成核心目标时才请求补充。"
	case "unchanged_rejected_proposal":
		return "上轮方案已被退回，根据反馈实质性修正后再提交。"
	case "worker_step_fields":
		return "Worker 只接受 key、goal、input_versions、outputs。只描述目标和验收要求，不能提交 steps。"
	case "multiple_answers":
		return "上次返回了多个代码块。只提交一个决定，不要附示例、候选方案或解释。"
	case "duplicate_step_key", "worker_output_conflict":
		return "execute_plan 已自动包含全部 Worker 步骤。批准原提案时只提交 execute=true 和 summary，省略 steps。不要重用步骤名或输出名。需要修改正文时仅在方向偏离时用 steer_work 纠正原意图。"
	case "worker_delivery_required":
		return "正文由 Worker 生成。使用 add_intent 或 steer_work 安排交付，execute_plan 只批准已有提案，合并工作也必须委派。"
	case "duplicate_output_owner":
		return "多个步骤或 Worker 重复声明了输出。每个文件只交给一个负责人，保留已完成的文件。"
	case "invalid_worker_scope":
		return "input_versions 只接受本任务上传附件编号。无附件时用 []。不得填历史任务编号、运行编号、文件名、网址或同批待产出的文件。只使用合法输出名，不指定额外角色或嵌套任务。"
	case "empty_reply", "empty_decision":
		return "根据当前角色和本轮工具提交一个可推进任务的决定，或明确请求缺少的资料。"
	case "invalid_tool":
		return "只调用一个本轮提供的工具，参数只使用该工具声明的字段。"
	case "worker_delegation":
		return "Worker 不能委派或启动下一批，只提交分配给自己的步骤。"
	case "invalid_planner_fields", "invalid_planner_json", "ambiguous_planner_action":
		return "只提交一个符合字段定义的决定，禁止附加说明、代码围栏或未知字段。"
	}
	return ""
}

func (scope *plannerScope) correct(reason string, original string) {
	scope.State.retry.pending = true
	scope.State.Issues = append(scope.State.Issues, reason)
	scope.Feedback = fmt.Sprintf("Correction %d: %s. %s Original feedback: %.1000s", scope.State.Attempt, reason, correction(reason), original)
}

func (state planningState) guidance() string {
	var notes []string
	for _, issue := range state.Issues {
		if note := correction(issue); note != "" && !slices.Contains(notes, note) {
			notes = append(notes, note)
		}
	}
	return strings.Join(notes, "\n")
}

// Each worker proposes in an isolated namespace. Rename only collisions,
// rewriting local dependency edges together with their originating keys.
func scopeWorkerKeys(steps []taskplan.Step, used map[string]bool) {
	names := map[string]string{}
	for i, s := range steps {
		key := s.Key
		for n := 1; used[key]; n++ {
			key = fmt.Sprintf("worker.%d.%d", i+1, n)
		}
		used[key] = true
		names[s.Key] = key
	}
	for i, s := range steps {
		steps[i].Key = names[s.Key]
		for j, dep := range s.After {
			if name, ok := names[dep]; ok {
				steps[i].After[j] = name
			}
		}
	}
}

// Handle short requests accidentally emitted as a write. Leave letters,
// templates, quoted text and longer mixed-content work to the goal review.
func requestsInsteadOfDelivery(steps []taskplan.Step, goal string) bool {
	if len(steps) != 1 || steps[0].Operation != "write_text" {
		return false
	}
	body := strings.TrimSpace(steps[0].Text)
	if len([]rune(body)) > 260 || strings.Contains(goal, body) {
		return false
	}
	for _, word := range []string{"邮件", "模板", "申请", "问卷", "征集", "通知", "请求信", "函", "email", "template", "letter"} {
		if strings.Contains(strings.ToLower(goal), word) {
			return false
		}
	}
	lower := strings.ToLower(body)
	return strings.HasPrefix(lower, "请提供") || strings.HasPrefix(lower, "please provide") || (strings.HasPrefix(lower, "需要") && strings.Contains(lower, "请提供"))
}
