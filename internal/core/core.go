// Package core holds the types shared by tj's packages: settings, mode and the
// context plumbing that carries them to handlers, queries and commands.
package core

import (
	"context"
	"crypto/hkdf"
	"crypto/sha256"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Mode is how the binary was started; it is decided by the command.
type Mode string

const (
	ModeDev   Mode = "dev"
	ModeServe Mode = "serve"
	ModeTest  Mode = "test"
)

// S3 holds the S3-compatible storage configuration.
type S3 struct {
	Endpoint  string
	Bucket    string
	Region    string
	AccessKey string
	SecretKey string
}

// Settings are tj's own settings. Apps embed them in their settings struct.
type Settings struct {
	// Mode is set by tj after the app's settings constructor returns.
	Mode Mode

	// From the environment.
	SecretKey      string
	DatabaseURL    string
	Port           string
	AllowedHosts   []string
	TrustedProxies []string
	CORSOrigins    []string
	TLSDomains     []string
	Storage        string // "local" or "s3"
	S3             S3

	// Behavior.
	LogLevel          slog.Level
	AccessTokenTTL    time.Duration
	SessionTTL        time.Duration
	MaxUploadSize     int64
	MaxBodySize       int64
	StoragePath       string
	CSP               string
	ReadHeaderTimeout time.Duration
	ReadTimeout       time.Duration
	WriteTimeout      time.Duration
	IdleTimeout       time.Duration
	ShutdownTimeout   time.Duration
}

// TJ returns tj's part of an app's settings. It is promoted through embedding,
// so any app settings struct satisfies [Provider].
func (s *Settings) TJ() *Settings { return s }

// TLS reports whether Let's Encrypt TLS is on.
func (s *Settings) TLS() bool { return len(s.TLSDomains) > 0 }

// Subkey derives a purpose-specific key from SECRET_KEY.
func (s *Settings) Subkey(purpose string) []byte {
	k, err := hkdf.Key(sha256.New, []byte(s.SecretKey), nil, "tj "+purpose, 32)
	if err != nil {
		panic(err) // only fails for absurd lengths
	}
	return k
}

// Provider is implemented by every struct embedding [Settings].
type Provider interface{ TJ() *Settings }

// Env collection: missing required variables are reported together.

var (
	envMu      sync.Mutex
	envMissing []string
	envInvalid []string
)

// Env returns a required environment variable, recording it when missing.
func Env(name string) string {
	v, ok := os.LookupEnv(name)
	if !ok || strings.TrimSpace(v) == "" {
		envMu.Lock()
		envMissing = append(envMissing, name)
		envMu.Unlock()
	}
	return v
}

// EnvOr returns an optional environment variable or def.
func EnvOr(name, def string) string {
	if v, ok := os.LookupEnv(name); ok && v != "" {
		return v
	}
	return def
}

// Invalid records an environment variable with an unusable value.
func Invalid(name, why string) {
	envMu.Lock()
	envInvalid = append(envInvalid, name+": "+why)
	envMu.Unlock()
}

// CollectEnv runs fn and returns the missing and invalid variables it found.
// Calls are serialized so concurrent boots (parallel tests) don't mix reports.
var collectMu sync.Mutex

func CollectEnv(fn func()) (missing, invalid []string) {
	collectMu.Lock()
	defer collectMu.Unlock()
	envMu.Lock()
	envMissing, envInvalid = nil, nil
	envMu.Unlock()
	fn()
	envMu.Lock()
	defer envMu.Unlock()
	return envMissing, envInvalid
}

// List splits a comma-separated value, dropping blanks.
func List(v string) []string {
	var out []string
	for p := range strings.SplitSeq(v, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// Context plumbing.

type (
	settingsKey struct{}
	poolKey     struct{}
	txKey       struct{}
	diskKey     struct{}
	loggerKey   struct{}
	userKey     struct{}
)

// WithSettings stores the app's settings (a pointer to a struct embedding Settings).
func WithSettings(ctx context.Context, app Provider) context.Context {
	return context.WithValue(ctx, settingsKey{}, app)
}

// AppSettings returns the app's settings stored by WithSettings.
func AppSettings(ctx context.Context) Provider {
	p, _ := ctx.Value(settingsKey{}).(Provider)
	if p == nil {
		panic("tj: no settings on the context; is this context derived from a tj request or command?")
	}
	return p
}

// From returns tj's settings from the context.
func From(ctx context.Context) *Settings { return AppSettings(ctx).TJ() }

// Querier is what both a pool and a transaction can do.
type Querier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Begin(ctx context.Context) (pgx.Tx, error)
}

func WithPool(ctx context.Context, p *pgxpool.Pool) context.Context {
	return context.WithValue(ctx, poolKey{}, p)
}

func Pool(ctx context.Context) *pgxpool.Pool {
	p, _ := ctx.Value(poolKey{}).(*pgxpool.Pool)
	if p == nil {
		panic("tj: no database pool on the context")
	}
	return p
}

func WithTx(ctx context.Context, tx pgx.Tx) context.Context {
	return context.WithValue(ctx, txKey{}, tx)
}

// DB returns the current transaction, or the pool.
func DB(ctx context.Context) Querier {
	if tx, ok := ctx.Value(txKey{}).(pgx.Tx); ok {
		return tx
	}
	return Pool(ctx)
}

func WithDisk(ctx context.Context, d any) context.Context {
	return context.WithValue(ctx, diskKey{}, d)
}

func Disk(ctx context.Context) any { return ctx.Value(diskKey{}) }

func WithLogger(ctx context.Context, l *slog.Logger) context.Context {
	return context.WithValue(ctx, loggerKey{}, l)
}

func Logger(ctx context.Context) *slog.Logger {
	if l, ok := ctx.Value(loggerKey{}).(*slog.Logger); ok {
		return l
	}
	return slog.Default()
}

func WithUserID(ctx context.Context, id uuid.UUID) context.Context {
	return context.WithValue(ctx, userKey{}, id)
}

func UserID(ctx context.Context) (uuid.UUID, bool) {
	id, ok := ctx.Value(userKey{}).(uuid.UUID)
	return id, ok
}
