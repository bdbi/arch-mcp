//go:build linux && libalpm

package alpm

/*
#include <alpm.h>
#include <stdint.h>

extern int fetchPackage(uintptr_t, char *, char *, int);

static int fetch(void *ctx, const char *url, const char *dir, int force) {
	return fetchPackage((uintptr_t)ctx, (char *)url, (char *)dir, force);
}

static int set_fetch(alpm_handle_t *handle, uintptr_t ctx) {
	return alpm_option_set_fetchcb(handle, fetch, (void *)ctx);
}
*/
import "C"

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/cgo"
	"slices"
	"strings"
	"syscall"
)

// Match pacman's wordsplit: only quotes can be escaped, with no shell expansion.
func splitXferCommand(line string) ([]string, error) {
	var args []string
	const space = " \t\r\n\v\f"
	for len(line) > 0 {
		line = strings.TrimLeft(line, space)
		if line == "" {
			break
		}
		var word strings.Builder
		var quote byte
		for len(line) > 0 {
			c := line[0]
			line = line[1:]
			if quote == 0 && strings.IndexByte(space, c) >= 0 {
				break
			}
			if c == '\\' && len(line) > 0 && (line[0] == '"' || line[0] == '\'') && (quote == 0 || quote == line[0]) {
				word.WriteByte(line[0])
				line = line[1:]
			} else if quote == 0 && (c == '"' || c == '\'') {
				quote = c
			} else if c == quote {
				quote = 0
			} else {
				word.WriteByte(c)
			}
		}
		if quote != 0 {
			return nil, errors.New("unbalanced quotes in pacman XferCommand")
		}
		args = append(args, word.String())
	}
	if len(args) == 0 || args[0] == "" || args[0] == "%u" || args[0] == "%o" {
		return nil, errors.New("missing executable in pacman XferCommand")
	}
	return args, nil
}

func (tx *transaction) enableXfer() error {
	tx.fetchHandle = cgo.NewHandle(tx.xfer)
	if C.set_fetch(tx.handle, C.uintptr_t(tx.fetchHandle)) != 0 {
		return tx.error("configure XferCommand")
	}
	return nil
}

//export fetchPackage
func fetchPackage(id C.uintptr_t, url, dir *C.char, force C.int) C.int {
	args := cgo.Handle(id).Value().([]string)
	if err := download(args, C.GoString(url), C.GoString(dir), force != 0); err != nil {
		return -1
	}
	return 0
}

func download(command []string, url, dir string, force bool) error {
	slash := strings.LastIndexByte(url, '/')
	name := url[slash+1:]
	if slash < 0 || name == "" || name == "." || name == ".." || !filepath.IsAbs(dir) {
		return errors.New("invalid download path")
	}
	dest := filepath.Join(dir, name)
	part := dest + ".part"
	if force {
		for _, path := range []string{part, dest} {
			if err := syscall.Unlink(path); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
	}
	args := slices.Clone(command[1:])
	usePart := false
	for i, arg := range args {
		switch arg {
		case "%u":
			args[i] = url
		case "%o":
			args[i] = part
			usePart = true
		}
	}
	cmd := exec.Command(command[0], args...)
	cmd.Dir = dir
	if err := cmd.Run(); err != nil {
		return err
	}
	if usePart {
		return os.Rename(part, dest)
	}
	return nil
}
