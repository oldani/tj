package core

import (
	"os"
	"strings"
	"sync"
)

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
