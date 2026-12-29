package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	sdk "github.com/thingspanel/device-connector-sdk-go"
)

func main() {
	info := sdk.FromEnv()
	if info.ServiceIdentifier == "" || info.InstanceID == "" {
		slog.Error("CONNECTOR_SERVICE_IDENTIFIER and CONNECTOR_INSTANCE_ID are required")
		os.Exit(1)
	}
	// Release blocked until exact private-user terms are verified. Explicit local
	// operator switch prevents this private prototype from silently running.
	if os.Getenv("PLEOS_PRIVATE_PROTOTYPE") != "owner-self-hosted" {
		slog.Error("private prototype disabled; owner self-hosted acceptance required")
		os.Exit(1)
	}
	owner, err := ownerFromEnv()
	if err != nil || info.BackendURL == "" || info.RuntimeToken == "" {
		slog.Error("owner configuration or managed runtime identity unavailable")
		os.Exit(1)
	}
	h := newHandler(info, owner)
	server := sdk.NewServer(info, h)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	go h.runTelemetry(ctx)
	go startReconciliation(ctx, server.Platform(), h)
	if err := server.Run(ctx); err != nil {
		slog.Error("connector stopped", "error", err)
		os.Exit(1)
	}
}
