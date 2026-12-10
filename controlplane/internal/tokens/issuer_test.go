package tokens

import (
	"testing"
	"time"
)

func TestIssueVerifyRevoke(t *testing.T) {
	issuer := NewIssuer()
	token, err := issuer.Issue("run-1", Grant{})
	if err != nil {
		t.Fatal(err)
	}
	if run, ok := issuer.Verify(token); !ok || run != "run-1" {
		t.Fatalf("verify = %q, %v; want run-1, true", run, ok)
	}
	if _, ok := issuer.Verify("not-a-token"); ok {
		t.Fatal("an unknown token verified")
	}
	if n := issuer.Revoke("run-1"); n != 1 {
		t.Fatalf("revoked %d tokens, want 1", n)
	}
	if _, ok := issuer.Verify(token); ok {
		t.Fatal("a revoked token verified")
	}
}

func TestEnsureReusesTheRunToken(t *testing.T) {
	issuer := NewIssuer()
	first, err := issuer.Ensure("run-1", Grant{})
	if err != nil {
		t.Fatal(err)
	}
	second, err := issuer.Ensure("run-1", Grant{})
	if err != nil {
		t.Fatal(err)
	}
	if first != second {
		t.Fatalf("Ensure issued a new token: %q != %q", first, second)
	}
}

// A long run keeps its token while it is reconciled: Ensure renews the expiry, so the TTL bounds idleness, not length.
func TestEnsureRenewsALiveToken(t *testing.T) {
	issuer := NewIssuer()
	grant := Grant{TTL: 80 * time.Millisecond}
	token, err := issuer.Ensure("run-1", grant)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ { // 5 x 40ms = 200ms, well past the 80ms TTL
		time.Sleep(40 * time.Millisecond)
		again, err := issuer.Ensure("run-1", grant)
		if err != nil {
			t.Fatal(err)
		}
		if again != token {
			t.Fatalf("Ensure issued a new token while the old one was live")
		}
	}
	if _, ok := issuer.Verify(token); !ok {
		t.Fatal("a renewed token expired")
	}
	time.Sleep(120 * time.Millisecond) // no longer reconciled
	if _, ok := issuer.Verify(token); ok {
		t.Fatal("an idle token outlived its TTL")
	}
}
