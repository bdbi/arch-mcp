//go:build !linux

package install

import (
	"context"
	"errors"
	"net"
	"os"
)

var errTransferUnsupported = errors.New("AUR artifact transfers require Linux")

func openTransferSocket(string) (*net.UnixListener, error) {
	return nil, errTransferUnsupported
}

func sendAURFiles(context.Context, string, uint32, *os.File, *os.File) error {
	return errTransferUnsupported
}

func receiveAURFiles(context.Context, *net.UnixListener, uint32) (*os.File, *os.File, error) {
	return nil, nil, errTransferUnsupported
}
