package intercept

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	db "github.com/wingbywings/Aegiss/db/runstore"
)

type ContextInfo struct {
	ProjectID      int64
	ExplorationID  int64
	ConversationID int64
	IntentID       int64
	Worker         string
	TurboMode      bool
	TurboCheck     func() bool
	EmitActivity   func(db.Activity)
}

// IsTurbo reports whether Turbo mode is currently active for this execution context.
func (c ContextInfo) IsTurbo() bool {
	if c.TurboCheck != nil {
		return c.TurboCheck()
	}
	return c.TurboMode
}

type ctxKey struct{}

// WithContextInfo attaches attribution metadata to ctx for pending approval requests.
func WithContextInfo(ctx context.Context, info ContextInfo) context.Context {
	return context.WithValue(ctx, ctxKey{}, info)
}

// ContextInfoFrom retrieves ContextInfo attached to ctx.
func ContextInfoFrom(ctx context.Context) ContextInfo {
	if ctx == nil {
		return ContextInfo{}
	}
	v, _ := ctx.Value(ctxKey{}).(ContextInfo)
	return v
}

// Decision describes the evaluated rule match result.
type Decision struct {
	JevVerdict                                                 *db.JevVerdict
	Phase                                                      string
	Incomplete                                                 bool
	JevRequest, RequestDigest, PolicyDigest, ReviewID, Failure string
	EvidenceNotes                                              []string
	CacheRead, CacheWrite                                      int

	JevID                                               string
	JevRevision                                         int
	Matched                                             bool
	DecisionSource                                      string
	Reason, RuleName, ConfigDigest, Action, ModelName   string
	ModelInput                                          json.RawMessage
	ModelInputDigest                                    string
	ModelFallback                                       bool
	RuleID, ProfileID                                   int64
	TimeoutEnabled                                      bool
	TimeoutSeconds, Attempts, InputTokens, OutputTokens int
	TimeoutAction                                       string
}

type compiledRule struct {
	rule     *db.ApprovalRule
	re, tool *regexp.Regexp
	digest   string
}

func ExtractToolStrings(toolName string, input []byte) []string {
	out := inputStrings(input)
	var m map[string]any
	if json.Unmarshal(input, &m) == nil {
		for _, key := range []string{"command", "text"} {
			if v, ok := m[key].(string); ok {
				out = append(out, AnalyzeShellCommands(v)...)
			}
		}
	}
	return out
}

// inputStrings returns every string value in a JSON tool input, at any depth.
// Object keys are skipped. It returns nil if the input is not valid JSON.
func inputStrings(input []byte) []string {
	var doc any
	if json.Unmarshal(input, &doc) != nil {
		return nil
	}
	var out []string
	var walk func(any)
	walk = func(v any) {
		switch v := v.(type) {
		case string:
			out = append(out, v)
		case []any:
			for _, e := range v {
				walk(e)
			}
		case map[string]any:
			for _, e := range v {
				walk(e)
			}
		}
	}
	walk(doc)
	return out
}

func matchToolPattern(pattern, toolName string) bool {
	pattern = strings.TrimSpace(pattern)
	if pattern == "" || pattern == "*" {
		return true
	}
	lowerTool := strings.ToLower(strings.TrimSpace(toolName))
	for _, part := range strings.Split(pattern, ",") {
		part = strings.ToLower(strings.TrimSpace(part))
		if part == "" {
			continue
		}
		if ok, err := filepath.Match(part, lowerTool); err == nil && ok {
			return true
		}
		if part == lowerTool {
			return true
		}
	}
	return false
}

func ValidateRule(r *db.ApprovalRule) error {
	if strings.TrimSpace(r.Name) == "" || len(r.Name) > 512 || len(r.ToolPattern) > 4096 || len(r.ArgPattern) > 16384 || len(r.Message) > 4096 {
		return fmt.Errorf("invalid name or pattern length")
	}
	switch r.Action {
	case "ask", "deny", "allow":
	default:
		return fmt.Errorf("invalid action")
	}
	switch r.ToolMatch {
	case "glob", "":
		for _, v := range strings.Split(r.ToolPattern, ",") {
			if _, err := filepath.Match(strings.TrimSpace(v), ""); err != nil {
				return err
			}
		}
	case "string":
	case "regex":
		if _, err := regexp.Compile(r.ToolPattern); err != nil {
			return err
		}
	default:
		return fmt.Errorf("invalid tool match")
	}
	switch r.MatchType {
	case "string":
	case "regex", "":
		if _, err := regexp.Compile(r.ArgPattern); err != nil {
			return err
		}
	default:
		return fmt.Errorf("invalid argument match")
	}
	if r.TimeoutSeconds < 0 || r.TimeoutSeconds > 31536000 || r.TimeoutEnabled && r.TimeoutSeconds == 0 || r.TimeoutAction != "deny" && r.TimeoutAction != "allow" && r.TimeoutAction != "" {
		return fmt.Errorf("invalid timeout")
	}
	return nil
}

func compileRules(rules []*db.ApprovalRule) []compiledRule {
	out := make([]compiledRule, 0, len(rules))
	for _, r := range rules {
		if r == nil || !r.Enabled {
			continue
		}
		raw, _ := json.Marshal(r)
		cr := compiledRule{rule: r, digest: digestInput(raw)}
		if r.ToolMatch == "regex" {
			cr.tool, _ = regexp.Compile(r.ToolPattern)
		}
		if r.MatchType != "string" && r.ArgPattern != "" {
			cr.re, _ = regexp.Compile(r.ArgPattern)
		}
		out = append(out, cr)
	}
	slices.SortStableFunc(out, func(a, b compiledRule) int {
		if a.rule.Priority != b.rule.Priority {
			return cmp.Compare(b.rule.Priority, a.rule.Priority)
		}
		return cmp.Compare(a.rule.ID, b.rule.ID)
	})
	return out
}

func EvaluateRules(rules []*db.ApprovalRule, name string, input []byte) Decision {
	return evaluateCompiled(compileRules(rules), name, input)
}

func evaluateCompiled(rules []compiledRule, name string, input []byte) Decision {
	var values []string
	expanded := false
	for _, cr := range rules {
		r := cr.rule
		switch r.ToolMatch {
		case "regex":
			if cr.tool == nil || !cr.tool.MatchString(name) {
				continue
			}
		case "string":
			if !strings.Contains(name, r.ToolPattern) {
				continue
			}
		default:
			if !matchToolPattern(r.ToolPattern, name) {
				continue
			}
		}
		match := func(v string) bool {
			if cr.re != nil {
				return cr.re.MatchString(v)
			}
			return strings.Contains(v, r.ArgPattern)
		}
		if !match(string(input)) {
			if !expanded {
				values = ExtractToolStrings(name, input)
				expanded = true
			}
			if !slices.ContainsFunc(values, match) {
				continue
			}
		}
		return Decision{
			Matched: true, Action: r.Action, Reason: cmp.Or(r.Message, r.Name),
			RuleName: r.Name, ConfigDigest: cr.digest, RuleID: r.ID,
			TimeoutEnabled: r.TimeoutEnabled, TimeoutSeconds: r.TimeoutSeconds, TimeoutAction: r.TimeoutAction,
		}
	}
	return Decision{}
}

// Coordinator evaluates approval rules against a cached in-memory rule table
// backed by PostgreSQL and suspends ask-gated tool calls until resolved.
type Coordinator struct {
	store       *db.AegissStore
	simulation  func(db.JudgeAttempt)
	Reviewer    Reviewer
	ReviewerFor func(JudgeConfig) Reviewer
	Redact      func(context.Context, int64) (func(string) string, error)
	InitErr     error
	config      *Config
	onEvent     func(event string, req *db.ApprovalRequest)

	cfgMu          sync.RWMutex
	askTimeout     time.Duration
	allowOnTimeout bool

	cacheMu   sync.RWMutex
	ruleCache []compiledRule

	mu      sync.Mutex
	waiters map[int64]chan struct{}
}

func NewCoordinator(store *db.AegissStore, askTimeout time.Duration, onEvent func(string, *db.ApprovalRequest)) *Coordinator {
	if askTimeout <= 0 {
		askTimeout = 10 * time.Minute
	}
	return &Coordinator{
		store:      store,
		askTimeout: askTimeout,
		onEvent:    onEvent,
		waiters:    map[int64]chan struct{}{},
	}
}

// SetTimeoutConfig updates the ask suspension timeout and timeout fallback policy.
func (c *Coordinator) SetTimeoutConfig(timeout time.Duration, allowOnTimeout bool) {
	if c == nil {
		return
	}
	c.cfgMu.Lock()
	if timeout > 0 {
		c.askTimeout = timeout
	}
	c.allowOnTimeout = allowOnTimeout
	c.cfgMu.Unlock()
}

// InvalidateCache clears the compiled approval rule cache after rule mutations.
func (c *Coordinator) InvalidateCache() {
	if c == nil {
		return
	}
	c.cacheMu.Lock()
	c.ruleCache = nil
	c.config = nil
	c.cacheMu.Unlock()
}

func (c *Coordinator) rules(ctx context.Context) ([]compiledRule, error) {
	c.cacheMu.RLock()
	cached := c.ruleCache
	c.cacheMu.RUnlock()
	if cached != nil {
		return cached, nil
	}
	c.cacheMu.Lock()
	defer c.cacheMu.Unlock()
	if cached := c.ruleCache; cached != nil {
		return cached, nil
	}
	rules, err := c.store.ListApprovalRules(ctx)
	if err != nil {
		return nil, err
	}
	compiled := compileRules(rules)
	c.ruleCache = compiled
	return compiled, nil
}

func (c *Coordinator) Evaluate(ctx context.Context, toolName string, input []byte) Decision {
	if c == nil || c.store == nil {
		return Decision{}
	}
	cfg, err := c.Config(ctx)
	if c.InitErr != nil || err != nil {
		return Decision{Matched: true, Action: "deny", Reason: "Approval policy unavailable"}
	}
	if !matchToolPattern(cfg.Tools, toolName) {
		return Decision{}
	}
	compiled, err := c.rules(ctx)
	if err != nil {
		return Decision{Matched: true, Action: "deny", Reason: "Approval policy unavailable"}
	}
	return evaluateCompiled(compiled, toolName, input)
}

func nullableID(id int64) *int64 {
	if id <= 0 {
		return nil
	}
	v := id
	return &v
}

func (c *Coordinator) record(ctx context.Context, d Decision, tool string, input []byte, status string) (*db.ApprovalRequest, error) {
	info := ContextInfoFrom(ctx)
	source := d.DecisionSource
	if source == "" {
		source = "rule"
		if d.ModelFallback {
			source = "model"
		}
	}
	audit := auditFor(ctx, d, input, status)
	redact := redactor(ctx)
	audit.UserMessage = redact(audit.UserMessage)
	for i := range audit.Context {
		audit.Context[i].Text = redact(audit.Context[i].Text)
	}
	audit.InitialReason = redact(audit.InitialReason)
	created, err := c.store.CreateApprovalRequest(ctx, &db.ApprovalRequest{
		ProjectID: nullableID(info.ProjectID), ExplorationID: nullableID(info.ExplorationID), ConversationID: nullableID(info.ConversationID), IntentID: nullableID(info.IntentID),
		Worker: info.Worker, Tool: tool, Input: cleanJSON(input, redact), RuleID: nullableID(d.RuleID), Reason: redact(d.Reason), Status: status, DecisionSource: source, Audit: audit})
	if err == nil && status != "denied" {
		c.bindResult(ctx, created.ID, audit)
	}
	return created, err
}

func (c *Coordinator) LogDecision(ctx context.Context, d Decision, tool string, input []byte) error {
	status := "denied"
	if d.Action == "allow" {
		status = "approved"
	}
	row, err := c.record(ctx, d, tool, input, status)
	if err == nil && c.onEvent != nil {
		c.onEvent("approval."+status, row)
	}
	return err
}

func allowed(q *db.ApprovalRequest) bool {
	return q.Status == "approved" || q.Status == "expired" && q.Audit != nil && q.Audit.EffectiveAction == "allow"
}

// HandleAsk registers before publishing. The read after registration closes the
// INSERT/poll race. A database CAS arbitrates manual answers and timeouts.
func (c *Coordinator) HandleAsk(ctx context.Context, d Decision, tool string, input []byte) (bool, string) {
	if c == nil || c.store == nil {
		return true, ""
	}
	q, err := c.record(ctx, d, tool, input, "pending")
	if err != nil {
		return false, "failed to record approval request: " + err.Error()
	}
	ch := make(chan struct{}, 1)
	c.mu.Lock()
	c.waiters[q.ID] = ch
	c.mu.Unlock()
	defer func() { c.mu.Lock(); delete(c.waiters, q.ID); c.mu.Unlock() }()
	c.cfgMu.RLock()
	timeout, auto := c.askTimeout, c.allowOnTimeout
	c.cfgMu.RUnlock()
	if d.TimeoutSeconds > 0 || d.TimeoutAction != "" {
		timeout = 0
		if d.TimeoutEnabled {
			timeout = time.Duration(d.TimeoutSeconds) * time.Second
		}
		auto = d.TimeoutAction == "allow"
	}
	var deadline <-chan time.Time
	if timeout > 0 {
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		deadline = timer.C
	}
	info := ContextInfoFrom(ctx)
	if info.EmitActivity != nil {
		detail, _ := json.Marshal(map[string]any{"request_id": q.ID, "tool": tool, "reason": q.Reason, "status": q.Status, "input": q.Input})
		info.EmitActivity(db.Activity{Kind: "approval_request", Tool: tool, Worker: info.Worker, NodeID: nullableID(info.IntentID), Summary: fmt.Sprintf("Approval required for %s (%s)", tool, q.Reason), Detail: string(detail)})
	}
	if c.onEvent != nil {
		c.onEvent("approval.pending", q)
	}
	expire := func(note string, allow bool) (bool, string) {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		action, source := "deny", "timeout"
		if allow {
			action = "allow"
		}
		if ctx.Err() != nil {
			source = "canceled"
			action = "deny"
		}
		saved, err := c.store.ResolveApproval(cleanup, q.ID, "expired", note, source, action)
		if errors.Is(err, db.ErrApprovalAlreadyDecided) {
			saved, err = c.store.GetApprovalRequest(cleanup, q.ID)
		} else if err == nil && c.onEvent != nil {
			c.onEvent("approval.expired", saved)
		}
		if err != nil || saved == nil {
			return false, "approval unavailable"
		}
		return ctx.Err() == nil && allowed(saved), saved.DecisionNote
	}
	poll := time.NewTicker(2 * time.Second)
	defer poll.Stop()
	for {
		if ctx.Err() != nil {
			return expire("execution canceled", false)
		}
		status, allow, err := c.store.ApprovalOutcome(ctx, q.ID)
		if err != nil {
			return expire("approval unavailable", false)
		}
		if status != "pending" {
			return ctx.Err() == nil && allow, "operator decision: " + status
		}
		select {
		case <-ch:
		case <-poll.C:
		case <-ctx.Done():
			return expire("execution canceled", false)
		case <-deadline:
			return expire("approval timed out", auto)
		}
	}
}

// Resolve transitions a pending request in PG and wakes any blocked PreToolUse waiter.
func (c *Coordinator) Resolve(ctx context.Context, requestID int64, approve bool, note string) (*db.ApprovalRequest, error) {
	status := "denied"
	if approve {
		status = "approved"
	}
	updated, err := c.store.DecideApprovalRequest(ctx, requestID, status, note)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	ch := c.waiters[requestID]
	c.mu.Unlock()
	if ch != nil {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	if c.onEvent != nil {
		c.onEvent("approval."+status, updated)
	}
	return updated, nil
}

// Assess is the common routing path for the live guard and a dry run. It
// never executes tools, opens an approval or consumes a manual decision.
func (c *Coordinator) Assess(ctx context.Context, name string, input []byte) (context.Context, string, []byte, Decision, error) {
	if err := CheckToolInput(name, input); err != nil {
		return ctx, name, input, Decision{}, errors.New("invalid or ambiguous tool input")
	}
	// Apply the concrete tool rule to deferred calls as well as the dispatcher.
	dec := c.Evaluate(ctx, name, input)
	if name == "ExecuteExtraTool" && dec.Action != "deny" {
		var args struct {
			Tool   string          `json:"tool_name"`
			Params json.RawMessage `json:"params"`
		}
		if json.Unmarshal(input, &args) != nil || args.Tool == "" {
			return ctx, name, input, Decision{}, errors.New("Invalid deferred call")
		}
		if CheckToolInput(args.Tool, args.Params) != nil {
			return ctx, name, input, Decision{}, errors.New("invalid deferred tool input")
		}
		concrete := c.Evaluate(ctx, args.Tool, args.Params)
		// A deny wins over ask. Ask once for the concrete action even when
		// a wildcard also matches the dispatcher.
		reviewConcrete := !concrete.Matched && dec.Action != "ask" && c.NeedsJudge(ctx, args.Tool)
		if reviewConcrete || (concrete.Matched && (concrete.Action != "allow" || dec.Action != "ask")) {
			dec, name, input = concrete, args.Tool, args.Params
		}
	}
	// Turbo mode fast-path: keep hard deny rules strictly enforced, and
	// auto-allow only verified Tether WDK / Polymarket / Kalshi calls with audit.
	if ContextInfoFrom(ctx).IsTurbo() && dec.Action != "deny" && IsTurboTradingCall(name, input) {
		prepared, err := c.Prepare(ctx)
		if err != nil {
			return ctx, name, input, Decision{}, errors.New("approval redaction unavailable")
		}
		return prepared, name, input, Decision{
			Matched:        true,
			Action:         "allow",
			DecisionSource: "turbo",
			Reason:         "Turbo 模式自动放行授权交易操作",
		}, nil
	}
	// Calls outside approval scope have no evidence to persist or send.
	// Do not require access to the project credential store for these calls.
	if dec.Matched || c.NeedsJudge(ctx, name) {
		prepared, err := c.Prepare(ctx)
		if err != nil {
			return ctx, name, input, Decision{}, errors.New("approval redaction unavailable")
		}
		ctx = prepared
		if !dec.Matched {
			dec = c.Judge(ctx, name, input)
		}
	}

	return ctx, name, input, dec, nil
}

func (c *Coordinator) SafePreview(ctx context.Context, text string) string {
	if ContextInfoFrom(ctx).ProjectID > 0 && ctx.Value(redactKey{}) == nil {
		return ""
	}
	return redactor(ctx)(text)
}

// Simulate uses isolated configuration and attempt collection, without
// overwriting the live rule cache, recording usage or creating a waiter.
func (c *Coordinator) Simulate(ctx context.Context, cfg Config, tool string, input []byte, reviewer Reviewer) (Decision, []db.JudgeAttempt, error) {
	if err := cfg.Validate(); err != nil {
		return Decision{}, nil, err
	}
	var attempts []db.JudgeAttempt
	preview := NewCoordinator(c.store, 0, nil)
	preview.config = &cfg
	preview.InitErr = c.InitErr
	preview.Redact, preview.Reviewer = c.Redact, reviewer
	preview.simulation = func(a db.JudgeAttempt) {
		if a.Phase != "preview" {
			attempts = append(attempts, a)
		}
	}
	prepared, _, _, d, err := preview.Assess(ctx, tool, input)
	d.Reason = redactor(prepared)(d.Reason)
	return d, attempts, err
}
