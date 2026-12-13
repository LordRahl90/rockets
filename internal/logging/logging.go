package logging

import (
	"context"
	"io"
	"log/slog"
	"os"
	"strings"
)

func Setup(service string, sinks ...slog.Handler) {
	slog.SetDefault(New(os.Stdout, service, os.Getenv("LOG_FORMAT"), os.Getenv("LOG_LEVEL"), sinks...))
}

func New(w io.Writer, service, format, level string, sinks ...slog.Handler) *slog.Logger {
	minLevel := parseLevel(level)
	opts := &slog.HandlerOptions{Level: minLevel}

	var console slog.Handler
	if strings.EqualFold(format, "text") {
		console = slog.NewTextHandler(w, opts)
	} else {
		console = slog.NewJSONHandler(w, opts)
	}

	handlers := []slog.Handler{console}
	for _, sink := range sinks {
		handlers = append(handlers, leveled{Handler: sink, min: minLevel})
	}
	return slog.New(slog.NewMultiHandler(handlers...)).With("service", service)
}

type leveled struct {
	slog.Handler
	min slog.Level
}

func (h leveled) Enabled(ctx context.Context, level slog.Level) bool {
	return level >= h.min && h.Handler.Enabled(ctx, level)
}

func (h leveled) WithAttrs(attrs []slog.Attr) slog.Handler {
	return leveled{Handler: h.Handler.WithAttrs(attrs), min: h.min}
}

func (h leveled) WithGroup(name string) slog.Handler {
	return leveled{Handler: h.Handler.WithGroup(name), min: h.min}
}

func parseLevel(s string) slog.Level {
	switch strings.ToLower(s) {
	case "debug":
		return slog.LevelDebug
	case "warn":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}
