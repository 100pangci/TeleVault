package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"televault/internal/vault"
)

var version = "dev"
var revision string

func main() {
	vault.BuildVersion, vault.BuildRevision = version, revision
	vault.Private()
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, nil)))
	path := flag.String("config", "/etc/televault/config.toml", "application config")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "televault [-config PATH] serve|check|health|version|login code|login qr|nodes|switch ID|subscribe FILE")
		flag.PrintDefaults()
	}
	flag.Parse()
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if flag.Arg(0) == "version" {
		fmt.Println("TeleVault", version)
	}
	var e error
	if flag.Arg(0) == "ui-forward" {
		e = forwardUI(ctx)
	} else if flag.Arg(0) == "serve" || flag.NArg() == 0 {
		e = vault.Serve(ctx, *path)
	} else {
		var c vault.Config
		c, e = vault.Load(*path)
		if e == nil {
			e = c.Run(ctx, flag.Args())
		}
	}
	if e != nil {
		slog.Error("command failed", "error", e.Error())
		os.Exit(1)
	}
}
