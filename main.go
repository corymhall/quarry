// Package main starts the Quarry CLI.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/corymhall/quarry/cmd"
	"github.com/corymhall/quarry/pkg/session"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	catalog := session.NewCatalog()
	root := cmd.NewRootCmd(cmd.Dependencies{
		ListSessions:  cmd.NewSessionListRunner(catalog),
		ShowSession:   cmd.NewSessionShowRunner(catalog),
		SearchSession: cmd.NewSessionSearchRunner(catalog),
		ReadSession:   cmd.NewSessionReadRunner(catalog),
		ListItems:     cmd.NewSessionItemsRunner(catalog),
	})
	if err := root.ExecuteContext(ctx); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
