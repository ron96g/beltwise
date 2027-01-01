package auth

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestAuditNameCarriesIssuerAndSubject(t *testing.T) {
	p := Principal{Issuer: "https://idp.example", Subject: "u-1", Email: "a@example.com"}
	if got := p.AuditName(); got != "https://idp.example#u-1" {
		t.Fatalf("AuditName = %q", got)
	}
	if p.Snapshot().Subject != "u-1" || p.Snapshot().Issuer != "https://idp.example" {
		t.Fatalf("snapshot = %+v", p.Snapshot())
	}
}

func TestIsHumanPrincipal(t *testing.T) {
	ok := Principal{Issuer: "https://idp", Subject: "alice", Groups: []string{"dev"}}
	if !ok.IsHumanPrincipal() {
		t.Fatalf("a normal human principal must be allowed")
	}
	for _, bad := range []Principal{
		{Issuer: "https://idp", Subject: "system:serviceaccount:x:y"},
		{Issuer: "https://idp", Subject: "alice", Groups: []string{"system:masters"}},
		{Issuer: "https://idp", Subject: "alice", Roles: []string{"system:masters"}},
		{Issuer: "", Subject: "alice"},
		{Issuer: "https://idp", Subject: ""},
	} {
		if bad.IsHumanPrincipal() {
			t.Fatalf("machine/system principal %+v must be refused before authorization", bad)
		}
	}
	if !IsHuman(ok.Snapshot()) || IsHuman(Principal{Subject: "system:x"}.Snapshot()) {
		t.Fatalf("snapshot human check mismatch")
	}
}

func TestOIDCBoundsJWKSSize(t *testing.T) {
	var keys []map[string]any
	for i := 0; i <= maxJWKSKeys; i++ {
		keys = append(keys, map[string]any{"kty": "RSA", "kid": fmt.Sprintf("k%d", i), "use": "sig", "n": "AQAB", "e": "AQAB"})
	}
	var base string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/.well-known/openid-configuration" {
			_ = json.NewEncoder(w).Encode(map[string]any{"issuer": base, "jwks_uri": base + "/jwks"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": keys})
	}))
	defer srv.Close()
	base = srv.URL
	o := NewOIDC(base, "console")
	o.HTTPClient = &http.Client{Timeout: 2 * time.Second}
	tok := "eyJhbGciOiJSUzI1NiIsImtpZCI6Inp6eiJ9.eyJzdWIiOiJhbGljZSJ9.c2ln"
	if _, err := o.Authenticate(context.Background(), tok); err == nil || !strings.Contains(err.Error(), "JWKS") {
		t.Fatalf("an oversized JWKS must be refused, got %v", err)
	}
}
