//go:build !linux

package install

import (
	"context"
	"errors"
	"os"
)

func stageArtifact(context.Context, *os.File, *os.File) (*stagedArtifact, error) {
	return nil, errors.New("AUR artifact staging requires Linux")
}
