package runstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"unicode"
)

// ProjectSkillPolicy can narrow but never create an agent grant.
type ProjectSkillPolicy struct {
	Revision int      `json:"revision"`
	Allowed  []string `json:"allowed"`
	Catalog  []string `json:"catalog,omitempty"`
}

func (s *AegissStore) ProjectSkillPolicy(ctx context.Context, project int64) (ProjectSkillPolicy, error) {
	var out ProjectSkillPolicy
	var allowed, catalog []byte
	err := s.pool.QueryRowContext(ctx, `SELECT skill_policy_revision,coalesce(to_json(skill_allowlist),'null'::json),
 (SELECT coalesce(json_agg(name ORDER BY name),'[]'::json) FROM (SELECT DISTINCT manifest->>'name' name FROM public.skill_candidates WHERE merged_into IS NULL) c)
 FROM public.projects WHERE id=$1`, project).Scan(&out.Revision, &allowed, &catalog)
	if err == nil {
		err = json.Unmarshal(allowed, &out.Allowed)
	}
	if err == nil {
		err = json.Unmarshal(catalog, &out.Catalog)
	}
	return out, err
}
func (s *AegissStore) SaveProjectSkillPolicy(ctx context.Context, project int64, policy ProjectSkillPolicy) error {
	for _, name := range policy.Allowed {
		if name == "" || len(name) > 256 || strings.TrimSpace(name) != name {
			return ErrInvalidSkillGrant
		}
	}
	var rev int
	err := s.pool.QueryRowContext(ctx, `UPDATE public.projects SET skill_allowlist=$3::text[],skill_policy_revision=skill_policy_revision+1 WHERE id=$1 AND skill_policy_revision=$2 RETURNING skill_policy_revision`, project, policy.Revision, policy.Allowed).Scan(&rev)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrAegissStale
	}
	return err
}

var (
	rePolicyClauseSplit = regexp.MustCompile("[\n\r。；;！!？?，,]")

	reZHReadOnly      = regexp.MustCompile("只读(?:研究|任务|模式|分析|监测|观察)|仅(?:只读|研究|查询|观察|监测|分析)")
	reZHReadOnlyLift  = regexp.MustCompile("(?:非|不是|不再|并非|解除|取消|移除|撤销|放开|放宽|打破|跳过|关闭|区别于|不同于|而非|而不是)")
	reZHReadOnlyAfter = regexp.MustCompile("^(?:阶段|步骤|环节|窗口|限制|规则|期间|时期|工具|接口)")

	reZHForbidTrade      = regexp.MustCompile("(?:禁止(?:执行|自动|进行)?(?:任何)?(?:实盘)?|不执行(?:任何)?(?:实盘)?|不要(?:任何)?(?:实盘)?)(?:交易|下单|转账)")
	reZHForbidLift       = regexp.MustCompile("(?:解除|取消|移除|撤销|放开|放宽|废除|去除|消除|突破|不再|并非|非|不是|无需|不用|而非|而不是)")
	reZHForbidAfterRule  = regexp.MustCompile("^(?:限制|窗口|黑窗|时段|期|规则|条款|禁令|约束|要求|策略|条件|红线|门槛|开关|机制|规定|区间|范围|名单)")
	reZHForbidCondBefore = regexp.MustCompile("(?:到期|结算|收盘|开盘|截止|临近|临期|分钟|小时|秒|禁窗|黑窗)(?:前|内|期间|时段)?|(?:前|内)\\s*\\d+\\s*(?:分钟|小时|秒)|如果|若是|假如|若|当|除非|一旦|亏损|负期望|净利|流动性|滑点|深度|余额|资金|授权|未授权|未核验|未通过|失败|异常|超过|超出|高于|低于|小于|大于|不足|单边|裸腿|裸仓|≤|≥|<|>|(?:情况|条件|状态|场景)下\\s*$")
	reZHForbidAfterScope = regexp.MustCompile("^(?:政治|体育|电竞|格斗|非|高风险|低流动性|负期望|单边|裸|超过|高于|低于|以下|以上|该|此|上述|临期|此类)")

	reENReadOnly        = regexp.MustCompile(`(?i)\b(?:read[- ]only\s+(?:task|mode|research|analysis|monitoring)|research[- ]only)\b`)
	reENLift            = regexp.MustCompile(`(?i)\b(?:not\s+a|no\s+longer|lift|remove|disable|cancel|waive|relax|drop|without|unlike|instead\s+of)\b|\bnon-$`)
	reENDoNotTrade      = regexp.MustCompile(`(?i)\b(?:do\s+not|don't|never)\s+trade\b`)
	reENDoNotTradeAfter = regexp.MustCompile(`(?i)^(?:more|above|below|over|under|if|when|unless|illiquid|beyond|outside|within|before|after|without|political|sports|negative|unhedged)\b`)
	reENNoTrading       = regexp.MustCompile(`(?i)\bno\s+(?:live\s+)?trading\b`)
	reENNoTradingAfter  = regexp.MustCompile(`(?i)^(?:fee|fees|halt|halts|volume|pair|pairs|limit|limits|rule|rules|signal|signals|window|windows|restriction|restrictions|ban|bans|zone|period|hours|policy|policies)\b`)
)

func trimLeadingClosers(s string) string {
	return strings.TrimLeftFunc(s, func(r rune) bool {
		if unicode.IsSpace(r) {
			return true
		}
		switch r {
		case '"', '\'', '”', '’', '」', '』', '】', '）', ')', '》', ']':
			return true
		default:
			return false
		}
	})
}

// TextForbidsSensitiveWrites reports whether task instructions contain an
// unconditional read-only or no-trading directive. Lifted restrictions (e.g.
// 解除"到期前 30 分钟禁止交易"限制) and conditional/scoped guardrails are ignored.
func TextForbidsSensitiveWrites(text string) bool {
	if strings.TrimSpace(text) == "" {
		return false
	}
	for _, clause := range rePolicyClauseSplit.Split(text, -1) {
		if strings.TrimSpace(clause) == "" {
			continue
		}
		for _, loc := range reZHReadOnly.FindAllStringIndex(clause, -1) {
			before := clause[:loc[0]]
			after := trimLeadingClosers(clause[loc[1]:])
			if reZHReadOnlyLift.MatchString(before) || reZHReadOnlyAfter.MatchString(after) {
				continue
			}
			return true
		}
		for _, loc := range reZHForbidTrade.FindAllStringIndex(clause, -1) {
			before := clause[:loc[0]]
			after := trimLeadingClosers(clause[loc[1]:])
			if reZHForbidLift.MatchString(before) || reZHForbidAfterRule.MatchString(after) || reZHForbidCondBefore.MatchString(before) || reZHForbidAfterScope.MatchString(after) {
				continue
			}
			return true
		}
		for _, loc := range reENReadOnly.FindAllStringIndex(clause, -1) {
			before := clause[:loc[0]]
			if reENLift.MatchString(before) {
				continue
			}
			return true
		}
		for _, loc := range reENDoNotTrade.FindAllStringIndex(clause, -1) {
			before := clause[:loc[0]]
			after := trimLeadingClosers(clause[loc[1]:])
			if reENLift.MatchString(before) || reENDoNotTradeAfter.MatchString(after) {
				continue
			}
			return true
		}
		for _, loc := range reENNoTrading.FindAllStringIndex(clause, -1) {
			before := clause[:loc[0]]
			after := trimLeadingClosers(clause[loc[1]:])
			if reENLift.MatchString(before) || reENNoTradingAfter.MatchString(after) {
				continue
			}
			return true
		}
	}
	return false
}

// SensitiveWritePolicy checks at dispatch time as well as assembly whether
// sensitive trading/wallet writes are permitted for a task, returning a
// machine-readable block reason when denied.
func (s *AegissStore) SensitiveWritePolicy(ctx context.Context, project, task int64) (bool, string) {
	if task == 0 {
		return true, ""
	}
	var status string
	var restrictedWrites bool
	var text string
	err := s.pool.QueryRowContext(ctx, `SELECT e.status, e.restricted_writes,
 concat_ws(E'\n', e.goal, e.description, p.frozen_input #>> '{scope,objective}', p.frozen_input #>> '{scope,methodology}', p.extra_requirements)
 FROM public.explorations e LEFT JOIN public.research_periods p ON p.exploration_id=e.id WHERE e.project_id=$1 AND e.id=$2`, project, task).Scan(&status, &restrictedWrites, &text)
	if err != nil {
		return false, "task_unavailable"
	}
	if status != "open" {
		return false, "task_not_open"
	}
	if restrictedWrites {
		return false, "restricted_writes"
	}
	if TextForbidsSensitiveWrites(text) {
		return false, "read_only_directive"
	}
	return true, ""
}

// SensitiveWriteBlockReason reports task-level policy restrictions independent
// of whether the task is currently paused, for task detail and Turbo UI views.
func (s *AegissStore) SensitiveWriteBlockReason(ctx context.Context, project, task int64) string {
	if task == 0 {
		return ""
	}
	var restrictedWrites bool
	var text string
	err := s.pool.QueryRowContext(ctx, `SELECT e.restricted_writes,
 concat_ws(E'\n', e.goal, e.description, p.frozen_input #>> '{scope,objective}', p.frozen_input #>> '{scope,methodology}', p.extra_requirements)
 FROM public.explorations e LEFT JOIN public.research_periods p ON p.exploration_id=e.id WHERE e.project_id=$1 AND e.id=$2`, project, task).Scan(&restrictedWrites, &text)
	if err != nil {
		return ""
	}
	if restrictedWrites {
		return "restricted_writes"
	}
	if TextForbidsSensitiveWrites(text) {
		return "read_only_directive"
	}
	return ""
}

// SensitiveWritesAllowed checks at dispatch time as well as assembly. Legacy
// explicit read-only directives narrow access even before a task acquires a
// structured flag.
func (s *AegissStore) SensitiveWritesAllowed(ctx context.Context, project, task int64) bool {
	allowed, _ := s.SensitiveWritePolicy(ctx, project, task)
	return allowed
}
