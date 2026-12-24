package aurbuild

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"arch-mcp/internal/aurreview"
	"arch-mcp/internal/local"

	"golang.org/x/sys/unix"
)

func Build(ctx context.Context, recipe aurreview.Recipe) (*Artifact, error) {
	if os.Geteuid() == 0 {
		return nil, errors.New("makepkg must run as an unprivileged user")
	}
	installed, err := local.IsInstalled(ctx, "base-devel")
	if err != nil {
		return nil, fmt.Errorf("could not check base-devel: %w", err)
	}
	if !installed {
		return nil, errors.New("AUR builds require base-devel. Install it with: sudo pacman -S --needed base-devel")
	}
	return build(ctx, recipe, aurreview.Materialize, (*exec.Cmd).Run)
}

func build(ctx context.Context, recipe aurreview.Recipe, materialize func(context.Context, string, string, string) error, run func(*exec.Cmd) error) (_ *Artifact, err error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	job, err := os.MkdirTemp("", "arch-mcp-build-")
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(job)
		}
	}()
	dirs := map[string]string{
		"PKGDEST": "packages", "SRCDEST": "sources", "BUILDDIR": "build", "SRCPKGDEST": "source-packages", "LOGDEST": "logs",
	}
	work := filepath.Join(job, "recipe")
	if err := os.Mkdir(work, 0o700); err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, "/usr/bin/makepkg")
	cmd.Dir = work
	for _, key := range []string{"HOME", "USER", "LOGNAME", "PATH", "LANG", "LC_ALL", "GNUPGHOME", "XDG_CONFIG_HOME"} {
		if value, ok := os.LookupEnv(key); ok {
			cmd.Env = append(cmd.Env, key+"="+value)
		}
	}
	for variable, name := range dirs {
		dir := filepath.Join(job, name)
		if err := os.Mkdir(dir, 0o700); err != nil {
			return nil, err
		}
		cmd.Env = append(cmd.Env, variable+"="+dir)
	}
	if err := materialize(ctx, recipe.Base, recipe.Revision, work); err != nil {
		return nil, err
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	cmd.WaitDelay = time.Second
	if err := run(cmd); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("makepkg failed: %w; check local dependencies, source integrity, and build tools", err)
	}
	pkg, signature, err := selectPackage(ctx, filepath.Join(job, dirs["PKGDEST"]), recipe.Name)
	if err != nil {
		return nil, err
	}
	return &Artifact{Package: pkg, Signature: signature, directory: job}, nil
}

func selectPackage(ctx context.Context, directory, target string) (_ *os.File, _ *os.File, err error) {
	fd, err := unix.Open(directory, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, nil, errors.New("could not open build output directory")
	}
	dir := os.NewFile(uintptr(fd), "packages")
	defer dir.Close()
	entries, err := dir.ReadDir(129)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, nil, err
	}
	if len(entries) > 128 {
		return nil, nil, errors.New("too many build outputs")
	}
	var selected *os.File
	defer func() {
		if err != nil && selected != nil {
			_ = selected.Close()
		}
	}()
	for _, entry := range entries {
		if !strings.Contains(entry.Name(), ".pkg.tar") || strings.HasSuffix(entry.Name(), ".sig") {
			continue
		}
		pkg, err := openOutput(fd, entry.Name())
		if err != nil {
			return nil, nil, err
		}
		name, err := packageName(ctx, pkg)
		if err != nil || name != target {
			_ = pkg.Close()
			if err != nil {
				return nil, nil, err
			}
			continue
		}
		if selected != nil {
			_ = pkg.Close()
			return nil, nil, errors.New("build produced multiple artifacts for the requested package")
		}
		selected = pkg
	}
	if selected == nil {
		return nil, nil, errors.New("build did not produce the requested package")
	}
	signature, err := openOutput(fd, selected.Name()+".sig")
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, nil, err
	}
	return selected, signature, nil
}

func openOutput(dir int, name string) (*os.File, error) {
	fd, err := unix.Openat(dir, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), name)
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		_ = file.Close()
		return nil, errors.New("build output is not a regular file")
	}
	return file, nil
}

func packageName(ctx context.Context, file *os.File) (string, error) {
	cmd := exec.CommandContext(ctx, "/usr/bin/bsdtar", "-xOf", "/proc/self/fd/3", ".PKGINFO")
	cmd.ExtraFiles = []*os.File{file}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	if err := cmd.Start(); err != nil {
		return "", err
	}
	const limit = 32 << 10
	data, readErr := io.ReadAll(io.LimitReader(stdout, limit+1))
	_ = stdout.Close()
	if err := cmd.Wait(); err != nil || readErr != nil || len(data) > limit {
		return "", errors.New("could not read build package metadata")
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		if name, ok := strings.CutPrefix(line, "pkgname = "); ok {
			return name, nil
		}
	}
	return "", errors.New("build package metadata has no package name")
}
