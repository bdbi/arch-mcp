//go:build !linux

package aurreview

import (
	"context"
	"errors"
)

func Fetch(context.Context, string) (Snapshot, error) {
	return Snapshot{}, errors.New("AUR snapshot assessment currently requires Linux with Git and prlimit")
}
