package tj

import (
	"io"
	"log/slog"
	"os"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lmittmann/tint"

	"github.com/oldani/tj/internal/core"
)

// newLogger returns JSON logs in serve, colored text in dev and only
// warnings and errors in tests.
func newLogger(mode Mode, level slog.Level) *slog.Logger {
	switch mode {
	case ModeDev:
		return textLogger(os.Stderr, level, true)
	case ModeTest:
		return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: max(level, slog.LevelWarn)}))
	default:
		return slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: level}))
	}
}

func textLogger(w io.Writer, level slog.Level, color bool) *slog.Logger {
	return slog.New(tint.NewTextHandler(w, &tint.Options{Level: level, TimeFormat: time.TimeOnly, NoColor: !color}))
}

// accessLog writes one line per request. /health is not logged.
func accessLog(c *gin.Context) {
	if c.Request.URL.Path == "/health" {
		c.Next()
		return
	}
	start := time.Now()
	c.Next()

	status := c.Writer.Status()
	attrs := []slog.Attr{
		slog.String("method", c.Request.Method),
		slog.String("path", c.Request.URL.Path),
		slog.Int("status", status),
		slog.Duration("duration", time.Since(start)),
	}
	if id, ok := core.UserID(c.Request.Context()); ok {
		attrs = append(attrs, slog.String("user_id", id.String()))
	}
	level := slog.LevelInfo
	if status >= 500 {
		level = slog.LevelError
	}
	core.Logger(c).LogAttrs(c, level, "request", attrs...)
}
