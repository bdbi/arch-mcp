package aurreview

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"arch-mcp/internal/pkgname"
)

const (
	maxFiles         = 128
	maxFileBytes     = 128 << 10
	maxSnapshotBytes = 512 << 10
)

var errGitOutputLimit = errors.New("Git output exceeds size limit")

func Fetch(ctx context.Context, base string) (Snapshot, error) {
	source, err := aurSource(base)
	if err != nil {
		return Snapshot{}, err
	}
	dir, err := os.MkdirTemp("", "arch-mcp-aur-")
	if err != nil {
		return Snapshot{}, errors.New("could not create temporary directory for AUR snapshot")
	}
	defer os.RemoveAll(dir)
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if _, err := runGit(ctx, dir, 4096, "clone", "--bare", "--depth=1", "--no-tags", "--quiet", "--", source, "repo.git"); err != nil {
		return Snapshot{}, fmt.Errorf("could not fetch AUR snapshot: %w", err)
	}
	return readSnapshot(ctx, filepath.Join(dir, "repo.git"), source)
}

func aurSource(base string) (string, error) {
	if !pkgname.Valid(base) {
		return "", errors.New("invalid AUR package base")
	}
	return "https://aur.archlinux.org/" + base + ".git", nil
}

func readSnapshot(ctx context.Context, dir, source string) (Snapshot, error) {
	rawRevision, err := runGit(ctx, dir, 128, "rev-parse", "--verify", "HEAD^{commit}")
	revision := strings.TrimSpace(string(rawRevision))
	if err != nil || !objectID(revision) {
		return Snapshot{}, errors.New("could not identify AUR snapshot revision")
	}
	listing, err := runGit(ctx, dir, 256<<10, "ls-tree", "-r", "-z", "--full-tree", revision)
	if err != nil && !errors.Is(err, errGitOutputLimit) {
		return Snapshot{}, fmt.Errorf("could not list AUR snapshot files: %w", err)
	}
	snapshot := Snapshot{Source: source, Revision: revision}
	if errors.Is(err, errGitOutputLimit) {
		snapshot.CoverageReasons = append(snapshot.CoverageReasons, "Git file listing exceeds the analysis limit")
	}
	remaining := maxSnapshotBytes
	for index := 0; len(listing) > 0; index++ {
		entry, rest, complete := bytes.Cut(listing, []byte{0})
		if !complete {
			break
		}
		listing = rest
		if index >= maxFiles {
			snapshot.CoverageReasons = append(snapshot.CoverageReasons, "snapshot contains too many files")
			break
		}
		if ctx.Err() != nil {
			snapshot.CoverageReasons = append(snapshot.CoverageReasons, "snapshot deadline expired")
			break
		}
		file, reason := readTreeEntry(ctx, dir, string(entry), remaining)
		if reason != "" {
			snapshot.CoverageReasons = append(snapshot.CoverageReasons, reason)
			continue
		}
		snapshot.Files = append(snapshot.Files, file)
		remaining -= len(file.Text)
	}
	return snapshot, nil
}

func readTreeEntry(ctx context.Context, dir, entry string, remaining int) (File, string) {
	metadata, name, found := strings.Cut(entry, "\t")
	fields := strings.Fields(metadata)
	if !found || len(fields) != 3 || !objectID(fields[2]) || name == "" ||
		path.IsAbs(name) || path.Clean(name) != name || name == ".." || strings.HasPrefix(name, "../") ||
		!utf8.ValidString(name) || strings.ContainsFunc(name, unicode.IsControl) {
		return File{}, "invalid Git tree entry"
	}
	if fields[1] != "blob" || fields[0] != "100644" && fields[0] != "100755" {
		return File{}, fmt.Sprintf("%q: not a regular Git blob", name)
	}
	id := fields[2]
	rawSize, err := runGit(ctx, dir, 32, "cat-file", "-s", id)
	size, parseErr := strconv.Atoi(strings.TrimSpace(string(rawSize)))
	if err != nil || parseErr != nil || size < 0 {
		return File{}, fmt.Sprintf("%q: could not read file size", name)
	}
	if size > maxFileBytes || size > remaining {
		return File{}, fmt.Sprintf("%q: exceeds the file or snapshot size limit", name)
	}
	content, err := runGit(ctx, dir, size, "cat-file", "blob", id)
	if err != nil || len(content) != size {
		return File{}, fmt.Sprintf("%q: could not read Git blob", name)
	}
	if !utf8.Valid(content) || bytes.ContainsRune(content, 0) {
		return File{}, fmt.Sprintf("%q: not UTF-8 text", name)
	}
	return File{Path: name, Text: string(content)}, ""
}

func objectID(id string) bool {
	if len(id) != 40 && len(id) != 64 {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil && id == strings.ToLower(id)
}

func runGit(ctx context.Context, dir string, limit int, arguments ...string) ([]byte, error) {
	prefix := []string{"--fsize=8388608:8388608", "--", "/usr/bin/git", "-c", "protocol.allow=never", "-c", "protocol.https.allow=always",
		"-c", "http.followRedirects=false", "-c", "fetch.unpackLimit=1", "-c", "fetch.fsckObjects=true", "-c", "core.hooksPath=/dev/null"}
	cmd := exec.CommandContext(ctx, "/usr/bin/prlimit", append(prefix, arguments...)...)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=/usr/bin", "HOME=" + dir, "LC_ALL=C", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0"}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		} else {
			return err
		}
	}
	cmd.WaitDelay = 200 * time.Millisecond
	output := cappedOutput{limit: limit}
	cmd.Stdout = &output
	err := cmd.Run()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if output.exceeded {
		return output.data, errGitOutputLimit
	}
	if err != nil {
		return nil, errors.New("Git command failed; the snapshot may be unavailable, exceed its limits, or require Git and prlimit")
	}
	return output.data, nil
}

type cappedOutput struct {
	limit    int
	data     []byte
	exceeded bool
}

func (output *cappedOutput) Write(data []byte) (int, error) {
	count := min(len(data), output.limit-len(output.data))
	output.data = append(output.data, data[:count]...)
	if count != len(data) {
		output.exceeded = true
		return count, errGitOutputLimit
	}
	return count, nil
}
