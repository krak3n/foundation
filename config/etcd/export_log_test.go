package etcd

import (
	"log/slog"

	"go.uber.org/zap"
)

// SlogLogger is the zap logger that WithSlogLogger gives the client, so that a
// test can write to it without a client.
func SlogLogger(l *slog.Logger) *zap.Logger { return slogLogger(l) }
