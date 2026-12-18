package modelprovider

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/Autumn-27/norma/agentcore"
	"github.com/Autumn-27/norma/compaction"
	"github.com/Autumn-27/norma/llm"
	acperm "github.com/Autumn-27/norma/permission"
	actool "github.com/Autumn-27/norma/tool"
	"github.com/Autumn-27/norma/transcript"
	"github.com/wingbywings/Aegiss/llmhttp"
	"github.com/wingbywings/Aegiss/llmrec"
)

// RetryDelay mirrors Norma v0.4.3 expBackoff for both the policy display
// and Gemini. The first retry has index zero.
func RetryDelay(index int) time.Duration {
	return 500 * time.Millisecond << min(index, 4)
}

// Config describes one LLM provider profile, aligned with ARTEX's agent.Config.
type Config struct {
	Format           llm.Format
	BaseURL          string
	APIKey           string
	Model            string
	Proxy            string
	RatePerSecond    float64
	RatePerMinute    float64
	ContextWindowK   int
	ThinkingType     string
	ReasoningEffort  string
	Stream           bool
	MaxTokens        int
	MaxTokensField   string
	SessionHeaderKey string
	SingleAttempt    bool
}

const (
	ConnectRetries        = 3
	EmptyRetries          = 2
	ConnectionTestTimeout = 30 * time.Second

	defaultWindowK = 200
	minWindowK     = 32
	maxWindowK     = 1000
)

func (c Config) CompactionWindow() int {
	k := c.ContextWindowK
	if k <= 0 {
		k = defaultWindowK
	}
	if k < minWindowK {
		k = minWindowK
	}
	if k > maxWindowK {
		k = maxWindowK
	}
	return k * 1000
}

func CompactionConfig(windowTokens int) *compaction.Config {
	if windowTokens <= 0 {
		windowTokens = defaultWindowK * 1000
	}
	return &compaction.Config{ContextWindow: windowTokens}
}

// ConfigFrom normalizes provider, model, baseURL, apiKey and proxy into a Config.
func ConfigFrom(provider, model, baseURL, apiKey, proxy string) Config {
	c := Config{
		Model:   strings.TrimSpace(model),
		BaseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		APIKey:  strings.TrimSpace(apiKey),
		Proxy:   strings.TrimSpace(proxy),
		Stream:  true,
	}
	switch strings.TrimSpace(provider) {
	case "openai":
		c.Format = llm.FormatOpenAI
		c.BaseURL = strings.TrimRight(strings.TrimSuffix(c.BaseURL, "/chat/completions"), "/")
		if c.Model == "" {
			c.Model = "gpt-4o"
		}
	case "openai-responses":
		c.Format = llm.FormatOpenAIResponses
		c.BaseURL = strings.TrimRight(strings.TrimSuffix(c.BaseURL, "/responses"), "/")
		if c.Model == "" {
			c.Model = "gpt-5"
		}
	case "gemini":
		c.Format = FormatGemini
		c.BaseURL = NormalizeGeminiBaseURL(c.BaseURL)
		if c.Model == "" {
			c.Model = DefaultGeminiModel
		}
	default:
		c.Format = llm.FormatAnthropic
		c.BaseURL = strings.TrimRight(strings.TrimSuffix(c.BaseURL, "/v1/messages"), "/")
		if c.Model == "" {
			c.Model = "claude-opus-4-8"
		}
	}
	return c
}

func (c Config) Provider() string {
	switch c.Format {
	case llm.FormatOpenAI:
		return "openai"
	case llm.FormatOpenAIResponses:
		return "openai-responses"
	case FormatGemini:
		return "gemini"
	default:
		return "anthropic"
	}
}

func (c Config) NewProvider() (llm.Provider, error) {
	return c.NewProviderWithLimiter(&RequestLimiter{})
}

func (c Config) NewProviderWithLimiter(limiter *RequestLimiter) (llm.Provider, error) {
	client, err := quotaAwareHTTPClient(c.Proxy, c.SessionHeaderKey)
	if err != nil {
		return nil, err
	}
	return c.newProvider(client, limiter)
}

func (c Config) newProvider(client *http.Client, limiter *RequestLimiter) (llm.Provider, error) {
	if limiter == nil {
		limiter = &RequestLimiter{}
	}
	if err := limiter.Configure(c.RatePerSecond, c.RatePerMinute); err != nil {
		return nil, err
	}
	client.Transport = rateLimitedTransport{base: client.Transport, limiter: limiter}
	lc := llm.Config{
		Format:          c.Format,
		BaseURL:         c.BaseURL,
		APIKey:          c.APIKey,
		Model:           c.Model,
		HTTPClient:      client,
		ThinkingType:    c.ThinkingType,
		ReasoningEffort: c.ReasoningEffort,
		MaxTokensField:  c.MaxTokensField,
		// Norma v0.4.3 and Gemini use 0.5s, 1s, 2s exponential backoff.
		MaxRetries:           ConnectRetries,
		EmptyResponseRetries: EmptyRetries,
	}
	if c.SingleAttempt {
		lc.MaxRetries, lc.EmptyResponseRetries = -1, -1
	}
	if c.Format == FormatGemini {
		return NewGemini(lc, client)
	}
	return llm.NewProvider(lc)
}

var nonFailoverHTTPStatus = regexp.MustCompile(`(?:status(?:\s+code)?|http(?:\s+status)?)\s*[=:]?\s*(?:401|403|5\d\d)\b`)
var transientQuotaLimit = regexp.MustCompile(`(?i)(?:\b(?:rpm|tpm|rpd|qps)\b|quota[_\s-]*metric|rate[_\s-]*limit|too many requests|(?:requests?|tokens?)\s+(?:per|/)\s*(?:second|minute)|(?:per|/)\s*(?:second|minute)\s+(?:requests?|tokens?)|generate[_\s-]*requests[_\s-]*(?:per|/)?\s*(?:minute|second)|tokens?[_\s-]*per[_\s-]*(?:minute|second))`)

func IsQuotaExhaustedMessage(message string) bool {
	message = strings.ToLower(message)
	if nonFailoverHTTPStatus.MatchString(message) {
		return false
	}
	if transientQuotaLimit.MatchString(message) {
		return false
	}
	markers := []string{
		"insufficient_quota", "quota_exceeded", "quota exceeded", "quota exhausted",
		"exceeded your current quota", "billing_hard_limit_reached",
		"billing hard limit", "billing_not_active", "credit balance", "insufficient credit",
		"insufficient balance", "balance is too low", "payment required", "status 402",
		"gousagelimiterror", "usage limit reached", "usage_limit_reached",
		"usage limit exceeded", "exceeded your usage limit", "reached your usage limit",
		"余额不足", "额度不足", "额度已用尽", "欠费",
	}
	for _, marker := range markers {
		if strings.Contains(message, marker) {
			return true
		}
	}
	return strings.Contains(message, "resource_exhausted") &&
		!strings.Contains(message, "rate limit") &&
		!strings.Contains(message, "too many requests")
}

// quotaAwareTransport injects SessionHeaderKey, records raw wire bodies into
// llmrec.Capture, and normalizes explicit quota-exhausted 429 responses to 402
// so llmpool/retry layers fail over immediately.
type quotaAwareTransport struct {
	base             http.RoundTripper
	sessionHeaderKey string
}

func (t quotaAwareTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if t.sessionHeaderKey != "" {
		if sid := transcript.SessionIDFrom(req.Context()); sid != "" {
			req.Header.Set(t.sessionHeaderKey, sid)
		}
	}
	capt := llmrec.CaptureFrom(req.Context())
	capt.SetRequest(requestBodySnapshot(req))

	resp, err := t.base.RoundTrip(req)
	if err != nil || resp == nil {
		return resp, err
	}
	resp.Body = capt.TeeResponse(resp.StatusCode, resp.Body)

	if resp.StatusCode != http.StatusTooManyRequests {
		return resp, nil
	}
	body, readErr := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	resp.Body = io.NopCloser(bytes.NewReader(body))
	resp.ContentLength = int64(len(body))
	if readErr != nil {
		return resp, nil
	}
	if IsQuotaExhaustedMessage(string(body)) {
		resp.StatusCode = http.StatusPaymentRequired
		resp.Status = "402 Payment Required"
	}
	return resp, nil
}

func requestBodySnapshot(req *http.Request) string {
	if req.GetBody == nil {
		return ""
	}
	rc, err := req.GetBody()
	if err != nil {
		return ""
	}
	defer rc.Close()
	b, err := io.ReadAll(rc)
	if err != nil {
		return ""
	}
	return string(b)
}

func quotaAwareHTTPClient(proxy, sessionHeaderKey string) (*http.Client, error) {
	client, err := llmhttp.NewClient(proxy)
	if err != nil {
		return nil, err
	}
	client.Transport = quotaAwareTransport{base: client.Transport, sessionHeaderKey: strings.TrimSpace(sessionHeaderKey)}
	return client, nil
}

func logTestConnection(c Config, capt *llmrec.Capture) {
	attempts := capt.Attempts()
	if len(attempts) == 0 {
		log.Printf("[llm-test] %s / %s @ %s — no HTTP request sent", c.Provider(), c.Model, c.BaseURL)
		return
	}
	for i, a := range attempts {
		log.Printf("[llm-test] %s / %s @ %s — attempt %d/%d HTTP %d: %s",
			c.Provider(), c.Model, c.BaseURL, i+1, len(attempts), a.Status, clipBody(a.Body))
	}
}

func clipBody(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "(empty)"
	}
	const max = 4096
	if len(s) > max {
		return s[:max] + fmt.Sprintf("...(truncated, %d bytes total)", len(s))
	}
	return s
}

// TestConnection makes a minimal real completion (honoring the profile's Stream
// mode) to verify the provider/model/endpoint/key work end-to-end.
func TestConnection(ctx context.Context, c Config) (time.Duration, string, error) {
	prov, err := c.NewProvider()
	if err != nil {
		return 0, "", err
	}
	ctx, cancel := context.WithTimeout(ctx, ConnectionTestTimeout)
	defer cancel()
	ctx, capt := llmrec.NewCapture(ctx)
	defer logTestConnection(c, capt)
	ctx = transcript.WithSessionID(ctx, "conntest-"+transcript.NewSessionID())
	start := time.Now()
	reply, err := agentcore.Run(ctx, agentcore.Options{
		Provider:               prov,
		Tools:                  []actool.CoreTool{},
		DisableBackgroundTasks: true,
		SystemPrompt:           []string{"你是连接测试。直接输出两个字符 OK 即可，不要思考、不要解释、不要别的。"},
		PermissionMode:         acperm.ModeBypass,
		MaxTurns:               1,
		MaxTokens:              8192,
		NonStreaming:           !c.Stream,
	}, "ping")
	lat := time.Since(start)
	if err != nil {
		return lat, "", err
	}
	reply = strings.TrimSpace(reply)
	if reply == "" {
		return lat, "", fmt.Errorf("模型无回复内容（请求已通，但未返回任何文本）")
	}
	return lat, reply, nil
}
