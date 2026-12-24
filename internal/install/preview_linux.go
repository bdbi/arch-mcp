package install

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
)

const (
	previewTimeout = 15 * time.Second
	previewLimit   = 1 << 20
	previewHelper  = "/usr/lib/arch-mcp/arch-mcp-install-helper"
)

type PreviewReply struct {
	Plan  Plan
	Error string
}

func previewAUR(ctx context.Context, name string, pkg, signature *os.File) (Plan, error) {
	if os.Geteuid() == 0 {
		return Plan{}, errors.New("AUR preview must run as an unprivileged user")
	}
	ctx, cancel := context.WithTimeout(ctx, previewTimeout)
	defer cancel()
	dir, err := os.MkdirTemp("", "arch-mcp-preview-")
	if err != nil {
		return Plan{}, err
	}
	defer os.RemoveAll(dir)
	// libalpm looks for a detached signature next to the package.
	path := filepath.Join(dir, "package.pkg.tar")
	if err := os.Symlink("/proc/self/fd/3", path); err != nil {
		return Plan{}, err
	}
	cmd := exec.CommandContext(ctx, "/usr/bin/prlimit", "--as=2147483648", "--cpu=10", "--",
		previewHelper, "--preview-aur", name, path)
	cmd.ExtraFiles = []*os.File{pkg}
	if signature != nil {
		if err := os.Symlink("/proc/self/fd/4", path+".sig"); err != nil {
			return Plan{}, err
		}
		cmd.ExtraFiles = append(cmd.ExtraFiles, signature)
	}
	cmd.Env = []string{"PATH=/usr/bin", "LC_ALL=C"}
	var output previewOutput
	cmd.Stdout = &output
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	cmd.WaitDelay = time.Second
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return Plan{}, ctx.Err()
		}
		return Plan{}, errors.New("AUR package preview failed or exceeded its limits")
	}
	var reply PreviewReply
	if err := json.Unmarshal(output.buffer.Bytes(), &reply); err != nil {
		return Plan{}, errors.New("invalid response from AUR package preview")
	}
	if reply.Error != "" {
		return Plan{}, errors.New(reply.Error)
	}
	if reply.Plan.Target.Name != name || !reply.Plan.AlreadyInstalled && reply.Plan.Target.Repository != "aur" {
		return Plan{}, ErrPlanInvalidated
	}
	return reply.Plan, nil
}

type previewOutput struct{ buffer bytes.Buffer }

func (output *previewOutput) Write(data []byte) (int, error) {
	if output.buffer.Len()+len(data) > previewLimit {
		return 0, errors.New("AUR preview response exceeds size limit")
	}
	return output.buffer.Write(data)
}
