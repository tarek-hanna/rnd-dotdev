package web

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestPairingTokenAndShortCodeRedemption(t *testing.T) {
	t.Parallel()

	auth, err := NewAuthManager()
	if err != nil {
		t.Fatalf("NewAuthManager: %v", err)
	}

	// Token redemption + single-use consumption.
	p1, err := auth.GeneratePairing("http://127.0.0.1:7777/")
	if err != nil {
		t.Fatalf("GeneratePairing: %v", err)
	}
	if len(p1.Token) < 40 {
		t.Fatalf("expected 32-byte base64url token, got len=%d", len(p1.Token))
	}
	if len(p1.ShortCode) != 9 || p1.ShortCode[4] != '-' {
		t.Fatalf("expected XXXX-XXXX short code, got %q", p1.ShortCode)
	}
	wantURL := "http://127.0.0.1:7777/login#code=" + p1.Token
	if p1.URL != wantURL {
		t.Fatalf("URL = %q, want %q", p1.URL, wantURL)
	}
	if !strings.HasPrefix(p1.SVG, "<svg ") {
		t.Fatalf("expected inline SVG QR, got %q", p1.SVG)
	}

	ok, limited := auth.RedeemPairing("127.0.0.1:12345", p1.Token)
	if !ok || limited {
		t.Fatalf("RedeemPairing(token) = (%v, %v), want (true, false)", ok, limited)
	}
	// Second use of same token must fail (single-use).
	ok, limited = auth.RedeemPairing("127.0.0.1:12345", p1.Token)
	if ok || limited {
		t.Fatalf("second RedeemPairing(token) = (%v, %v), want (false, false)", ok, limited)
	}
	// Short code of the consumed pairing must also be invalid now.
	ok, limited = auth.RedeemPairing("127.0.0.1:12345", p1.ShortCode)
	if ok || limited {
		t.Fatalf("RedeemPairing(consumed short code) = (%v, %v), want (false, false)", ok, limited)
	}

	// Short code redemption is case- and hyphen-insensitive.
	p2, err := auth.GeneratePairing("https://mac.ts.net:8445")
	if err != nil {
		t.Fatalf("GeneratePairing 2: %v", err)
	}
	lowerNoHyphen := strings.ToLower(strings.ReplaceAll(p2.ShortCode, "-", ""))
	ok, limited = auth.RedeemPairing("100.64.0.2:5555", "  "+lowerNoHyphen+"  ")
	if !ok || limited {
		t.Fatalf("RedeemPairing(short code) = (%v, %v), want (true, false)", ok, limited)
	}
}

func TestPairingExpiry(t *testing.T) {
	t.Parallel()

	auth, err := NewAuthManager()
	if err != nil {
		t.Fatalf("NewAuthManager: %v", err)
	}
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	auth.now = func() time.Time { return now }

	p, err := auth.GeneratePairing("http://127.0.0.1:7777")
	if err != nil {
		t.Fatalf("GeneratePairing: %v", err)
	}

	// Advance past 5-minute TTL.
	now = now.Add(PairingTTL + time.Second)
	ok, limited := auth.RedeemPairing("127.0.0.1:9999", p.ShortCode)
	if ok || limited {
		t.Fatalf("expired pairing redeemed: (%v, %v)", ok, limited)
	}
}

func TestPairingRateLimit(t *testing.T) {
	t.Parallel()

	auth, err := NewAuthManager()
	if err != nil {
		t.Fatalf("NewAuthManager: %v", err)
	}
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	auth.now = func() time.Time { return now }

	p, err := auth.GeneratePairing("http://127.0.0.1:7777")
	if err != nil {
		t.Fatalf("GeneratePairing: %v", err)
	}

	// 5 failed attempts from same IP (different ephemeral ports).
	for i := 0; i < RateLimitMaxAttempts; i++ {
		ok, limited := auth.RedeemPairing("192.0.2.10:1000"+string(rune('0'+i)), "WRONG-CODE")
		if ok || limited {
			t.Fatalf("attempt %d: got (%v, %v), want (false, false)", i+1, ok, limited)
		}
	}

	// 6th attempt must be rate-limited even with a valid code.
	ok, limited := auth.RedeemPairing("192.0.2.10:44444", p.ShortCode)
	if ok || !limited {
		t.Fatalf("expected rate limit after 5 failures, got (%v, %v)", ok, limited)
	}

	// Different IP is not rate-limited.
	ok, limited = auth.RedeemPairing("192.0.2.11:44444", "BAD")
	if ok || limited {
		t.Fatalf("different IP should not be rate-limited: (%v, %v)", ok, limited)
	}

	// After the 60s window slides past, original IP can redeem.
	now = now.Add(RateLimitWindow + time.Second)
	ok, limited = auth.RedeemPairing("192.0.2.10:44445", p.ShortCode)
	if !ok || limited {
		t.Fatalf("expected redemption after rate-limit window expired, got (%v, %v)", ok, limited)
	}
}

func TestSessionCookieSignVerifyTamperExpiryAndRevokeAll(t *testing.T) {
	t.Parallel()

	auth, err := NewAuthManager()
	if err != nil {
		t.Fatalf("NewAuthManager: %v", err)
	}
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	auth.now = func() time.Time { return now }

	cookie, exp, err := auth.IssueSessionCookie("remote")
	if err != nil {
		t.Fatalf("IssueSessionCookie: %v", err)
	}
	if cookie.Name != SessionCookieName || !cookie.HttpOnly || !cookie.Secure || cookie.SameSite != http.SameSiteStrictMode || cookie.Path != "/" {
		t.Fatalf("unexpected cookie attributes: %+v", cookie)
	}
	if !exp.Equal(now.Add(SessionTTL)) {
		t.Fatalf("exp = %v, want %v", exp, now.Add(SessionTTL))
	}
	cleared := auth.ClearSessionCookie()
	if !cleared.HttpOnly || !cleared.Secure || cleared.MaxAge != -1 {
		t.Fatalf("unexpected clear cookie attributes: %+v", cleared)
	}

	// Valid cookie verifies cleanly.
	req := httptest.NewRequest(http.MethodGet, "/api/workspaces", nil)
	req.AddCookie(cookie)
	claims, ok := auth.VerifySession(req)
	if !ok || claims == nil || claims.Via != "remote" {
		t.Fatalf("VerifySession valid cookie = (%+v, %v)", claims, ok)
	}

	// Tampered payload rejected.
	parts := strings.Split(cookie.Value, ".")
	tamperedPayload := base64.RawURLEncoding.EncodeToString([]byte(`{"iat":1,"exp":9999999999,"via":"local"}`))
	reqTampered := httptest.NewRequest(http.MethodGet, "/api/workspaces", nil)
	reqTampered.AddCookie(&http.Cookie{Name: SessionCookieName, Value: tamperedPayload + "." + parts[1]})
	if _, ok := auth.VerifySession(reqTampered); ok {
		t.Fatal("expected tampered payload to be rejected")
	}

	// Tampered signature rejected.
	reqBadSig := httptest.NewRequest(http.MethodGet, "/api/workspaces", nil)
	reqBadSig.AddCookie(&http.Cookie{Name: SessionCookieName, Value: parts[0] + ".AAAA"})
	if _, ok := auth.VerifySession(reqBadSig); ok {
		t.Fatal("expected tampered signature to be rejected")
	}

	// Expired cookie rejected.
	now = now.Add(SessionTTL + time.Second)
	if _, ok := auth.VerifySession(req); ok {
		t.Fatal("expected expired cookie to be rejected")
	}

	// Reset clock, issue fresh cookie + pairing, then RevokeAll invalidates both
	// and notifies active revocation watchers.
	now = time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	freshCookie, _, err := auth.IssueSessionCookie("local")
	if err != nil {
		t.Fatalf("IssueSessionCookie fresh: %v", err)
	}
	if !freshCookie.Secure {
		t.Fatal("expected local session cookie to have Secure=true")
	}
	pendingPair, err := auth.GeneratePairing("http://localhost:7777")
	if err != nil {
		t.Fatalf("GeneratePairing pending: %v", err)
	}
	revCh := auth.RevocationNotify()
	if err := auth.RevokeAll(); err != nil {
		t.Fatalf("RevokeAll: %v", err)
	}
	select {
	case <-revCh:
	default:
		t.Fatal("expected RevocationNotify channel to be closed on RevokeAll")
	}
	nextRevCh := auth.RevocationNotify()
	select {
	case <-nextRevCh:
		t.Fatal("expected replacement RevocationNotify channel to remain open")
	default:
	}

	reqRevoked := httptest.NewRequest(http.MethodGet, "/api/workspaces", nil)
	reqRevoked.AddCookie(freshCookie)
	if _, ok := auth.VerifySession(reqRevoked); ok {
		t.Fatal("expected session cookie issued before RevokeAll to be invalid")
	}
	if ok, _ := auth.RedeemPairing("127.0.0.1:1234", pendingPair.Token); ok {
		t.Fatal("expected pending pairing code to be cleared by RevokeAll")
	}
}

func TestNormalizeClientIPPreservesPrefixedKeys(t *testing.T) {
	t.Parallel()

	if got := normalizeClientIP("ts:alice@example.com"); got != "ts:alice@example.com" {
		t.Fatalf("normalizeClientIP(ts) = %q", got)
	}
	if got := normalizeClientIP("xff:100.64.0.5"); got != "xff:100.64.0.5" {
		t.Fatalf("normalizeClientIP(xff) = %q", got)
	}
	if got := normalizeClientIP("127.0.0.1:45678"); got != "127.0.0.1" {
		t.Fatalf("normalizeClientIP(host:port) = %q", got)
	}
}
