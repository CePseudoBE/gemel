// Command collector embeds Gemel with a custom Go collector that reports the uptime of this process.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"time"

	"github.com/CePseudoBE/gemel"
	"github.com/CePseudoBE/gemel/core"
)

// uptime emits the seconds since start, at start and then once a minute, into one entity property.
type uptime struct {
	entity core.EntityID
	start  time.Time
}

func (u uptime) Collect(ctx context.Context, emit func(context.Context, []core.Change) error) error {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		now := time.Now()
		change := core.Change{
			EntityID: u.entity,
			Name:     "uptime",
			Property: core.Property{Value: core.NumberValue(now.Sub(u.start).Seconds()), Unit: "SEC", ObservedAt: now},
		}
		if err := emit(ctx, []core.Change{change}); err != nil {
			return fmt.Errorf("emit uptime: %w", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	err := run(ctx)
	stop()
	if err != nil {
		slog.Error("collector example stopped", "err", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) (err error) {
	entity, err := core.ParseEntityID("urn:ngsi-ld:Process:gemel-example")
	if err != nil {
		return fmt.Errorf("parse entity ID: %w", err)
	}
	g, err := gemel.New(ctx, gemel.Config{
		SQLitePath: "collector-example.db",
		Entities:   []core.EntityID{entity},
		Collectors: map[string]gemel.Collector{"uptime": uptime{entity: entity, start: time.Now()}},
	})
	if err != nil {
		return fmt.Errorf("start gemel: %w", err)
	}
	defer func() { err = errors.Join(err, g.Close()) }()
	var listenConfig net.ListenConfig
	listener, err := listenConfig.Listen(ctx, "tcp", "127.0.0.1:8080")
	if err != nil {
		return fmt.Errorf("listen on 127.0.0.1:8080: %w", err)
	}
	slog.Info("open http://127.0.0.1:8080/ngsi-ld/v1/entities/" + entity.String())
	return g.Serve(ctx, listener)
}
