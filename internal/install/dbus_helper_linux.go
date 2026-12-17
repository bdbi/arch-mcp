package install

import (
	"context"
	"errors"
	"net"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"
)

// ConnectHelperBus uses a stream without D-Bus Unix descriptor negotiation.
func ConnectHelperBus(ctx context.Context) (*dbus.Conn, error) {
	address := os.Getenv("DBUS_SYSTEM_BUS_ADDRESS")
	if address == "" {
		address = "unix:path=/run/dbus/system_bus_socket"
	}
	var lastErr error
	for entry := range strings.SplitSeq(address, ";") {
		options, ok := strings.CutPrefix(entry, "unix:")
		if !ok {
			continue
		}
		for option := range strings.SplitSeq(options, ",") {
			key, value, ok := strings.Cut(option, "=")
			if !ok || (key != "path" && key != "abstract") {
				continue
			}
			path, err := url.PathUnescape(value)
			if err != nil || path == "" {
				continue
			}
			if key == "abstract" {
				path = "@" + path
			}
			conn, err := connectHelperSocket(ctx, path)
			if err == nil {
				return conn, nil
			}
			lastErr = err
		}
	}
	return nil, errors.Join(errors.New("could not connect to the Unix system bus"), lastErr)
}

func connectHelperSocket(ctx context.Context, path string) (*dbus.Conn, error) {
	dialer := net.Dialer{Timeout: 3 * time.Second}
	socket, err := dialer.DialContext(ctx, "unix", path)
	if err != nil {
		return nil, err
	}
	_ = socket.SetDeadline(time.Now().Add(3 * time.Second))
	conn, err := dbus.NewConn(socket, dbus.WithContext(ctx))
	if err != nil {
		_ = socket.Close()
		return nil, err
	}
	if err = conn.Auth(nil); err == nil {
		err = conn.Hello()
	}
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	_ = socket.SetDeadline(time.Time{})
	return conn, nil
}
