package aurreview

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"strings"
	"time"
)

func Materialize(ctx context.Context, base, revision, directory string) error {
	if !ValidRevision(revision) {
		return errors.New("invalid AUR revision")
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	repo, _, cleanup, err := cloneRepository(ctx, base)
	if err != nil {
		return err
	}
	defer cleanup()
	return materializeTree(ctx, repo, revision, directory)
}

func materializeTree(ctx context.Context, repo, expected, directory string) error {
	revision, err := repositoryRevision(ctx, repo)
	if err != nil {
		return err
	}
	if revision != expected {
		return errors.New("AUR revision changed; request a new build")
	}
	listing, err := runGit(ctx, repo, 256<<10, "ls-tree", "-r", "-z", "--full-tree", revision)
	if err != nil {
		return err
	}
	var blobs []gitBlob
	var hasRecipe bool
	for len(listing) > 0 {
		entry, rest, complete := bytes.Cut(listing, []byte{0})
		if !complete || len(blobs) == maxFiles {
			return errors.New("AUR recipe tree exceeds its limits")
		}
		listing = rest
		blob, reason := parseBlob(string(entry))
		if reason != "" {
			return errors.New(reason)
		}
		for component := range strings.SplitSeq(blob.name, "/") {
			if strings.EqualFold(component, ".git") {
				return errors.New("invalid AUR recipe path")
			}
		}
		hasRecipe = hasRecipe || blob.name == "PKGBUILD"
		blobs = append(blobs, blob)
	}
	if !hasRecipe {
		return errors.New("AUR recipe has no PKGBUILD")
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		return err
	}
	defer root.Close()
	remaining := 8 << 20
	for _, blob := range blobs {
		content, reason := readBlob(ctx, repo, blob, 2<<20, &remaining)
		if reason != "" {
			return errors.New(reason)
		}
		if err := writeRecipeFile(root, blob, content); err != nil {
			return fmt.Errorf("could not materialize %q: %w", blob.name, err)
		}
	}
	return ctx.Err()
}

func writeRecipeFile(root *os.Root, blob gitBlob, content []byte) error {
	if err := root.MkdirAll(path.Dir(blob.name), 0o700); err != nil {
		return err
	}
	file, err := root.OpenFile(blob.name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, blob.mode)
	if err != nil {
		return err
	}
	_, writeErr := file.Write(content)
	return errors.Join(writeErr, file.Close())
}
