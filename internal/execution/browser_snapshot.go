package execution

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"time"
)

var ErrBrowserSnapshot = errors.New("browser worker returned an invalid response")

type BrowserSource struct {
	ProjectID int64
	imageID   string
	cli       bool
	public    bool
	extended  bool
}

func OpenBrowserSource(ctx context.Context, project int64, image string) (*BrowserSource, error) {
	imageID, err := resolvePinnedWorker(ctx, project, image)
	if err != nil {
		return nil, err
	}
	return inspectBrowserSource(ctx, project, imageID), nil
}

// DiscoverBrowser only trusts the locally installed worker tag, pinned to
// its inspected image ID. It never pulls an image or enables other resources.
func DiscoverBrowser(ctx context.Context) *BrowserSource {
	id, err := ResolveDockerWorker(ctx, "aegiss-browser-worker:local")
	if err != nil {
		return nil
	}
	source := inspectBrowserSource(ctx, 0, id)
	if !source.public {
		return nil
	}
	return source
}

func inspectBrowserSource(ctx context.Context, project int64, imageID string) *BrowserSource {
	// v1 is fixed-site only. v3 adds ReAct exports, diagnostics and tabs.
	probe, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	label, err := exec.CommandContext(probe, "docker", "image", "inspect", "--format", `{{index .Config.Labels "io.aegiss.playwright-cli"}}`, imageID).Output()
	version := strings.TrimSpace(string(label))
	extended := err == nil && version == "3"
	public := extended || err == nil && version == "2"
	return &BrowserSource{ProjectID: project, imageID: imageID, cli: public || err == nil && version == "1", public: public, extended: extended}
}

func (s *BrowserSource) Identity() string { return s.imageID }

func (e Engine) BrowserExportsReady(project int64) bool {
	return e.BrowserCLIReady(project) && e.Browser.extended
}
