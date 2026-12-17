package main

import (
	"context"
	"flag"
	"fmt"
	"os"

	"arch-mcp/internal/arch"
	"arch-mcp/internal/install"
	"arch-mcp/internal/local"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func main() {
	enableInstall := flag.Bool("enable-install", false, "Enable the optional official package installation tool.")
	flag.Parse()
	if err := newServer(*enableInstall).Run(context.Background(), &mcp.StdioTransport{}); err != nil {
		fmt.Fprintln(os.Stderr, "arch-mcp: STDIO server failed")
		os.Exit(1)
	}
}

func newServer(enableInstall bool) *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{Name: "arch-mcp", Version: "0.1.0"}, &mcp.ServerOptions{
		Capabilities: &mcp.ServerCapabilities{Tools: &mcp.ToolCapabilities{}},
	})
	client := arch.NewClient()
	arch.RegisterWiki(server, client)
	arch.RegisterOfficialPackages(server, client)
	arch.RegisterAUR(server, client)
	local.Register(server)
	if enableInstall {
		install.Register(server, install.OpenSystemBus)
	}
	return server
}
