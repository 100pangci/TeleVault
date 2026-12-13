//go:build linux

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"televault/internal/storage"

	"golang.org/x/sys/unix"
)

func main() {
	configPath := flag.String("config", "", "path to host storage-agent TOML")
	socketPath := flag.String("socket", "", "absolute path for the agent Unix socket")
	check := flag.Bool("check", false, "validate configuration offline and exit")
	status := flag.Bool("status", false, "print live backend status and exit")
	preview := flag.String("preview", "", "validate and live-preview a candidate policy TOML")
	apply := flag.String("apply", "", "validate, install and reload a candidate policy TOML")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	switch {
	case *check:
		if *configPath == "" {
			fatal(errors.New("-config is required"))
		}
		if _, err := storage.LoadConfig(*configPath); err != nil {
			fatal(err)
		}
		fmt.Println("Storage agent configuration is valid. Mounts were not checked.")
		return
	case *status:
		runStatus(ctx, *configPath, *socketPath)
		return
	case *preview != "":
		runPolicy(ctx, *socketPath, *preview, false)
		return
	case *apply != "":
		runPolicy(ctx, *socketPath, *apply, true)
		return
	}

	if *configPath == "" {
		fatal(errors.New("-config is required"))
	}
	if *socketPath == "" {
		fatal(errors.New("-socket is required"))
	}

	unix.Umask(0o077)
	agent, err := storage.OpenAgentFile(*configPath)
	if err != nil {
		fatal(err)
	}
	defer agent.Close()

	slog.Info("storage agent listening", "socket", *socketPath)
	if err := agent.Serve(ctx, *socketPath); err != nil {
		fatal(err)
	}
	slog.Info("storage agent stopped")
}

func runStatus(ctx context.Context, configPath, socketPath string) {
	if socketPath != "" {
		report, err := storage.Status(ctx, socketPath)
		if err != nil {
			fatal(err)
		}
		fmt.Print(report.String())
		return
	}
	if configPath == "" {
		fatal(errors.New("-status requires -socket or -config"))
	}
	config, err := storage.LoadConfig(configPath)
	if err != nil {
		fatal(err)
	}
	report, err := storage.InspectConfig(ctx, config)
	if err != nil {
		fatal(err)
	}
	fmt.Print(report.String())
}

func runPolicy(ctx context.Context, socketPath, filename string, apply bool) {
	if socketPath == "" {
		fatal(errors.New("-preview and -apply require -socket"))
	}
	config, err := storage.LoadConfig(filename)
	if err != nil {
		fmt.Fprintf(os.Stderr, "policy invalid: %v\n", err)
		os.Exit(1)
	}
	current, err := storage.GetPolicy(ctx, socketPath)
	if err != nil {
		fatal(err)
	}
	if config.Staging != current.Staging || config.StateDir != current.StateDir ||
		config.VeraCryptBin != current.VeraCryptBin {
		fatal(errors.New("staging, state_dir and veracrypt_bin are fixed at agent startup; restart the service to change them"))
	}
	candidate := storage.PolicyFromConfig(config)
	var preview *storage.PolicyPreview
	if apply {
		preview, err = storage.ApplyPolicy(ctx, socketPath, candidate)
	} else {
		preview, err = storage.PreviewPolicy(ctx, socketPath, candidate)
	}
	if err != nil {
		fatal(err)
	}
	fmt.Print(preview.String())
	if !preview.Valid {
		os.Exit(1)
	}
}

func fatal(err error) {
	slog.Error("storage agent", "error", err)
	os.Exit(1)
}
