package web

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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

	cookie, rec, err := auth.IssueSessionCookie("remote", "iPhone · Safari", "alice@example.com")
	if err != nil {
		t.Fatalf("IssueSessionCookie: %v", err)
	}
	if cookie.Name != SessionCookieName || !cookie.HttpOnly || !cookie.Secure || cookie.SameSite != http.SameSiteStrictMode || cookie.Path != "/" {
		t.Fatalf("unexpected cookie attributes: %+v", cookie)
	}
	if !rec.ExpiresAt.Equal(now.Add(SessionTTL)) {
		t.Fatalf("exp = %v, want %v", rec.ExpiresAt, now.Add(SessionTTL))
	}
	if rec.ID == "" || rec.Device != "iPhone · Safari" || rec.TailscaleUser != "alice@example.com" {
		t.Fatalf("unexpected session record: %+v", rec)
	}
	cleared := auth.ClearSessionCookie()
	if !cleared.HttpOnly || !cleared.Secure || cleared.MaxAge != -1 {
		t.Fatalf("unexpected clear cookie attributes: %+v", cleared)
	}

	// Valid cookie verifies cleanly.
	req := httptest.NewRequest(http.MethodGet, "/api/workspaces", nil)
	req.AddCookie(cookie)
	claims, ok := auth.VerifySession(req)
	if !ok || claims == nil || claims.Via != "remote" || claims.SessionID != rec.ID || claims.Device != "iPhone · Safari" {
		t.Fatalf("VerifySession valid cookie = (%+v, %v)", claims, ok)
	}

	// Tampered payload rejected.
	parts := strings.Split(cookie.Value, ".")
	tamperedPayload := base64.RawURLEncoding.EncodeToString([]byte(`{"sid":"fake","iat":1,"exp":9999999999,"via":"local"}`))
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
	// and notifies active global & per-session revocation watchers.
	now = time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	freshCookie, freshRec, err := auth.IssueSessionCookie("local", "macOS · Chrome", "")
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
	sessRevCh := auth.SessionRevocationNotify(freshRec.ID)
	if err := auth.RevokeAll(); err != nil {
		t.Fatalf("RevokeAll: %v", err)
	}
	select {
	case <-revCh:
	default:
		t.Fatal("expected RevocationNotify channel to be closed on RevokeAll")
	}
	select {
	case <-sessRevCh:
	default:
		t.Fatal("expected SessionRevocationNotify channel to be closed on RevokeAll")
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

func TestAuthManagerStorePersistenceAndPermissions(t *testing.T) {
	t.Parallel()

	dir := filepath.Join(t.TempDir(), "openshell")
	storePath := filepath.Join(dir, "sessions.json")

	// First run creates store with 0700 dir and 0600 file.
	auth1, err := NewAuthManagerWithStore(storePath)
	if err != nil {
		t.Fatalf("NewAuthManagerWithStore(1): %v", err)
	}
	dirInfo, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("stat dir: %v", err)
	}
	if perm := dirInfo.Mode().Perm(); perm != 0o700 {
		t.Fatalf("dir perm = %o, want 0700", perm)
	}
	fileInfo, err := os.Stat(storePath)
	if err != nil {
		t.Fatalf("stat sessions.json: %v", err)
	}
	if perm := fileInfo.Mode().Perm(); perm != 0o600 {
		t.Fatalf("sessions.json perm = %o, want 0600", perm)
	}

	// Issue two sessions (Mac local + iPhone remote).
	now := time.Now().UTC().Truncate(time.Second)
	auth1.now = func() time.Time { return now }
	macCookie, macRec, err := auth1.IssueSessionCookie("local", "macOS · Safari", "")
	if err != nil {
		t.Fatalf("IssueSessionCookie mac: %v", err)
	}
	now = now.Add(5 * time.Second)
	iphoneCookie, iphoneRec, err := auth1.IssueSessionCookie("remote", "iPhone · Safari", "alice@example.com")
	if err != nil {
		t.Fatalf("IssueSessionCookie iphone: %v", err)
	}

	// Restart: reload AuthManager from the same sessions.json path.
	auth2, err := NewAuthManagerWithStore(storePath)
	if err != nil {
		t.Fatalf("NewAuthManagerWithStore(2): %v", err)
	}

	// Both cookies issued before restart remain valid after reload!
	reqMac := httptest.NewRequest(http.MethodGet, "/api/workspaces", nil)
	reqMac.AddCookie(macCookie)
	claimsMac, ok := auth2.VerifySession(reqMac)
	if !ok || claimsMac.SessionID != macRec.ID || claimsMac.Device != "macOS · Safari" {
		t.Fatalf("reloaded VerifySession(mac) = (%+v, %v)", claimsMac, ok)
	}

	reqPhone := httptest.NewRequest(http.MethodGet, "/api/workspaces", nil)
	reqPhone.AddCookie(iphoneCookie)
	claimsPhone, ok := auth2.VerifySession(reqPhone)
	if !ok || claimsPhone.SessionID != iphoneRec.ID || claimsPhone.Device != "iPhone · Safari" {
		t.Fatalf("reloaded VerifySession(iphone) = (%+v, %v)", claimsPhone, ok)
	}

	// ListSessions sorts newest-first and marks current accurately.
	sessions := auth2.ListSessions(macRec.ID)
	if len(sessions) != 2 {
		t.Fatalf("ListSessions len = %d, want 2", len(sessions))
	}
	if sessions[0].ID != iphoneRec.ID || sessions[0].Current || sessions[0].TailscaleUser != "alice@example.com" {
		t.Fatalf("unexpected newest session[0]: %+v", sessions[0])
	}
	if sessions[1].ID != macRec.ID || !sessions[1].Current || sessions[1].Via != "local" {
		t.Fatalf("unexpected older session[1]: %+v", sessions[1])
	}

	// Revoke only iPhone, reload again, verify Mac survives while iPhone stays gone.
	found, err := auth2.RevokeSession(iphoneRec.ID)
	if err != nil || !found {
		t.Fatalf("RevokeSession(iphone) = (%v, %v), want (true, nil)", found, err)
	}
	auth3, err := NewAuthManagerWithStore(storePath)
	if err != nil {
		t.Fatalf("NewAuthManagerWithStore(3): %v", err)
	}
	if _, ok := auth3.VerifySession(reqPhone); ok {
		t.Fatal("revoked iPhone session should stay invalid after reload")
	}
	if _, ok := auth3.VerifySession(reqMac); !ok {
		t.Fatal("Mac session should stay valid after revoking iPhone and reloading")
	}

	// Verify 0600 permissions preserved across atomic rewrites.
	fileInfo, err = os.Stat(storePath)
	if err != nil {
		t.Fatalf("stat sessions.json after rewrite: %v", err)
	}
	if perm := fileInfo.Mode().Perm(); perm != 0o600 {
		t.Fatalf("sessions.json perm after rewrite = %o, want 0600", perm)
	}
}

func TestAuthManagerStoreCorruptAndEmptyKeyHandling(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	// Invalid JSON returns error.
	badJSON := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(badJSON, []byte(`{not-json`), 0o600); err != nil {
		t.Fatalf("write bad.json: %v", err)
	}
	if _, err := NewAuthManagerWithStore(badJSON); err == nil {
		t.Fatal("expected error for corrupt JSON sessions file")
	}

	// Wrong signing key length returns error.
	shortKeyPath := filepath.Join(dir, "short-key.json")
	shortKey := base64.RawURLEncoding.EncodeToString([]byte("too-short"))
	if err := os.WriteFile(shortKeyPath, []byte(`{"version":1,"signing_key":"`+shortKey+`","sessions":[]}`), 0o600); err != nil {
		t.Fatalf("write short-key.json: %v", err)
	}
	if _, err := NewAuthManagerWithStore(shortKeyPath); err == nil {
		t.Fatal("expected error for non-32-byte signing_key")
	}

	// Empty signing key regenerates cleanly and persists a valid 32-byte key.
	emptyKeyPath := filepath.Join(dir, "empty-key.json")
	if err := os.WriteFile(emptyKeyPath, []byte(`{"version":1,"signing_key":"","sessions":[]}`), 0o600); err != nil {
		t.Fatalf("write empty-key.json: %v", err)
	}
	auth, err := NewAuthManagerWithStore(emptyKeyPath)
	if err != nil {
		t.Fatalf("NewAuthManagerWithStore(empty key): %v", err)
	}
	if len(auth.signingKey) != 32 {
		t.Fatalf("regenerated key len = %d, want 32", len(auth.signingKey))
	}
}

func TestLastSeenAtPersistThrottling(t *testing.T) {
	t.Parallel()

	storePath := filepath.Join(t.TempDir(), "sessions.json")
	auth, err := NewAuthManagerWithStore(storePath)
	if err != nil {
		t.Fatalf("NewAuthManagerWithStore: %v", err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	auth.now = func() time.Time { return now }

	cookie, rec, err := auth.IssueSessionCookie("local", "macOS · Chrome", "")
	if err != nil {
		t.Fatalf("IssueSessionCookie: %v", err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/workspaces", nil)
	req.AddCookie(cookie)

	// Advance 20 seconds (< 1m): LastSeenAt updates in memory, NOT persisted to disk.
	now = now.Add(20 * time.Second)
	if _, ok := auth.VerifySession(req); !ok {
		t.Fatal("VerifySession(+20s) failed")
	}
	reloadedBefore, err := NewAuthManagerWithStore(storePath)
	if err != nil {
		t.Fatalf("reload before 1m: %v", err)
	}
	if got := reloadedBefore.ListSessions(rec.ID)[0].LastSeenAt; !got.Equal(rec.CreatedAt) {
		t.Fatalf("disk LastSeenAt updated before 1m threshold: got %v, want %v", got, rec.CreatedAt)
	}

	// Advance past 1 minute: LastSeenAt IS persisted to disk.
	now = now.Add(45 * time.Second) // +65s from CreatedAt
	if _, ok := auth.VerifySession(req); !ok {
		t.Fatal("VerifySession(+65s) failed")
	}
	reloadedAfter, err := NewAuthManagerWithStore(storePath)
	if err != nil {
		t.Fatalf("reload after 1m: %v", err)
	}
	if got := reloadedAfter.ListSessions(rec.ID)[0].LastSeenAt; !got.Equal(now) {
		t.Fatalf("disk LastSeenAt after 1m = %v, want %v", got, now)
	}
}

func TestParseDeviceLabel(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		ua   string
		want string
	}{
		{
			name: "iPhone Safari",
			ua:   "Mozilla/5.0 (iPhone; CPU iPhone OS 17_5 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.5 Mobile/15E148 Safari/604.1",
			want: "iPhone · Safari",
		},
		{
			name: "iPhone Chrome",
			ua:   "Mozilla/5.0 (iPhone; CPU iPhone OS 17_5 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) CriOS/125.0.6422.80 Mobile/15E148 Safari/604.1",
			want: "iPhone · Chrome",
		},
		{
			name: "iPad Safari",
			ua:   "Mozilla/5.0 (iPad; CPU OS 17_5 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.5 Mobile/15E148 Safari/604.1",
			want: "iPad · Safari",
		},
		{
			name: "Android Chrome",
			ua:   "Mozilla/5.0 (Linux; Android 14; Pixel 8) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/125.0.0.0 Mobile Safari/537.36",
			want: "Android · Chrome",
		},
		{
			name: "macOS Safari",
			ua:   "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.5 Safari/605.1.15",
			want: "macOS · Safari",
		},
		{
			name: "macOS Chrome",
			ua:   "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/125.0.0.0 Safari/537.36",
			want: "macOS · Chrome",
		},
		{
			name: "macOS Firefox",
			ua:   "Mozilla/5.0 (Macintosh; Intel Mac OS X 10.15; rv:126.0) Gecko/20100101 Firefox/126.0",
			want: "macOS · Firefox",
		},
		{
			name: "Windows Edge",
			ua:   "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/125.0.0.0 Safari/537.36 Edg/125.0.0.0",
			want: "Windows · Edge",
		},
		{
			name: "Linux Chrome",
			ua:   "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/125.0.0.0 Safari/537.36",
			want: "Linux · Chrome",
		},
		{
			name: "Empty UA",
			ua:   "",
			want: "Browser",
		},
		{
			name: "Unknown UA",
			ua:   "curl/8.7.1",
			want: "Browser",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ParseDeviceLabel(tc.ua); got != tc.want {
				t.Fatalf("ParseDeviceLabel(%q) = %q, want %q", tc.ua, got, tc.want)
			}
		})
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
