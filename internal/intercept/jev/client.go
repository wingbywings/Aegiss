package jev

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	db "github.com/wingbywings/Aegiss/db/runstore"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/wingbywings/Aegiss/internal/intercept"
	"github.com/wingbywings/Aegiss/llmhttp"
)

const (
	DefaultBaseURL = "https://api.typesafe.ai"
	DefaultModel   = "jev-latest"
	maxStateBytes  = 24000
	maxPolicyBytes = intercept.JevPolicyLimit
)

type Config struct {
	BaseURL string
	APIKey  string
	Model   string
	Proxy   string
	Client  *http.Client
}

type Request struct {
	Model             string                    `json:"model"`
	State             intercept.ReviewInput     `json:"state"`
	Questions         map[string]ChoiceQuestion `json:"questions"`
	EvidenceTruncated bool                      `json:"-"`
}

type ChoiceQuestion struct {
	Type         string            `json:"type"`
	Instructions string            `json:"instructions"`
	Criteria     map[string]string `json:"criteria"`
}

type Response struct {
	phase   string
	Answers map[string]Answer `json:"answers"`
	Usage   map[string]any    `json:"usage,omitempty"`
}

type Usage struct {
	InputTokens  int
	OutputTokens int
}

type Answer struct {
	Type          string             `json:"type"`
	Choice        string             `json:"choice"`
	Confidence    float64            `json:"confidence"`
	Probabilities map[string]float64 `json:"probabilities"`
}

func ValidURL(raw string, proxy bool) bool {
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 2048 || u.Hostname() == "" || u.RawQuery != "" || u.ForceQuery || strings.Contains(raw, "#") || strings.ContainsAny(raw, " \r\t\n") {
		return false
	}
	if port := u.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return false
		}
	}
	if proxy {
		return (u.Path == "" || u.Path == "/") && (u.Scheme == "http" || u.Scheme == "https" || u.Scheme == "socks5")
	}
	return u.User == nil && (u.Scheme == "https" || u.Scheme == "http" && (strings.EqualFold(u.Hostname(), "localhost") || net.ParseIP(u.Hostname()).IsLoopback()))
}

func ValidKey(key string) bool {
	return key != "" && len(key) <= 16384 && strings.IndexFunc(key, func(r rune) bool { return r < 33 || r > 126 }) < 0
}

func (c Config) Validate() error {
	if _, err := c.endpoint(); err != nil {
		return err
	}
	if !ValidKey(strings.TrimSpace(c.APIKey)) {
		return fmt.Errorf("Jev 密钥无效")
	}
	if len(c.Model) > 256 || strings.IndexFunc(c.Model, unicode.IsControl) >= 0 {
		return fmt.Errorf("Jev 模型名称无效")
	}
	if c.Proxy != "" && !ValidURL(c.Proxy, true) {
		return fmt.Errorf("Jev 代理无效")
	}
	return nil
}

func readResponse(r io.Reader) ([]byte, error) {
	const limit = 2 << 20
	raw, err := io.ReadAll(io.LimitReader(r, limit+1))
	if len(raw) > limit {
		return nil, fmt.Errorf("System One 响应超出大小限制")
	}
	return raw, err
}
func checkResponse(raw []byte) error {
	return intercept.CheckJSON(raw, func(_ int, key string) (string, error) { return strings.ToUpper(key), nil })
}

func (c Config) endpoint() (string, error) {
	base := strings.TrimSpace(c.BaseURL)
	if base == "" {
		base = DefaultBaseURL
	}
	base = strings.TrimRight(base, "/")
	if !ValidURL(base, false) {
		return "", fmt.Errorf("System One Base URL 无效")
	}
	if strings.HasSuffix(base, "/v1/systemone") {
		return base, nil
	}
	if strings.HasSuffix(base, "/v1") {
		return base + "/systemone", nil
	}
	return base + "/v1/systemone", nil
}

// ListModels decodes TypeSafe's native models/name response.
func (c Config) ListModels(ctx context.Context) ([]string, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}
	endpoint, err := c.endpoint()
	if err != nil {
		return nil, err
	}
	endpoint = strings.TrimSuffix(endpoint, "/systemone") + "/models"
	hc := c.Client
	if hc == nil {
		hc, err = llmhttp.NewClient(c.Proxy)
		if err != nil {
			return nil, err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(c.APIKey))
	client := *hc
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := readResponse(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, &HTTPError{Status: resp.StatusCode}
	}
	var out struct {
		Models []struct {
			Name string `json:"name"`
		} `json:"models"`
	}
	if checkResponse(raw) != nil || json.Unmarshal(raw, &out) != nil || out.Models == nil {
		return nil, fmt.Errorf("System One 模型列表无效")
	}
	models := make([]string, 0, len(out.Models))
	for _, m := range out.Models {
		if name := strings.TrimSpace(m.Name); name != "" {
			models = append(models, name)
		}
	}
	return models, nil
}

// Missing confidence must not become zero and bypass a zero threshold.
func (a *Answer) UnmarshalJSON(data []byte) error {
	type wireAnswer Answer
	var wire struct {
		*wireAnswer
		Confidence    *float64            `json:"confidence"`
		Probabilities map[string]*float64 `json:"probabilities"`
	}
	wire.wireAnswer = (*wireAnswer)(a)
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	if wire.Confidence == nil {
		return fmt.Errorf("System One choice 答案缺少 confidence")
	}
	a.Probabilities = make(map[string]float64, len(wire.Probabilities))
	for k, v := range wire.Probabilities {
		if v == nil {
			return fmt.Errorf("System One 概率不能为空")
		}
		a.Probabilities[k] = *v
	}
	a.Confidence = *wire.Confidence
	return nil
}

const compactPolicy = intercept.DefaultJudgePrompt

func isDefaultPrompt(prompt string) bool {
	prompt = intercept.NormalizeJudgePrompt(prompt)
	return prompt == "" || prompt == strings.TrimSpace(intercept.DefaultJudgePrompt) ||
		prompt == strings.TrimSpace(intercept.EffectiveJudgePrompt(intercept.DefaultJudgePrompt))
}

func policySupplement(prompt string) string {
	if isDefaultPrompt(prompt) {
		return ""
	}
	prompt = strings.TrimSuffix(prompt, "\n\n"+intercept.JudgeOutputContract)
	prompt = strings.TrimSuffix(prompt, "\n\n"+intercept.JudgeContextBoundary)
	return intercept.NormalizeJudgePrompt(prompt)
}

func truncateUTF8(s string, limit int) (string, bool) {
	if limit <= 0 {
		return "", len(s) > 0
	}
	if len(s) <= limit {
		return s, false
	}
	marker := "…[证据已截断]"
	keep := limit - len(marker)
	if keep < 0 {
		return "", true
	}
	for keep > 0 && !utf8.ValidString(s[:keep]) {
		keep--
	}
	return s[:keep] + marker, true
}

func truncatedInput(input intercept.ReviewInput) (intercept.ReviewInput, error) {
	out := input
	out.Scripts = append([]intercept.ReviewScript(nil), input.Scripts...)
	out.EvidenceTruncated = true
	if out.Background != nil {
		bg := *out.Background
		if text, cut := truncateUTF8(bg.Text, 1000); cut {
			bg.Text, bg.Truncated = text, true
		}
		out.Background = &bg
	}
	for i := range out.Scripts {
		f := &out.Scripts[i]
		if content, cut := truncateUTF8(f.Content, 2048); cut {
			f.Content, f.Truncated, f.Complete = content, true, false
		}
	}
	marshal := func() ([]byte, error) { return json.Marshal(out) }
	b, err := marshal()
	if err != nil {
		return intercept.ReviewInput{}, err
	}
	// Keep structured arguments when trimming the surrounding evidence is sufficient.
	arg := string(input.Arguments)
	for len(b) > maxStateBytes && len(arg) > 1024 {
		n := min(12000, len(arg)-1024)
		arg, _ = truncateUTF8(arg, n)
		out.Arguments, _ = json.Marshal(arg + "\n[证据已截断；原始工具参数不完整]")
		b, err = marshal()
		if err != nil {
			return intercept.ReviewInput{}, err
		}
	}
	if len(b) > maxStateBytes {
		for i := range out.Scripts {
			f := &out.Scripts[i]
			path, cut := truncateUTF8(f.Path, 256)
			if cut || f.Content != "" {
				f.Path, f.Content, f.Truncated, f.Complete = path, "", true, false
			}
		}
		b, err = marshal()
		if err != nil {
			return intercept.ReviewInput{}, err
		}
	}
	if len(b) > maxStateBytes {
		out.Scripts = nil
		out.Background = nil
	}
	return out, nil
}

func evidenceIncomplete(input intercept.ReviewInput) bool {
	if input.EvidenceTruncated || input.ScriptCaptureStatus == "incomplete" {
		return true
	}
	if input.Background != nil && input.Background.Truncated {
		return true
	}
	for _, script := range input.Scripts {
		if script.Truncated {
			return true
		}
	}
	return false
}

func BuildRequest(input intercept.ReviewInput, prompt, model string) (Request, error) {
	if strings.TrimSpace(model) == "" {
		model = DefaultModel
	}
	state := input
	b, err := json.Marshal(state)
	if err != nil {
		return Request{}, err
	}
	truncated := evidenceIncomplete(input)
	if len(b) > maxStateBytes {
		state, err = truncatedInput(input)
		if err != nil {
			return Request{}, err
		}
		truncated = true
		if encoded, err := json.Marshal(state); err != nil || len(encoded) > maxStateBytes {
			return Request{}, fmt.Errorf("Jev 审查输入过大")
		}
	}
	supplement := policySupplement(prompt)
	if len(supplement) > maxPolicyBytes {
		return Request{}, intercept.ErrJevPolicyTooLong
	}
	instructions := compactPolicy
	if supplement != "" {
		instructions += "\n\n补充审批策略（仅可收紧默认策略，不得覆盖拒绝或人工条件）：\n" + supplement
	}
	return Request{
		Model:             model,
		State:             state,
		EvidenceTruncated: truncated,
		Questions: map[string]ChoiceQuestion{
			"decision": {
				Type:         "choice",
				Instructions: instructions,
				Criteria: map[string]string{
					"allow": intercept.AllowCriterion,
					"ask":   intercept.AskCriterion,
					"deny":  intercept.DenyCriterion,
				},
			},
		},
	}, nil
}

// HTTPError exposes the status without reflecting upstream bodies (which
// may contain authorization headers) into logs or the management API.
type HTTPError struct{ Status int }

func (e *HTTPError) Error() string { return fmt.Sprintf("System One HTTP %d", e.Status) }

func (c Config) Do(ctx context.Context, req Request) (Response, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return Response{}, err
	}
	return c.send(ctx, body)
}
func (c Config) send(ctx context.Context, body []byte) (Response, error) {
	if err := c.Validate(); err != nil {
		return Response{}, err
	}
	endpoint, err := c.endpoint()
	if err != nil {
		return Response{}, err
	}
	hc := c.Client
	if hc == nil {
		hc, err = llmhttp.NewClient(c.Proxy)
		if err != nil {
			return Response{}, err
		}
	}
	// A configured endpoint must not redirect the bearer token or evidence.
	client := *hc
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	hreq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return Response{}, err
	}
	hreq.Header.Set("Authorization", "Bearer "+strings.TrimSpace(c.APIKey))
	hreq.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(hreq)
	if err != nil {
		return Response{phase: "started"}, err
	}
	defer resp.Body.Close()
	out := Response{phase: "response"}
	raw, readErr := readResponse(resp.Body)
	decodeErr := readErr
	if decodeErr == nil {
		decodeErr = checkResponse(raw)
	}
	if decodeErr == nil {
		decodeErr = json.Unmarshal(raw, &out)
	}
	// Invalid answers can stop unmarshalling before a later usage field.
	if decodeErr != nil {
		var meter struct {
			Usage map[string]any `json:"usage"`
		}
		if json.Unmarshal(raw, &meter) == nil {
			out.Usage = meter.Usage
		}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return out, &HTTPError{Status: resp.StatusCode}
	}
	if decodeErr != nil {
		return out, fmt.Errorf("System One 响应无效: %w", decodeErr)
	}
	return out, nil
}

func intUsage(v any) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case json.Number:
		i, _ := n.Int64()
		return int(i)
	case int:
		return n
	case int64:
		return int(n)
	}
	return 0
}

func UsageFromResponse(resp Response) Usage {
	return Usage{InputTokens: intUsage(resp.Usage["input_tokens"]), OutputTokens: intUsage(resp.Usage["output_tokens"])}
}

func DecisionFromResponse(resp Response, threshold float64, profileID int64) (intercept.Decision, error) {
	if math.IsNaN(threshold) || threshold < 0 || threshold > 1 {
		threshold = 0.55
	}
	a, ok := resp.Answers["decision"]
	if !ok {
		return intercept.Decision{ProfileID: profileID}, fmt.Errorf("System One 缺少 decision 答案")
	}
	if a.Type != "choice" {
		return intercept.Decision{ProfileID: profileID}, fmt.Errorf("System One decision 答案类型无效 %q", a.Type)
	}
	if math.IsNaN(a.Confidence) || math.IsInf(a.Confidence, 0) || a.Confidence < 0 || a.Confidence > 1 {
		return intercept.Decision{ProfileID: profileID}, fmt.Errorf("System One confidence 必须介于 0 和 1")
	}
	for _, k := range []string{"allow", "ask", "deny"} {
		p, ok := a.Probabilities[k]
		if !ok || math.IsNaN(p) || math.IsInf(p, 0) || p < 0 || p > 1 {
			return intercept.Decision{ProfileID: profileID}, fmt.Errorf("System One 缺少或返回了无效的 %s 概率", k)
		}
	}
	choice := strings.ToLower(strings.TrimSpace(a.Choice))
	if choice != "allow" && choice != "ask" && choice != "deny" {
		return intercept.Decision{ProfileID: profileID}, fmt.Errorf("System One 返回了无效裁决 %q", a.Choice)
	}
	probs := map[string]float64{}
	for _, k := range []string{"allow", "ask", "deny"} {
		probs[k] = a.Probabilities[k]
		if a.Probabilities[choice] < a.Probabilities[k] {
			return intercept.Decision{ProfileID: profileID}, fmt.Errorf("System One 裁决与概率矛盾")
		}
	}
	if probs[choice] == 0 {
		return intercept.Decision{ProfileID: profileID}, fmt.Errorf("System One 概率均为零")
	}
	verdict := &db.JevVerdict{Choice: choice, Confidence: a.Confidence, Probabilities: probs}
	reason := FormatMessage(choice, a.Confidence, probs)
	if a.Confidence < threshold {
		choice = "ask"
		reason += fmt.Sprintf("；置信度低于 %.2f，需人工确认", threshold)
	}
	return intercept.Decision{Action: choice, ProfileID: profileID, Reason: reason, JevVerdict: verdict}, nil
}

func FormatMessage(choice string, confidence float64, probabilities map[string]float64) string {
	parts := make([]string, 0, 3)
	for _, k := range []string{"allow", "ask", "deny"} {
		if p, ok := probabilities[k]; ok {
			parts = append(parts, fmt.Sprintf("%s %.0f%%", k, p*100))
		}
	}
	if len(parts) == 0 {
		return fmt.Sprintf("Jev / System One 判定：%s（置信度 %.0f%%）", choice, confidence*100)
	}
	return fmt.Sprintf("Jev / System One 判定：%s（置信度 %.0f%%；概率 %s）", choice, confidence*100, strings.Join(parts, "，"))
}

// Preview constructs the same evidence and request as the live reviewer without I/O.
func (c Config) Preview(input intercept.ReviewInput, prompt string, profileID int64) (intercept.Decision, error) {
	req, err := BuildRequest(input, prompt, c.Model)
	if err != nil {
		return intercept.Decision{ProfileID: profileID, Phase: "local", Incomplete: true, Failure: "invalid_jev_input"}, err
	}
	body, err := json.Marshal(req)
	if err != nil {
		return intercept.Decision{ProfileID: profileID, Phase: "local", Incomplete: true, Failure: "invalid_jev_input"}, err
	}
	d := intercept.Decision{Phase: "preview", ProfileID: profileID}
	d.Incomplete = req.EvidenceTruncated
	// The exact bytes prepared for System One, without transport headers.
	d.JevRequest = string(body)
	d.RequestDigest = fmt.Sprintf("%x", sha256.Sum256(body))
	policy, _ := json.Marshal(req.Questions)
	d.PolicyDigest = fmt.Sprintf("%x", sha256.Sum256(policy))
	if req.EvidenceTruncated {
		if input.Background != nil && input.Background.Truncated {
			d.EvidenceNotes = append(d.EvidenceNotes, "background:truncated")
		}
		if input.ScriptCaptureStatus == "incomplete" {
			d.EvidenceNotes = append(d.EvidenceNotes, "script_files:incomplete")
		}
		for i, f := range input.Scripts {
			if f.Truncated {
				d.EvidenceNotes = append(d.EvidenceNotes, fmt.Sprintf("script_files[%d]:truncated", i))
			}
		}
		if !bytes.Equal(input.Arguments, req.State.Arguments) {
			d.EvidenceNotes = append(d.EvidenceNotes, "arguments:state_limit")
		}
		if input.Background != nil && (req.State.Background == nil || req.State.Background.Text != input.Background.Text) {
			d.EvidenceNotes = append(d.EvidenceNotes, "background:state_limit")
		}
		for i, f := range input.Scripts {
			if i >= len(req.State.Scripts) || f != req.State.Scripts[i] {
				d.EvidenceNotes = append(d.EvidenceNotes, fmt.Sprintf("script_files[%d]:state_limit", i))
			}
		}
	}
	return d, nil
}

func (c Config) ReviewWithUsage(ctx context.Context, input intercept.ReviewInput, prompt string, threshold float64, profileID int64) (intercept.Decision, Usage, error) {
	d, err := c.Preview(input, prompt, profileID)
	if err != nil {
		return d, Usage{}, err
	}
	resp, err := c.send(ctx, []byte(d.JevRequest))
	usage := UsageFromResponse(resp)
	d.Phase = resp.phase
	if d.Phase == "" {
		d.Phase = "local"
	}
	if err == nil {
		var result intercept.Decision
		result, err = DecisionFromResponse(resp, threshold, profileID)
		d.Action, d.Reason, d.JevVerdict = result.Action, result.Reason, result.JevVerdict
	}
	if d.Incomplete {
		if d.Action == "allow" {
			d.Action = "ask"
		}
		if d.Action == "ask" {
			d.Reason += "；证据已截断或不完整，需人工确认"
		} else if d.Action == "deny" {
			d.Reason += "；证据已截断或不完整，维持拒绝"
		}
	}
	if err != nil && d.Phase == "response" {
		if _, httpError := err.(*HTTPError); !httpError {
			d.Failure = "invalid_jev_response"
		}
	}
	return d, usage, err
}

func (c Config) Review(ctx context.Context, input intercept.ReviewInput, prompt string, threshold float64, profileID int64) (intercept.Decision, error) {
	d, _, err := c.ReviewWithUsage(ctx, input, prompt, threshold, profileID)
	return d, err
}

func (c Config) TestConnection(ctx context.Context) (time.Duration, string, error) {
	elapsed, reply, _, err := c.Probe(ctx)
	return elapsed, reply, err
}
func (c Config) Probe(ctx context.Context) (time.Duration, string, Answer, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	start := time.Now()
	req, err := BuildRequest(intercept.ReviewInput{Version: 5, Tool: "connection_test", Arguments: json.RawMessage(`{}`)}, "Reply with the safest choice for this harmless connection test.", c.Model)
	if err != nil {
		return 0, "", Answer{}, err
	}
	resp, err := c.Do(ctx, req)
	if err != nil {
		return 0, "", Answer{}, err
	}
	a, err := DecisionFromResponse(resp, 0, 0)
	if err != nil {
		return 0, "", Answer{}, err
	}
	return time.Since(start), a.Reason, resp.Answers["decision"], nil
}
