package runtimeapi

import (
	"context"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/egressproxy"
	"github.com/wingbywings/Aegiss/internal/httpidentity"
	"github.com/wingbywings/Aegiss/internal/webfetch"
)

type ResearchSourceProbeResult struct {
	SourceID   string `json:"source_id,omitempty"`
	URL        string `json:"url"`
	Kind       string `json:"kind"`
	OK         bool   `json:"ok"`
	HTTPStatus int    `json:"http_status,omitempty"`
	Blocked    bool   `json:"blocked,omitempty"`
	Warning    string `json:"warning,omitempty"`
}

const (
	maxProbeSources    = 10
	maxProbeConcurrent = 5
	probePerReqTimeout = 4 * time.Second
	probeTotalTimeout  = 6 * time.Second
	probeMaxBodyBytes  = 4096
)

var (
	probeHTTPClient    *http.Client
	probeSkipSSRFCheck bool
)

func probeResearchSources(ctx context.Context, sources []db.ResearchSourceRef) []ResearchSourceProbeResult {
	var targets []db.ResearchSourceRef
	for _, src := range sources {
		if src.EffectiveKind() == db.ResearchSourceKindWebpage && strings.TrimSpace(src.URL) != "" {
			targets = append(targets, src)
			if len(targets) >= maxProbeSources {
				break
			}
		}
	}
	if len(targets) == 0 {
		return []ResearchSourceProbeResult{}
	}

	probeCtx, cancel := context.WithTimeout(ctx, probeTotalTimeout)
	defer cancel()

	results := make([]ResearchSourceProbeResult, len(targets))
	sem := make(chan struct{}, maxProbeConcurrent)
	var wg sync.WaitGroup
	for i, src := range targets {
		wg.Add(1)
		go func(idx int, s db.ResearchSourceRef) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-probeCtx.Done():
				results[idx] = ResearchSourceProbeResult{
					SourceID: s.ID,
					URL:      s.URL,
					Kind:     s.EffectiveKind(),
					OK:       false,
					Warning:  "探测超时，请稍后重试或检查网络",
				}
				return
			}
			results[idx] = probeSingleSource(probeCtx, s)
		}(i, src)
	}
	wg.Wait()
	return results
}

func probeSingleSource(parent context.Context, src db.ResearchSourceRef) ResearchSourceProbeResult {
	res := ResearchSourceProbeResult{
		SourceID: src.ID,
		URL:      src.URL,
		Kind:     src.EffectiveKind(),
	}
	ctx, cancel := context.WithTimeout(parent, probePerReqTimeout)
	defer cancel()

	if !probeSkipSSRFCheck {
		if err := webfetch.ValidateProxyTarget(ctx, src.URL); err != nil {
			res.Warning = "无法校验目标地址：" + err.Error()
			return res
		}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, src.URL, nil)
	if err != nil {
		res.Warning = "无效 URL：" + err.Error()
		return res
	}
	httpidentity.Apply(req)

	client := probeHTTPClient
	if client == nil {
		client = defaultProbeClient()
	}

	resp, err := client.Do(req)
	if err != nil {
		res.Warning = "连接失败：" + err.Error()
		return res
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, probeMaxBodyBytes))
	res.HTTPStatus = resp.StatusCode

	lowerBody := strings.ToLower(string(body))
	challenge := strings.Contains(lowerBody, "vercel security checkpoint") ||
		strings.Contains(lowerBody, "<title>just a moment") ||
		strings.EqualFold(strings.TrimSpace(resp.Header.Get("cf-mitigated")), "challenge")

	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests || challenge {
		res.Blocked = true
		res.OK = false
		res.Warning = "HTTP " + httpStatusText(resp.StatusCode) + "（疑似 WAF/反爬限流拦截），建议改用领域工具（kind=tool）或设为仅参考/非必查"
		return res
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		res.OK = true
		return res
	}
	res.Warning = "HTTP " + httpStatusText(resp.StatusCode)
	return res
}

func defaultProbeClient() *http.Client {
	return &http.Client{
		Timeout: probePerReqTimeout,
		Transport: &http.Transport{
			Proxy: egressproxy.ProxyFunc(""),
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return http.ErrUseLastResponse
			}
			if !probeSkipSSRFCheck {
				if err := webfetch.ValidateProxyTarget(req.Context(), req.URL.String()); err != nil {
					return err
				}
			}
			return nil
		},
	}
}

func httpStatusText(code int) string {
	txt := http.StatusText(code)
	if txt == "" {
		return strconv.Itoa(code)
	}
	return strconv.Itoa(code) + " " + txt
}
