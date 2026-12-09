package core

import (
	"crypto/hkdf"
	"crypto/sha256"
	"log/slog"
	"slices"
	"time"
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
