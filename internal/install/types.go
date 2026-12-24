package install

import (
	"context"
	"os"
	"time"

	"arch-mcp/internal/aurreview"
)

type Package struct {
	Name         string `json:"name"`
	Version      string `json:"version"`
	Repository   string `json:"repository"`
	Architecture string `json:"architecture"`
}

type Plan struct {
	Token            string
	Target           Package
	Additions        []Package
	AlreadyInstalled bool
	ExpiresAt        time.Time
	Revision         string
	ArtifactSHA256   string
	staged           *stagedArtifact
	timer            *time.Timer
}

type Result struct {
	Status  string  `json:"status"`
	Package Package `json:"package"`
}

type Backend interface {
	Prepare(context.Context, string) (Plan, error)
	Apply(context.Context, string) (Result, error)
	Close() error
}

type AURBackend interface {
	Backend
	CheckAUR(context.Context, string) (Plan, error)
	PreviewAUR(context.Context, aurreview.Recipe, *os.File, *os.File) (Plan, error)
	StageAUR(context.Context, Plan) (string, error)
}
