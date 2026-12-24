package local

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os/exec"
	"strings"
	"time"
	"unicode/utf8"

	"arch-mcp/internal/pkgname"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	pacmanPath        = "/usr/bin/pacman"
	pacmanTimeout     = 3 * time.Second
	pacmanOutputBytes = 64 << 10
)

var (
	errNotInstalled      = errors.New("package not installed")
	errPacmanUnavailable = errors.New("pacman is not available at " + pacmanPath)
	errPacmanOutputLimit = errors.New("pacman output exceeds size limit")
	errPacmanFailed      = errors.New("pacman query failed")
)

type InstalledPackage struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

type installedPackageInput struct {
	Name string `json:"name" jsonschema:"Exact name of an installed package."`
}

func Register(server *mcp.Server) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "local_installed_package",
		Description: "Read a package version from the local pacman database. Requires /usr/bin/pacman.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input installedPackageInput) (*mcp.CallToolResult, InstalledPackage, error) {
		output, err := queryInstalled(ctx, input.Name, runPacman)
		return nil, output, err
	})
}

func IsInstalled(ctx context.Context, name string) (bool, error) {
	_, err := queryInstalled(ctx, name, runPacman)
	if errors.Is(err, errNotInstalled) {
		return false, nil
	}
	return err == nil, err
}

func queryInstalled(ctx context.Context, name string, run func(context.Context, ...string) ([]byte, error)) (InstalledPackage, error) {
	if !pkgname.Valid(name) {
		return InstalledPackage{}, errors.New("invalid package name")
	}
	ctx, cancel := context.WithTimeout(ctx, pacmanTimeout)
	defer cancel()
	stdout, err := run(ctx, "-Q", "--", name)
	if errors.Is(err, context.DeadlineExceeded) {
		return InstalledPackage{}, errors.New("pacman query timed out")
	}
	if err != nil {
		return InstalledPackage{}, err
	}
	fields := strings.Fields(string(stdout))
	if !utf8.Valid(stdout) || len(fields) != 2 || fields[0] != name {
		return InstalledPackage{}, errors.New("unexpected pacman output")
	}
	return InstalledPackage{Name: fields[0], Version: fields[1]}, nil
}

func runPacman(ctx context.Context, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, pacmanPath, args...)
	cmd.Env = append(cmd.Environ(), "LC_ALL=C")
	return pacmanOutput(ctx, cmd, args[len(args)-1])
}

func pacmanOutput(ctx context.Context, cmd *exec.Cmd, name string) ([]byte, error) {
	var stdout, stderr pacmanBuffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	cmd.WaitDelay = 100 * time.Millisecond
	err := cmd.Run()
	switch {
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case stdout.exceeded || stderr.exceeded:
		return nil, errPacmanOutputLimit
	case err == nil:
		return stdout.buffer.Bytes(), nil
	case errors.Is(err, fs.ErrNotExist):
		return nil, errPacmanUnavailable
	}
	diagnostic := strings.TrimSpace(stderr.buffer.String())
	notFound := "error: package '" + name + "' was not found"
	if diagnostic == notFound || strings.HasSuffix(diagnostic, "\n"+notFound) {
		return nil, errNotInstalled
	}
	return nil, errPacmanFailed
}

type pacmanBuffer struct {
	buffer   bytes.Buffer
	exceeded bool
}

func (output *pacmanBuffer) Write(data []byte) (int, error) {
	if len(data) > pacmanOutputBytes-output.buffer.Len() {
		output.exceeded = true
		return 0, errPacmanOutputLimit
	}
	return output.buffer.Write(data)
}
