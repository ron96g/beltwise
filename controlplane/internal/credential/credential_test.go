package credential

import (
	"strings"
	"testing"

	"github.com/ron96g/beltwise/controlplane/internal/redact"
)

func TestRepoFromURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://github.com/o/r.git":      "o/r",
		"git@github.com:o/r.git":          "o/r",
		"ssh://git@github.com/o/r":        "o/r",
		"file:///tmp/x/o/r.git":           "o/r",
		"https://github.com/o":            "",
		"https://ghe.example/api/v3/o/r/": "o/r",
	} {
		if got := RepoFromURL(in); got != want {
			t.Errorf("RepoFromURL(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRedactsKeysAndJWTs(t *testing.T) {
	s := redact.String("key -----BEGIN RSA PRIVATE KEY-----\nMIIabc\n-----END RSA PRIVATE KEY----- jwt eyJhbGciOiJSUzI1NiJ9.eyJpc3MiOiJJdjIzIn0.c2lnbmF0dXJlLXg tok ghs_abcdefghijklmnopqrstu")
	for _, leak := range []string{"MIIabc", "eyJhbGci", "ghs_abc"} {
		if strings.Contains(s, leak) {
			t.Fatalf("%q not redacted: %s", leak, s)
		}
	}
}
