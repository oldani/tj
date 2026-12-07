package middleware

import "testing"

func TestHostAllowed(t *testing.T) {
	allowed := []string{"example.com", ".example.org", "::1"}
	for host, want := range map[string]bool{
		"example.com":      true,
		"EXAMPLE.com:8080": true,
		"www.example.com":  false,
		"example.org":      true,
		"api.example.org":  true,
		"badexample.org":   false,
		"[::1]:8080":       true,
		"evil.com":         false,
		"example.com.evil": false,
	} {
		if got := hostAllowed(host, allowed); got != want {
			t.Errorf("hostAllowed(%q) = %v, want %v", host, got, want)
		}
	}
}
