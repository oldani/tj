package core

import (
	"context"
	"crypto/hkdf"
	"crypto/sha256"
	"io"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Mode string

const (
	ModeDev   Mode = "dev"
	ModeServe Mode = "serve"
	ModeTest  Mode = "test"
)

type S3 struct {
	Endpoint  string
	Bucket    string
	Region    string
	AccessKey string
	SecretKey string
}

type Settings struct {
	Mode Mode

	SecretKey      string
	DatabaseURL    string
	Port           string
	AllowedHosts   []string
	TrustedProxies []string
	CORSOrigins    []string
	TLSDomains     []string
	Storage        string
	S3             S3
	Workers        int
	Queues         []string

	LogLevel          slog.Level
	AccessTokenTTL    time.Duration
	SessionTTL        time.Duration
	MaxUploadSize     int64
	MaxUploadFiles    int
	MaxBodySize       int64
	StoragePath       string
	CSP               string
	ReadHeaderTimeout time.Duration
	ReadTimeout       time.Duration
	WriteTimeout      time.Duration
	IdleTimeout       time.Duration
	ShutdownTimeout   time.Duration
}

func (s *Settings) TJ() *Settings { return s }

func (s *Settings) TLS() bool { return len(s.TLSDomains) > 0 }

func (s *Settings) HostAllowlist() []string {
	if s.Mode == ModeTest || slices.Contains(s.AllowedHosts, "*") {
		return nil
	}
	hosts := slices.Concat(s.AllowedHosts, s.TLSDomains)
	if s.Mode == ModeDev {
		hosts = append(hosts, "localhost", "127.0.0.1", "::1")
	}
	return hosts
}

func (s *Settings) Subkey(purpose string) []byte {
	k, err := hkdf.Key(sha256.New, []byte(s.SecretKey), nil, "tj "+purpose, 32)
	if err != nil {
		panic(err)
	}
	return k
}

type Provider interface{ TJ() *Settings }

var (
	envMu      sync.Mutex
	envMissing []string
	envInvalid []string
)

func Env(name string) string {
	v, ok := os.LookupEnv(name)
	if !ok || strings.TrimSpace(v) == "" {
		envMu.Lock()
		envMissing = append(envMissing, name)
		envMu.Unlock()
	}
	return v
}

func EnvOr(name, def string) string {
	if v, ok := os.LookupEnv(name); ok && v != "" {
		return v
	}
	return def
}

func Invalid(name, why string) {
	envMu.Lock()
	envInvalid = append(envInvalid, name+": "+why)
	envMu.Unlock()
}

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

func List(v string) []string {
	var out []string
	for p := range strings.SplitSeq(v, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

type (
	settingsKey struct{}
	poolKey     struct{}
	txKey       struct{}
	diskKey     struct{}
	servicesKey struct{}
	loggerKey   struct{}
	userKey     struct{}
	limitsKey   struct{}
	bodyKey     struct{}
)

type Limits struct {
	Body   int64
	Upload int64
	Files  int
}

func WithLimits(ctx context.Context, l Limits) context.Context {
	return context.WithValue(ctx, limitsKey{}, l)
}

func LimitsOf(ctx context.Context) Limits {
	if l, ok := ctx.Value(limitsKey{}).(Limits); ok {
		return l
	}
	s := From(ctx)
	return Limits{Body: s.MaxBodySize, Upload: s.MaxUploadSize, Files: s.MaxUploadFiles}
}

func WithBody(ctx context.Context, body io.ReadCloser) context.Context {
	return context.WithValue(ctx, bodyKey{}, body)
}

func Body(ctx context.Context) (io.ReadCloser, bool) {
	b, ok := ctx.Value(bodyKey{}).(io.ReadCloser)
	return b, ok
}

func WithSettings(ctx context.Context, app Provider) context.Context {
	return context.WithValue(ctx, settingsKey{}, app)
}

func AppSettings(ctx context.Context) Provider {
	p, _ := ctx.Value(settingsKey{}).(Provider)
	if p == nil {
		panic("tj: no settings on the context; is this context derived from a tj request or command?")
	}
	return p
}

func From(ctx context.Context) *Settings { return AppSettings(ctx).TJ() }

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

func WithServices(ctx context.Context, s any) context.Context {
	return context.WithValue(ctx, servicesKey{}, s)
}

func Services(ctx context.Context) any { return ctx.Value(servicesKey{}) }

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
