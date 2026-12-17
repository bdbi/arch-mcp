//go:build linux && libalpm

package alpm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"arch-mcp/internal/install"
	"arch-mcp/internal/pkgname"
)

const (
	previewTimeout = 15 * time.Second
	previewLimit   = 1 << 20 // Configuration and reply are each limited to 1 MiB.
)

type previewReply struct {
	Plan  install.Plan
	Error string
}

func (manager *Manager) PreviewLocal(ctx context.Context, name, path string) (install.Plan, error) {
	ctx, cancel := context.WithTimeout(ctx, previewTimeout)
	defer cancel()
	config, err := manager.readConfig()
	if err != nil {
		return install.Plan{}, errors.New("could not read the pacman configuration")
	}
	if len(config) > previewLimit {
		return install.Plan{}, errors.New("pacman configuration exceeds the AUR preview limit")
	}
	executable, err := os.Executable()
	if err != nil {
		return install.Plan{}, errors.New("could not locate the installation helper")
	}
	return runPreviewProcess(ctx, executable, []string{"--preview-aur", name, path}, bytes.NewReader(config))
}

func runPreviewProcess(ctx context.Context, executable string, args []string, config io.Reader) (install.Plan, error) {
	options := append([]string{"--as=2147483648", "--cpu=10", "--", executable}, args...)
	cmd := exec.CommandContext(ctx, "/usr/bin/prlimit", options...)
	cmd.Env = []string{"PATH=/usr/bin", "LC_ALL=C"}
	cmd.Stdin = config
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
			return install.Plan{}, ctx.Err()
		}
		return install.Plan{}, errors.New("AUR package preview failed or exceeded its limits")
	}
	var reply previewReply
	if err := json.Unmarshal(output.buffer.Bytes(), &reply); err != nil {
		return install.Plan{}, errors.New("invalid response from AUR package preview")
	}
	if reply.Error != "" {
		return install.Plan{}, errors.New(reply.Error)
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

// RunLocalPreview is the helper's subprocess entry point; it never commits a transaction.
func RunLocalPreview(input io.Reader, output io.Writer, name, path string) error {
	if !pkgname.Valid(name) || !filepath.IsAbs(path) {
		return errors.New("invalid AUR preview arguments")
	}
	config, err := io.ReadAll(io.LimitReader(input, previewLimit+1))
	if err != nil || len(config) > previewLimit {
		return errors.New("invalid AUR preview configuration")
	}
	manager := newManager(func() ([]byte, error) { return config, nil })
	plan, err := manager.previewLocal(name, path)
	reply := previewReply{Plan: plan}
	if err != nil {
		reply.Error = err.Error()
	}
	return json.NewEncoder(output).Encode(reply)
}
