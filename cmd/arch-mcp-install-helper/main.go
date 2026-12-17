//go:build linux && libalpm

package main

import (
	"fmt"
	"os"

	"arch-mcp/internal/install"
	"arch-mcp/internal/install/alpm"

	"github.com/godbus/dbus/v5"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	if os.Geteuid() != 0 {
		return fmt.Errorf("arch-mcp-install-helper requires root")
	}
	conn, err := dbus.ConnectSystemBus()
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := install.Export(conn, install.NewService(alpm.NewManager(), install.NewPolkit(conn))); err != nil {
		return err
	}
	<-conn.Context().Done()
	return conn.Context().Err()
}
