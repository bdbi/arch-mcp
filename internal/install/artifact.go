package install

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"sync"
)

const (
	maxArtifactBytes  = 1 << 30
	maxSignatureBytes = 1 << 20
)

type stagedArtifact struct {
	path, digest string
	planDigest   string
	release      func()
	once         sync.Once
}

func (artifact *stagedArtifact) Close() {
	if artifact == nil {
		return
	}
	artifact.once.Do(func() {
		_ = os.RemoveAll(filepath.Dir(artifact.path))
		if artifact.release != nil {
			artifact.release()
		}
	})
}

func (artifact *stagedArtifact) matchesDigest() bool {
	file, err := os.Open(artifact.path)
	if err != nil {
		return false
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return false
	}
	return hex.EncodeToString(hash.Sum(nil)) == artifact.digest
}
