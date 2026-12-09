package tj

import (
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
		Workers: envCount("WORKERS"),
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
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
		ShutdownTimeout:   15 * time.Second,
	}
}

func Env(name string) string { return core.Env(name) }

func envCount(name string) int {
	v := EnvOr(name, "0")
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		core.Invalid(name, "must be a whole number, got "+strconv.Quote(v))
		return 0
	}
	return n
}

func EnvOr(name, def string) string { return core.EnvOr(name, def) }
