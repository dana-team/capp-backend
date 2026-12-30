package main

import (
	"os"

	"github.com/dana-team/capp-backend/internal/cli/auth"
	"github.com/dana-team/capp-backend/internal/cli/capprevisions"
	"github.com/dana-team/capp-backend/internal/cli/capps"
	"github.com/dana-team/capp-backend/internal/cli/cfunc"
	"github.com/dana-team/capp-backend/internal/cli/completion"
	"github.com/dana-team/capp-backend/internal/cli/imagebuilds"
	"github.com/dana-team/capp-backend/internal/cli/resource"
	"github.com/dana-team/capp-backend/internal/cli/robots"
	"github.com/dana-team/capp-backend/internal/cli/root"
)

// version is set at build time via -ldflags "-X main.version=vX.Y.Z".
var version = "dev"

func main() {
	state := &root.State{Version: version}

	registry := resource.NewRegistry()
	registry.Register(capps.New(state))
	registry.Register(capprevisions.New(state))
	registry.Register(robots.New(state))
	registry.Register(imagebuilds.New(state))
	registry.Register(cfunc.NewPools(state))
	registry.Register(cfunc.NewFunctions(state))
	registry.Register(cfunc.NewFlavors(state))
	registry.Register(cfunc.NewPoolSizes(state))

	rootCmd := root.New(state, registry)
	rootCmd.Version = version
	rootCmd.AddCommand(
		auth.NewLoginCommand(state),
		auth.NewLogoutCommand(state),
		auth.NewContextCommand(state),
		auth.NewMCPHeadersCommand(state),
		completion.NewCompletionCommand(),
	)

	if err := rootCmd.Execute(); err != nil {
		os.Exit(1)
	}
}
