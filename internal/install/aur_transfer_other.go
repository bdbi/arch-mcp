//go:build !linux

package install

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
)

var errTransferUnsupported = errors.New("AUR artifact transfers require Linux")

func previewAUR(context.Context, string, *os.File, *os.File) (Plan, error) {
	return Plan{}, errTransferUnsupported
}

func sealAURFile(context.Context, *os.File, int64, io.Writer) (*os.File, error) {
	return nil, errTransferUnsupported
}

func openTransferSocket(string) (*net.UnixListener, error) {
	return nil, errTransferUnsupported
}

func sendAURFiles(context.Context, transferOffer, uint32, *os.File, *os.File) error {
	return errTransferUnsupported
}

func receiveAURFiles(context.Context, *net.UnixListener, uint32, string) (*os.File, *os.File, error) {
	return nil, nil, errTransferUnsupported
}
