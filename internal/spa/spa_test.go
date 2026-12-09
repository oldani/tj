package spa

import "testing"

func TestAcceptedEncodings(t *testing.T) {
	got := acceptedEncodings("gzip, deflate, br;q=0, zstd;q=0.5")
	if !got["gzip"] || got["br"] || !got["zstd"] {
		t.Fatalf("acceptedEncodings = %v", got)
	}
}
