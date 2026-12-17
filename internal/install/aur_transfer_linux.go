package install

import (
	"context"
	"errors"
	"net"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

func openTransferSocket(address string) (*net.UnixListener, error) {
	return net.ListenUnix("unixpacket", &net.UnixAddr{Name: address, Net: "unixpacket"})
}

func sendAURFiles(ctx context.Context, address string, uid uint32, pkg, signature *os.File) error {
	if !strings.HasPrefix(address, transferPrefix) {
		return errors.New("invalid AUR artifact transfer address")
	}
	dialer := net.Dialer{}
	socket, err := dialer.DialContext(ctx, "unixpacket", address)
	if err != nil {
		return err
	}
	conn := socket.(*net.UnixConn)
	defer conn.Close()
	if err := checkTransferPeer(conn, uid); err != nil {
		return err
	}
	fds := []int{int(pkg.Fd())}
	if signature != nil {
		fds = append(fds, int(signature.Fd()))
	}
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetWriteDeadline(deadline)
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	_, _, err = conn.WriteMsgUnix([]byte{1}, unix.UnixRights(fds...), nil)
	return err
}

func receiveAURFiles(ctx context.Context, listener *net.UnixListener, uid uint32) (*os.File, *os.File, error) {
	defer listener.Close()
	stop := context.AfterFunc(ctx, func() { _ = listener.Close() })
	defer stop()
	conn, err := listener.AcceptUnix()
	if err != nil {
		return nil, nil, err
	}
	_ = listener.Close()
	defer conn.Close()
	if err := checkTransferPeer(conn, uid); err != nil {
		return nil, nil, err
	}
	stopRead := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stopRead()
	raw, err := conn.SyscallConn()
	if err != nil {
		return nil, nil, err
	}
	var data [1]byte
	// Linux caps SCM_RIGHTS at 253 descriptors per message.
	oob := make([]byte, unix.CmsgSpace(253*4))
	var size, oobSize, flags int
	var readErr error
	if err := raw.Read(func(fd uintptr) bool {
		size, oobSize, flags, _, readErr = unix.Recvmsg(int(fd), data[:], oob, unix.MSG_CMSG_CLOEXEC)
		return readErr != unix.EAGAIN && readErr != unix.EINTR
	}); err != nil {
		return nil, nil, err
	}
	if readErr != nil {
		return nil, nil, readErr
	}
	messages, err := unix.ParseSocketControlMessage(oob[:oobSize])
	var fds []int
	for _, message := range messages {
		rights, rightsErr := unix.ParseUnixRights(&message)
		err = errors.Join(err, rightsErr)
		fds = append(fds, rights...)
	}
	if err != nil || size != 1 || data[0] != 1 || flags&(unix.MSG_TRUNC|unix.MSG_CTRUNC) != 0 ||
		len(fds) < 1 || len(fds) > 2 {
		for _, fd := range fds {
			_ = unix.Close(fd)
		}
		return nil, nil, errors.New("invalid AUR artifact transfer")
	}
	var signature *os.File
	if len(fds) == 2 {
		signature = os.NewFile(uintptr(fds[1]), "AUR signature")
	}
	return os.NewFile(uintptr(fds[0]), "AUR package"), signature, nil
}

func checkTransferPeer(conn *net.UnixConn, uid uint32) error {
	raw, err := conn.SyscallConn()
	if err != nil {
		return err
	}
	var credentials *unix.Ucred
	var peerErr error
	err = raw.Control(func(fd uintptr) {
		credentials, peerErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	})
	if err != nil || peerErr != nil || credentials.Uid != uid {
		return errors.New("unexpected AUR artifact transfer peer")
	}
	return nil
}
