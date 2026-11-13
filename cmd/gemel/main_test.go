package main

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	mqtt "github.com/mochi-mqtt/server/v2"
	"github.com/mochi-mqtt/server/v2/hooks/auth"
	"github.com/mochi-mqtt/server/v2/listeners"
)

const testDeadline = 10 * time.Second

func startBroker(t *testing.T) (*mqtt.Server, string) {
	t.Helper()
	srv := mqtt.New(&mqtt.Options{Logger: slog.New(slog.DiscardHandler)})
	if err := srv.AddHook(new(auth.AllowHook), nil); err != nil {
		t.Fatal(err)
	}
	listener := listeners.NewTCP(listeners.Config{ID: "tcp", Address: "127.0.0.1:0"})
	if err := srv.AddListener(listener); err != nil {
		t.Fatal(err)
	}
	if err := srv.Serve(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	return srv, "tcp://" + listener.Address()
}

func writeConfig(t *testing.T, brokerURL, listen string) string {
	t.Helper()
	dir := t.TempDir()
	content := strings.NewReplacer(
		"listen: 127.0.0.1:8080", "listen: "+listen,
		"sqlite: gemel.db", "sqlite: "+filepath.ToSlash(filepath.Join(dir, "gemel.db")),
		"broker: tcp://127.0.0.1:1883", "broker: "+brokerURL,
	).Replace(validYAML)
	path := filepath.Join(dir, "gemel.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestRunStopsCleanlyOnCancel(t *testing.T) {
	srv, brokerURL := startBroker(t)
	path := writeConfig(t, brokerURL, "127.0.0.1:0")
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	stopped := make(chan struct{})
	go func() {
		done <- run(ctx, []string{"-config", path}, io.Discard, slog.New(slog.DiscardHandler))
		close(stopped)
	}()
	// Runs before TempDir cleanup, so the SQLite file is closed even when the test fails early.
	t.Cleanup(func() {
		cancel()
		<-stopped
	})

	timeout := time.After(testDeadline)
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for len(srv.Topics.Subscribers("sensors/k205/temperature").Subscriptions) == 0 {
		select {
		case err := <-done:
			t.Fatalf("run returned before subscribing: %v", err)
		case <-timeout:
			t.Fatal("timed out waiting for the ingest subscription")
		case <-ticker.C:
		}
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("run returned %v, want nil", err)
		}
	case <-time.After(testDeadline):
		t.Fatal("run did not return after cancel")
	}
}

func TestRunMissingConfigFile(t *testing.T) {
	err := run(t.Context(), []string{"-config", filepath.Join(t.TempDir(), "missing.yaml")}, io.Discard, slog.New(slog.DiscardHandler))
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("run error = %v, want fs.ErrNotExist", err)
	}
}

func TestRunRejectsArguments(t *testing.T) {
	tests := []struct {
		name string
		args []string
	}{
		{name: "unknown flag", args: []string{"-confg", "x.yaml"}},
		{name: "positional argument", args: []string{"serve"}},
		{name: "argument after flags", args: []string{"-config", "x.yaml", "version"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := run(t.Context(), tt.args, io.Discard, slog.New(slog.DiscardHandler)); err == nil {
				t.Fatalf("run(%q) returned nil", tt.args)
			}
		})
	}
}

func TestRunHelpSucceeds(t *testing.T) {
	if err := run(t.Context(), []string{"-h"}, io.Discard, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatalf("run -h: %v", err)
	}
}

// TempDir cleanup fails on Windows if the SQLite file is still open, so this also checks Close ran.
func TestRunClosesStoreWhenListenFails(t *testing.T) {
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	path := writeConfig(t, "tcp://127.0.0.1:1", taken.Addr().String())
	err = run(t.Context(), []string{"-config", path}, io.Discard, slog.New(slog.DiscardHandler))
	if err == nil || !strings.Contains(err.Error(), "listen on") {
		t.Fatalf("run error = %v, want a listen error", err)
	}
}

func TestRunVersion(t *testing.T) {
	var out strings.Builder
	if err := run(t.Context(), []string{"version"}, &out, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatalf("run version: %v", err)
	}
	if !strings.HasPrefix(out.String(), "gemel dev") {
		t.Errorf("version output = %q", out.String())
	}
}
