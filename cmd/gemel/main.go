// Command gemel runs the Gemel digital twin runtime.
package main

import (
	"bufio"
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
	"strings"
	"syscall"
	"time"

	"github.com/CePseudoBE/gemel"
	"github.com/CePseudoBE/gemel/core"
	"github.com/CePseudoBE/gemel/internal/auth"
	"github.com/CePseudoBE/gemel/internal/model"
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
	if len(args) > 0 && args[0] == "hash-password" {
		if len(args) > 1 {
			return errors.New("hash-password takes no argument: it reads the password from standard input")
		}
		return hashPassword(os.Stdin, stdout)
	}
	if len(args) > 0 && args[0] == "upload" {
		return upload(ctx, args[1:], stdout, os.LookupEnv)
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
	cfg, err := loadConfig(*configPath, time.Now(), os.LookupEnv)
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

// hashPassword reads the password from stdin, since command arguments end up in the shell history and process list.
func hashPassword(stdin io.Reader, stdout io.Writer) error {
	line, err := bufio.NewReader(stdin).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("read password: %w", err)
	}
	hash, err := auth.HashPassword(strings.TrimRight(line, "\r\n"))
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(stdout, hash)
	return err
}

// loadConfig reads the config file and the model file it names; model properties without observedAt get now.
func loadConfig(path string, now time.Time, lookupEnv func(string) (string, bool)) (config, error) {
	file, err := os.Open(filepath.Clean(path))
	if err != nil {
		return config{}, fmt.Errorf("load config: %w", err)
	}
	defer file.Close()
	cfg, err := parseConfig(file)
	if err != nil {
		return config{}, fmt.Errorf("load config %s: %w", path, err)
	}
	if cfg.Gemel.StatusToken, err = expandSetting(cfg.Gemel.StatusToken, lookupEnv); err != nil {
		return config{}, fmt.Errorf("load config %s: status token: %w", path, err)
	}
	if cfg.Gemel.BrokerURL, err = expandSetting(cfg.Gemel.BrokerURL, lookupEnv); err != nil {
		return config{}, fmt.Errorf("load config %s: broker: %w", path, err)
	}
	if cfg.Gemel.PostgresURL, err = expandSetting(cfg.Gemel.PostgresURL, lookupEnv); err != nil {
		return config{}, fmt.Errorf("load config %s: postgres: %w", path, err)
	}
	if cfg.Gemel.Auth != nil {
		if err := expandAuth(cfg.Gemel.Auth, lookupEnv); err != nil {
			return config{}, fmt.Errorf("load config %s: %w", path, err)
		}
	}
	if err := expandAssets(cfg.Gemel.Assets, path, lookupEnv); err != nil {
		return config{}, fmt.Errorf("load config %s: %w", path, err)
	}
	for _, sourcePath := range cfg.SourcePaths {
		source, err := loadSource(besideConfig(path, sourcePath), lookupEnv)
		if err != nil {
			return config{}, err
		}
		cfg.Gemel.Sources = append(cfg.Gemel.Sources, source)
	}
	if cfg.ModelPath == "" {
		return cfg, nil
	}
	cfg.Gemel.Model, err = loadModel(besideConfig(path, cfg.ModelPath), now)
	if err != nil {
		return config{}, err
	}
	return cfg, nil
}

// besideConfig resolves path from the config file, so files stay the same whatever directory a service manager starts in.
func besideConfig(configPath, path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(filepath.Dir(configPath), path)
}

func loadModel(path string, now time.Time) ([]core.Entity, error) {
	file, err := os.Open(filepath.Clean(path))
	if err != nil {
		return nil, fmt.Errorf("%w: model: %w", gemel.ErrInvalidConfig, err)
	}
	defer file.Close()
	entities, err := model.Parse(file, now)
	if err != nil {
		return nil, fmt.Errorf("%w: model %s: %w", gemel.ErrInvalidConfig, path, err)
	}
	return entities, nil
}
