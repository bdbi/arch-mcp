package aurbuild

import (
	"errors"
	"os"
)

type Artifact struct {
	Package   *os.File
	Signature *os.File
	directory string
}

func (artifact *Artifact) Close() error {
	var signatureErr error
	if artifact.Signature != nil {
		signatureErr = artifact.Signature.Close()
	}
	return errors.Join(artifact.Package.Close(), signatureErr, os.RemoveAll(artifact.directory))
}
