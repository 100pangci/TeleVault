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
	flag.Parse()

	if *configPath == "" {
		fatal(errors.New("-config is required"))
	}
	config, err := storage.LoadConfig(*configPath)
	if err != nil {
		fatal(err)
	}
	if *check {
		fmt.Println("Storage agent configuration is valid. Mounts were not checked.")
		return
	}
	if *socketPath == "" {
		fatal(errors.New("-socket is required"))
	}

	unix.Umask(0o077)
	agent, err := storage.OpenAgent(config)
	if err != nil {
		fatal(err)
	}
	defer agent.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	slog.Info("storage agent listening", "socket", *socketPath)
	if err := agent.Serve(ctx, *socketPath); err != nil {
		fatal(err)
	}
	slog.Info("storage agent stopped")
}

func fatal(err error) {
	slog.Error("storage agent", "error", err)
	os.Exit(1)
}
