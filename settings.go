package tj

import (
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/oldani/tj/internal/core"
	"github.com/oldani/tj/internal/migrate"
)

type Mode = core.Mode

const (
	ModeDev   = core.ModeDev
	ModeServe = core.ModeServe
	ModeTest  = core.ModeTest
)

type Settings = core.Settings

type S3Settings = core.S3

const MigrationsDir = migrate.Dir

const DefaultCSP = "default-src 'self'; frame-ancestors 'none'"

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
		Workers: EnvParse("WORKERS", 0, wholeNumber),
		Queues:  core.List(EnvOr("QUEUES", "")),

		LogLevel:          slog.LevelInfo,
		AccessTokenTTL:    15 * time.Minute,
		SessionTTL:        720 * time.Hour,
		MaxUploadSize:     32 << 20,
		MaxUploadFiles:    20,
		MaxBodySize:       1 << 20,
		StoragePath:       "storage",
		CSP:               DefaultCSP,
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       120 * time.Second,
		ShutdownTimeout:   15 * time.Second,
		StreamHeartbeat:   15 * time.Second,
	}
}

func Env(name string) string { return core.Env(name) }

func EnvOr(name, def string) string { return core.EnvOr(name, def) }

func EnvParse[T any](name string, def T, parse func(string) (T, error)) T {
	v := core.EnvOr(name, "")
	if v == "" {
		return def
	}
	t, err := parse(v)
	if err != nil {
		core.Invalid(name, fmt.Sprintf("%v (got %q)", err, v))
		return def
	}
	return t
}

func wholeNumber(v string) (int, error) {
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return 0, errors.New("must be a whole number")
	}
	return n, nil
}
