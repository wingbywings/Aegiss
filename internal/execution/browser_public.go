package execution

import (
	"encoding/json"
	"log"
	"net/url"
	"strings"
	"sync"

	"github.com/wingbywings/Aegiss/internal/resource"
)

func taskBrowserURL(texts ...string) string {
	for _, text := range texts {
		for _, link := range pageLink.FindAllString(text, 16) {
			if target := strings.TrimRight(link, ".,;!)]}"); resource.PublicBrowserURL(target) {
				return target
			}
		}
	}
	return ""
}

// Page scripts can request more resources while the model considers its
// next action. Keep reading independently and correlate concurrent replies.
type publicRelay struct {
	result     chan *browserObservation
	write      sync.Mutex
	errMu      sync.Mutex
	lastDocErr string
	client     *resource.PublicBrowser
}

func (p *publicRelay) setDocErr(err string) {
	p.errMu.Lock()
	p.lastDocErr = err
	p.errMu.Unlock()
}

func (p *publicRelay) takeDocErr() string {
	p.errMu.Lock()
	err := p.lastDocErr
	p.lastDocErr = ""
	p.errMu.Unlock()
	return err
}

func (c *cliSession) sendPublic(v any) error {
	c.public.write.Lock()
	defer c.public.write.Unlock()
	return c.in.Encode(v)
}

func (c *cliSession) startPublicRelay(project int64) {
	p := &publicRelay{result: make(chan *browserObservation, 1), client: resource.OpenPublicBrowser(project)}
	c.public = p
	c.remaining = 32 << 20
	go c.servePublic()
}

func (c *cliSession) servePublic() {
	defer close(c.public.result)
	var workers sync.WaitGroup
	defer c.public.client.Close()
	defer workers.Wait()
	defer c.cancel()
	slots := make(chan struct{}, 8)
	for c.out.Scan() {
		var frame browserFrame
		if json.Unmarshal(c.out.Bytes(), &frame) != nil {
			c.stats.fail("invalid_frame")
			return
		}
		if frame.Result != nil {
			frame.Result.capture, frame.Result.trace = frame.Data, frame.Trace
			select {
			case c.public.result <- frame.Result:
			case <-c.ctx.Done():
				return
			}
			continue
		}
		c.requests++
		c.stats.count(0, true)
		if frame.ID != c.requests {
			c.stats.fail("invalid_sequence")
			return
		}
		if c.requests > 256 {
			c.stats.fail("request_limit")
			return
		}
		select {
		case slots <- struct{}{}:
		case <-c.ctx.Done():
			return
		}
		workers.Add(1)
		go func() {
			defer workers.Done()
			defer func() { <-slots }()
			reply := c.public.client.Fetch(c.ctx, frame.URL, frame.Kind)
			if frame.Kind == "document" {
				if reply.Error != "" {
					if reply.Error == "synthetic_dns_blocked" {
						log.Printf("public browser blocked by synthetic DNS (198.18.0.0/15); set AEGISS_PUBLIC_DNS_FALLBACK=google or configure AEGISS_GLOBAL_PROXY")
					}
					c.public.setDocErr(reply.Error)
				} else if reply.Media != "" {
					c.public.setDocErr("")
				}
			}
			c.public.write.Lock()
			defer c.public.write.Unlock()
			c.remaining -= int64(len(reply.Body))
			c.stats.count(int64(len(reply.Body)), false)
			if c.remaining < 0 {
				c.stats.fail("byte_limit")
				c.cancel()
				return
			}
			if c.in.Encode(struct {
				ID int `json:"id"`
				resource.BrowserReply
			}{frame.ID, reply}) != nil {
				c.stats.fail("write_failed")
				c.cancel()
			}
		}()
	}
	c.streamFailure()
}

func (c *cliSession) publicAction(a browserCommand) (*browserObservation, error) {
	c.public.setDocErr("")
	if c.sendPublic(map[string]browserCommand{"action": a}) != nil {
		return nil, c.stats.fail("write_failed")
	}
	select {
	case result := <-c.public.result:
		if result == nil {
			return nil, ErrBrowserSnapshot
		}
		if len(result.Snapshot) > 48<<10 {
			return nil, c.stats.fail("snapshot_limit")
		}
		if !resource.PublicBrowserURL(result.URL) {
			if !result.Failed {
				return nil, c.stats.fail("invalid_result_url")
			}
			result.URL, result.Snapshot = "", ""
		}
		result.Notice = browserNoticeWithErr(result, c.public.takeDocErr())
		result.Command, result.Number = a.Command, c.actions
		return result, nil
	case <-c.ctx.Done():
		return nil, ErrBrowserSnapshot
	}
}

func browserNoticeWithErr(r *browserObservation, docErr string) string {
	if r.Failed {
		if docErr != "" {
			return docErr
		}
		// Only allow known worker codes into logs, never arbitrary page text.
		switch r.Notice {
		case "command_timeout", "command_failed", "redirect_limit":
			return r.Notice
		}
		return "action_failed"
	}
	return browserNotice(r)
}

func browserNotice(r *browserObservation) string {
	if r.Failed {
		return "action_failed"
	}
	if target, err := url.Parse(r.URL); err == nil {
		switch strings.Trim(strings.ToLower(target.Path), "/") {
		case "login", "signin", "sign-in", "accounts/login", "auth/login":
			return "login_page"
		}
	}
	if strings.TrimSpace(r.Snapshot) == "" {
		return "empty_snapshot"
	}
	return ""
}
