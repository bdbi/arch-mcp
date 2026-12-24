//go:build linux && libalpm

package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"arch-mcp/internal/install"
	"arch-mcp/internal/install/alpm"
)

func main() {
	if len(os.Args) == 4 && os.Args[1] == "--preview-aur" {
		if os.Geteuid() == 0 {
			fmt.Fprintln(os.Stderr, "AUR preview must run as an unprivileged user")
			os.Exit(1)
		}
		plan, err := alpm.NewManager().PreviewLocal(os.Args[2], os.Args[3])
		reply := install.PreviewReply{Plan: plan}
		if err != nil {
			reply.Error = err.Error()
		}
		if err := json.NewEncoder(os.Stdout).Encode(reply); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	enableAUR := flag.Bool("enable-aur-install", false, "Allow authorized installation of staged AUR packages.")
	flag.Parse()
	if err := run(*enableAUR); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(enableAUR bool) error {
	if os.Geteuid() != 0 {
		return fmt.Errorf("arch-mcp-install-helper requires root")
	}
	conn, err := install.ConnectHelperBus(context.Background())
	if err != nil {
		return err
	}
	defer conn.Close()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	service := install.NewService(alpm.NewManager(), install.NewPolkit(conn))
	if enableAUR {
		service.EnableAUR()
	}
	if err := install.Export(conn, service); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
	case <-conn.Context().Done():
	}
	service.Shutdown()
	return nil
}
