// Command gemel runs the Gemel digital twin runtime.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/CePseudoBE/gemel"
)

// Overridden at build time with -ldflags -X.
var (
	version = "dev"
	commit  = "none"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	// Restoring the default handler lets a second Ctrl+C kill a slow shutdown.
	go func() {
		<-ctx.Done()
		stop()
	}()
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	err := run(ctx, os.Args[1:], os.Stdout, logger)
	stop()
	if err != nil {
		logger.Error("gemel stopped", "err", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, stdout io.Writer, logger *slog.Logger) (err error) {
	if len(args) > 0 && args[0] == "version" {
		_, err = fmt.Fprintf(stdout, "gemel %s (%s)\n", version, commit)
		return err
	}
	flags := flag.NewFlagSet("gemel", flag.ContinueOnError)
	configPath := flags.String("config", "gemel.yaml", "path to the YAML config file")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return fmt.Errorf("parse flags: %w", err)
	}
	if flags.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", flags.Arg(0))
	}
	cfg, err := loadConfig(*configPath)
	if err != nil {
		return err
	}
	cfg.Gemel.Logger = logger
	g, err := gemel.New(ctx, cfg.Gemel)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, g.Close()) }()
	var listenConfig net.ListenConfig
	listener, err := listenConfig.Listen(ctx, "tcp", cfg.Listen)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", cfg.Listen, err)
	}
	logger.Info("gemel started", "addr", listener.Addr().String(), "version", version)
	if err := g.Serve(ctx, listener); err != nil {
		return err
	}
	logger.Info("gemel stopped cleanly")
	return nil
}

func loadConfig(path string) (config, error) {
	file, err := os.Open(filepath.Clean(path))
	if err != nil {
		return config{}, fmt.Errorf("load config: %w", err)
	}
	defer file.Close()
	cfg, err := parseConfig(file)
	if err != nil {
		return config{}, fmt.Errorf("load config %s: %w", path, err)
	}
	return cfg, nil
}
