package install

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

func stageArtifact(ctx context.Context, file, signature *os.File) (_ *stagedArtifact, err error) {
	dir, err := os.MkdirTemp("", "arch-mcp-stage-")
	if err != nil {
		return nil, errors.New("could not create private AUR staging directory")
	}
	artifact := &stagedArtifact{path: filepath.Join(dir, "package.pkg.tar")}
	defer func() {
		if err != nil {
			artifact.Close()
		}
	}()
	hash := sha256.New()
	if err := copyArtifact(ctx, file, artifact.path, maxArtifactBytes, hash); err != nil {
		return nil, err
	}
	if signature != nil {
		if err := copyArtifact(ctx, signature, artifact.path+".sig", maxSignatureBytes, io.Discard); err != nil {
			return nil, err
		}
	}
	artifact.digest = hex.EncodeToString(hash.Sum(nil))
	return artifact, nil
}

func copyArtifact(ctx context.Context, source *os.File, path string, limit int64, extra io.Writer) error {
	flags, err := unix.FcntlInt(source.Fd(), unix.F_GETFL, 0)
	if err != nil || flags&unix.O_ACCMODE != unix.O_RDONLY || flags&unix.O_PATH != 0 {
		return errors.New("AUR artifact descriptor must be read-only")
	}
	info, err := source.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > limit {
		return errors.New("AUR artifact must be a regular file within the size limit")
	}
	destination, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o400)
	if err != nil {
		return errors.New("could not stage AUR artifact")
	}
	reader := io.NewSectionReader(source, 0, info.Size())
	writer := io.MultiWriter(destination, extra)
	return errors.Join(copyArtifactBytes(ctx, reader, writer), destination.Close())
}

func copyArtifactBytes(ctx context.Context, reader *io.SectionReader, writer io.Writer) error {
	var buffer [64 << 10]byte
	var written int64
	for written < reader.Size() && ctx.Err() == nil {
		n, readErr := reader.Read(buffer[:])
		if n > 0 {
			count, writeErr := writer.Write(buffer[:n])
			if writeErr != nil {
				return errors.New("could not copy AUR artifact")
			}
			written += int64(count)
		}
		if readErr != nil {
			break
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if written != reader.Size() {
		return errors.New("could not copy the full AUR artifact")
	}
	return nil
}
