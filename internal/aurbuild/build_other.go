//go:build !linux

package aurbuild

import (
	"context"
	"errors"

	"arch-mcp/internal/aurreview"
)

func Build(context.Context, aurreview.Recipe) (*Artifact, error) {
	return nil, errors.New("AUR builds require Linux and makepkg")
}
