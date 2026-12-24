package install

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const artifactSeals = unix.F_SEAL_WRITE | unix.F_SEAL_SHRINK | unix.F_SEAL_GROW | unix.F_SEAL_SEAL

func sealAURFile(ctx context.Context, source *os.File, limit int64, extra io.Writer) (*os.File, error) {
	info, err := source.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > limit {
		return nil, errors.New("AUR artifact must be a regular file within the size limit")
	}
	fd, err := unix.MemfdCreate("arch-mcp-artifact", unix.MFD_CLOEXEC|unix.MFD_ALLOW_SEALING)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), "AUR artifact snapshot")
	defer file.Close()
	reader := io.NewSectionReader(source, 0, info.Size())
	if err := copyArtifactBytes(ctx, reader, io.MultiWriter(file, extra)); err != nil {
		return nil, err
	}
	if _, err := unix.FcntlInt(file.Fd(), unix.F_ADD_SEALS, artifactSeals); err != nil {
		return nil, err
	}
	return os.Open(fmt.Sprintf("/proc/self/fd/%d", fd))
}

func isSealedArtifact(fd int) bool {
	seals, err := unix.FcntlInt(uintptr(fd), unix.F_GET_SEALS, 0)
	return err == nil && seals&artifactSeals == artifactSeals
}

func openTransferSocket(address string) (*net.UnixListener, error) {
	return net.ListenUnix("unixpacket", &net.UnixAddr{Name: address, Net: "unixpacket"})
}

func sendAURFiles(ctx context.Context, offer transferOffer, uid uint32, pkg, signature *os.File) error {
	if !strings.HasPrefix(offer.Address, transferPrefix) || offer.Key == "" {
		return errors.New("invalid AUR artifact transfer address")
	}
	dialer := net.Dialer{}
	socket, err := dialer.DialContext(ctx, "unixpacket", offer.Address)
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
	_, _, err = conn.WriteMsgUnix([]byte(offer.Key), unix.UnixRights(fds...), nil)
	return err
}

func receiveAURFiles(ctx context.Context, listener *net.UnixListener, uid uint32, key string) (*os.File, *os.File, error) {
	defer listener.Close()
	stop := context.AfterFunc(ctx, func() { _ = listener.Close() })
	defer stop()
	for {
		conn, err := listener.AcceptUnix()
		if err != nil {
			return nil, nil, err
		}
		pkg, signature, err := readTransfer(ctx, conn, uid, key)
		if err == nil {
			return pkg, signature, nil
		}
	}
}

func readTransfer(ctx context.Context, conn *net.UnixConn, uid uint32, key string) (*os.File, *os.File, error) {
	defer conn.Close()
	if err := checkTransferPeer(conn, uid); err != nil {
		return nil, nil, err
	}
	stopRead := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stopRead()
	_ = conn.SetReadDeadline(time.Now().Add(time.Second))
	raw, err := conn.SyscallConn()
	if err != nil {
		return nil, nil, err
	}
	data := make([]byte, len(key))
	// Linux caps SCM_RIGHTS at 253 descriptors per message.
	oob := make([]byte, unix.CmsgSpace(253*4))
	var size, oobSize, flags int
	var readErr error
	if err := raw.Read(func(fd uintptr) bool {
		size, oobSize, flags, _, readErr = unix.Recvmsg(int(fd), data, oob, unix.MSG_CMSG_CLOEXEC)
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
	for _, fd := range fds {
		if !isSealedArtifact(fd) {
			err = errors.New("AUR transfer requires sealed in-memory files")
		}
	}
	if err != nil || size != len(key) || subtle.ConstantTimeCompare(data, []byte(key)) != 1 ||
		flags&(unix.MSG_TRUNC|unix.MSG_CTRUNC) != 0 ||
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
