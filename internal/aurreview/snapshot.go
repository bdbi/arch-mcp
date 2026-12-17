package aurreview

import (
	"encoding/hex"
	"strings"
)

type Snapshot struct {
	Source          string
	Revision        string
	Files           []File
	CoverageReasons []string
}

type File struct {
	Path string
	Text string
}

type Recipe struct {
	Name     string
	Base     string
	Source   string
	Revision string
}

func ValidRevision(id string) bool { return objectID(id) }

func objectID(id string) bool {
	if len(id) != 40 && len(id) != 64 {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil && id == strings.ToLower(id)
}
