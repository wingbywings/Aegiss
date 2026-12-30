package toolguard

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/wingbywings/Aegiss/internal/sandbox"
)

type workspaceKey struct{}
type libraryKey struct{}

// WithWorkspace scopes local processes started by a ReAct session. File tools
// operate on the same root, including a worker's task-wide collaboration area.
func WithWorkspace(ctx context.Context, root string) context.Context {
	return context.WithValue(ctx, workspaceKey{}, root)
}

// WithLibrary grants read-only local access to the domain's library mirror.
func WithLibrary(ctx context.Context, root string) context.Context {
	return context.WithValue(ctx, libraryKey{}, root)
}

func hasWorkspace(ctx context.Context) bool { return ctx.Value(workspaceKey{}) != nil }

// ConfineLocal drops the server environment and runs only with an OS workspace
// boundary. The caller must supply explicit per-command variables separately.
func ConfineLocal(ctx context.Context, cmd *exec.Cmd, extra []string) error {
	root, scoped := ctx.Value(workspaceKey{}).(string)
	if !scoped {
		return nil
	}
	if root == "" || cmd.Dir == "" {
		return errors.New("workspace required")
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	cmd.Dir, err = filepath.Abs(cmd.Dir)
	if err != nil {
		return err
	}
	real, err := filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	dir, err := filepath.EvalSymlinks(cmd.Dir)
	if err != nil {
		return err
	}
	if rel, e := filepath.Rel(real, dir); e != nil || !filepath.IsLocal(rel) {
		return errors.New("invalid command working directory")
	}
	cmd.Dir = dir
	libReal := ""
	if rawLib, ok := ctx.Value(libraryKey{}).(string); ok && rawLib != "" {
		if absLib, lerr := filepath.Abs(rawLib); lerr == nil {
			if resolvedLib, rerr := filepath.EvalSymlinks(absLib); rerr == nil {
				if st, serr := os.Stat(resolvedLib); serr == nil && st.IsDir() {
					libReal = resolvedLib
				}
			}
		}
	}
	pycachePrefix := filepath.Join(real, ".tmp", ".aegiss-pycache")
	if runtime.GOOS == "linux" {
		pycachePrefix = "/tmp/.aegiss-pycache"
	}
	baseEnv := []string{
		"PATH=" + os.Getenv("PATH"),
		"LANG=en_US.UTF-8",
		"HOME=" + real,
		"PYTHONPYCACHEPREFIX=" + pycachePrefix,
		"PYTHONDONTWRITEBYTECODE=1",
		"GIT_CONFIG_COUNT=3",
		"GIT_CONFIG_KEY_0=core.hooksPath",
		"GIT_CONFIG_VALUE_0=/dev/null",
		"GIT_CONFIG_KEY_1=core.fsmonitor",
		"GIT_CONFIG_VALUE_1=false",
		"GIT_CONFIG_KEY_2=protocol.file.allow",
		"GIT_CONFIG_VALUE_2=user",
	}
	if libReal != "" {
		if runtime.GOOS == "linux" {
			baseEnv = append(baseEnv, "AEGISS_LIBRARY="+sandbox.ContainerLibraryDir)
		} else {
			baseEnv = append(baseEnv, "AEGISS_LIBRARY="+libReal)
		}
	}
	cmd.Env = MergeEnv(baseEnv, extra)
	exe, err := filepath.EvalSymlinks(cmd.Path)
	if err != nil {
		return err
	}
	var args []string
	switch runtime.GOOS {
	case "darwin":
		// Named parameters avoid interpolating a user-controlled path in the profile.
		parent := filepath.Dir(real)
		switch filepath.Base(parent) {
		case "explorations", "sessions", "conversations":
			parent = filepath.Dir(parent)
		}
		libRule := ""
		args = []string{"/usr/bin/sandbox-exec", "-D", "ROOT=" + real, "-D", "PARENT=" + parent, "-D", "PROGRAM=" + exe}
		if libReal != "" {
			args = append(args, "-D", "LIBRARY="+libReal)
			libRule = `
 (allow file-read* (subpath (param "LIBRARY")))`
		}
		var netRules strings.Builder
		for _, port := range ProtectedLocalPorts() {
			fmt.Fprintf(&netRules, "\n (deny network-outbound (remote tcp \"localhost:%d\"))", port)
		}
		netRules.WriteString("\n (deny network-outbound (remote unix-socket (subpath \"/tmp\")) (remote unix-socket (subpath \"/private/tmp\")))")
		args = append(args, "-p", `(version 1)
 (allow default)
 (deny file-write*)
 (deny file-read* (subpath "/Users") (subpath "/Volumes") (subpath "/private/var/folders") (subpath "/private/tmp") (subpath "/private/var/tmp"))
 (allow file-read-metadata)
 (allow file-read* (subpath "/System") (subpath "/private/preboot") (subpath "/private/var/db/dyld") (subpath "/Library") (subpath "/bin") (subpath "/usr") (subpath "/sbin") (subpath "/opt/homebrew") (subpath "/private/etc") (literal (param "PROGRAM")))
 (deny file-read* (subpath (param "PARENT")))
 (allow file-read-metadata)
 (allow file-read* file-write* (subpath (param "ROOT")) (subpath "/dev"))`+libRule+netRules.String()+`
 (deny process-info* (target others))
 (deny signal (target others))`)
	case "linux":
		bwrap, e := exec.LookPath("bwrap")
		if e != nil {
			return missingBubblewrapError()
		}
		args = []string{bwrap, "--die-with-parent", "--unshare-pid", "--unshare-ipc", "--new-session", "--proc", "/proc", "--dev", "/dev", "--tmpfs", "/tmp"}
		for _, p := range []string{"/usr", "/bin", "/sbin", "/lib", "/lib64", "/etc/ssl", "/etc/resolv.conf", "/etc/hosts", "/etc/passwd"} {
			args = append(args, "--ro-bind-try", p, p)
		}
		if libReal != "" {
			args = append(args, "--ro-bind", libReal, sandbox.ContainerLibraryDir)
			if libReal != sandbox.ContainerLibraryDir {
				args = append(args, "--ro-bind", libReal, libReal)
			}
		}
		// A configured standalone executable may live outside the system mounts.
		if rel, err := filepath.Rel(real, exe); err == nil && !filepath.IsLocal(rel) {
			args = append(args, "--ro-bind", exe, exe)
		}
		args = append(args, "--bind", real, real, "--chdir", dir, "--")
	default:
		return errors.New("local commands require a supported OS sandbox or Docker")
	}
	cmd.Path = args[0]
	cmd.Args = append(append(args, exe), cmd.Args[1:]...)
	return nil
}

var runningInContainer = defaultRunningInContainer

func defaultRunningInContainer() bool {
	for _, marker := range []string{"/.dockerenv", "/run/.containerenv"} {
		if _, err := os.Stat(marker); err == nil {
			return true
		}
	}
	return false
}

func missingBubblewrapError() error {
	if runningInContainer() {
		return errors.New("local commands require bubblewrap or the Docker sandbox (inside Docker, set AEGISS_SANDBOX_MODE=docker with docker-proxy and an absolute AEGISS_HOST_DATA_DIR)")
	}
	return errors.New("local commands require bubblewrap or the Docker sandbox")
}
