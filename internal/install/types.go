package install

import (
	"context"
	"time"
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
