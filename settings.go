package tj

import (
	"log/slog"
	"strings"
	"time"

	"github.com/oldani/tj/internal/core"
)

// Mode is how the binary runs: dev (`tj dev`), serve, or test (tjtest).
type Mode = core.Mode

const (
	ModeDev   = core.ModeDev
	ModeServe = core.ModeServe
	ModeTest  = core.ModeTest
)

// Settings are tj's settings; embed them in the app's settings struct.
// Secrets and per-deployment values come from the environment, behavior is
// set in code.
type Settings = core.Settings

// S3Settings configure the S3-compatible storage driver.
type S3Settings = core.S3

// DefaultCSP is the Content-Security-Policy sent with every response.
const DefaultCSP = "default-src 'self'; frame-ancestors 'none'"

// Defaults returns tj's settings, reading tj's environment variables.
func Defaults() Settings {
	return Settings{
		SecretKey:      Env("SECRET_KEY"),
		DatabaseURL:    Env("DATABASE_URL"),
		Port:           EnvOr("PORT", "8080"),
		AllowedHosts:   core.List(EnvOr("ALLOWED_HOSTS", "")),
		TrustedProxies: core.List(EnvOr("TRUSTED_PROXIES", "")),
		CORSOrigins:    core.List(EnvOr("CORS_ORIGINS", "")),
		TLSDomains:     core.List(EnvOr("TLS_DOMAINS", "")),
		Storage:        strings.ToLower(EnvOr("STORAGE", "local")),
		S3: S3Settings{
			Endpoint:  EnvOr("S3_ENDPOINT", ""),
			Bucket:    EnvOr("S3_BUCKET", ""),
			Region:    EnvOr("S3_REGION", ""),
			AccessKey: EnvOr("S3_ACCESS_KEY", ""),
			SecretKey: EnvOr("S3_SECRET_KEY", ""),
		},

		LogLevel:          slog.LevelInfo,
		AccessTokenTTL:    15 * time.Minute,
		SessionTTL:        720 * time.Hour,
		MaxUploadSize:     32 << 20,
		MaxBodySize:       1 << 20,
		StoragePath:       "storage",
		CSP:               DefaultCSP,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
		ShutdownTimeout:   15 * time.Second,
	}
}

// Env returns a required environment variable. Missing variables are
// reported together when the app boots.
func Env(name string) string { return core.Env(name) }

// EnvOr returns an optional environment variable, or def when unset.
func EnvOr(name, def string) string { return core.EnvOr(name, def) }
