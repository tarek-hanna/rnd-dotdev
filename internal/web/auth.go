package web

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	// SessionCookieName is the HMAC-signed stateless session cookie name.
	SessionCookieName = "dotdev_session"
	// SessionTTL is the lifetime of a paired browser session.
	SessionTTL = 12 * time.Hour
	// PairingTTL is the lifetime of an ephemeral pairing token and short code.
	PairingTTL = 5 * time.Minute
	// RateLimitMaxAttempts is the maximum failed pairing attempts per IP per window.
	RateLimitMaxAttempts = 5
	// RateLimitWindow is the sliding window duration for pairing rate limiting.
	RateLimitWindow = 60 * time.Second

	crockfordAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
)

// PairingCode represents a newly generated single-use pairing credential.
type PairingCode struct {
	Token     string    `json:"-"`
	ShortCode string    `json:"code"`
	URL       string    `json:"url"`
	ExpiresAt time.Time `json:"expiresAt"`
	SVG       string    `json:"svg"`
}

// SessionClaims represents the verified payload stored inside dotdev_session.
type SessionClaims struct {
	IssuedAt  int64  `json:"iat"`
	ExpiresAt int64  `json:"exp"`
	Via       string `json:"via"`
}

type pairingRecord struct {
	token         string
	shortCodeNorm string
	expiresAt     time.Time
}

// AuthManager manages stateless HMAC-SHA256 session cookies and in-memory
// single-use pairing credentials with sliding-window IP rate limiting.
type AuthManager struct {
	mu           sync.RWMutex
	signingKey   []byte
	pairings     []pairingRecord
	failures     map[string][]time.Time
	revocationCh chan struct{}
	now          func() time.Time
}

// NewAuthManager creates an AuthManager with a fresh 32-byte random HMAC key.
func NewAuthManager() (*AuthManager, error) {
	key, err := randomBytes(32)
	if err != nil {
		return nil, fmt.Errorf("generate signing key: %w", err)
	}
	return &AuthManager{
		signingKey:   key,
		failures:     make(map[string][]time.Time),
		revocationCh: make(chan struct{}),
		now:          time.Now,
	}, nil
}

// RevocationNotify returns a channel that is closed the next time RevokeAll is called.
func (a *AuthManager) RevocationNotify() <-chan struct{} {
	a.mu.RLock()
	ch := a.revocationCh
	a.mu.RUnlock()
	return ch
}

// GeneratePairing creates a fresh single-use pairing token, 8-character
// Crockford Base32 short code (XXXX-XXXX), login URL with fragment token,
// and inline SVG QR code.
func (a *AuthManager) GeneratePairing(baseURL string) (PairingCode, error) {
	tokenBytes, err := randomBytes(32)
	if err != nil {
		return PairingCode{}, fmt.Errorf("generate pairing token: %w", err)
	}
	token := base64.RawURLEncoding.EncodeToString(tokenBytes)

	shortNorm, err := generateCrockfordShortCode()
	if err != nil {
		return PairingCode{}, fmt.Errorf("generate short code: %w", err)
	}
	shortFormatted := shortNorm[:4] + "-" + shortNorm[4:]

	cleanBase := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	pairURL := cleanBase + "/login#code=" + token

	svg, err := RenderSVGQR(pairURL)
	if err != nil {
		return PairingCode{}, fmt.Errorf("render pairing QR SVG: %w", err)
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	now := a.now().UTC()
	a.pruneExpiredLocked(now)

	expiresAt := now.Add(PairingTTL)
	a.pairings = append(a.pairings, pairingRecord{
		token:         token,
		shortCodeNorm: shortNorm,
		expiresAt:     expiresAt,
	})

	return PairingCode{
		Token:     token,
		ShortCode: shortFormatted,
		URL:       pairURL,
		ExpiresAt: expiresAt,
		SVG:       svg,
	}, nil
}

// RedeemPairing verifies rawCode against active non-expired pairing tokens and
// short codes using constant-time comparison. Valid codes are consumed on first
// use. Returns (ok, rateLimited).
func (a *AuthManager) RedeemPairing(clientIP, rawCode string) (ok bool, rateLimited bool) {
	ip := normalizeClientIP(clientIP)

	a.mu.Lock()
	defer a.mu.Unlock()

	now := a.now().UTC()
	a.pruneExpiredLocked(now)
	a.pruneFailuresLocked(ip, now)

	if len(a.failures[ip]) >= RateLimitMaxAttempts {
		return false, true
	}

	trimmed := strings.TrimSpace(rawCode)
	if trimmed == "" {
		a.failures[ip] = append(a.failures[ip], now)
		return false, false
	}

	normShort := normalizeCrockfordInput(trimmed)
	trimmedBytes := []byte(trimmed)
	normShortBytes := []byte(normShort)

	matchedIdx := -1
	for i, rec := range a.pairings {
		tokenMatch := subtle.ConstantTimeCompare(trimmedBytes, []byte(rec.token)) == 1
		shortMatch := len(normShortBytes) == len(rec.shortCodeNorm) &&
			subtle.ConstantTimeCompare(normShortBytes, []byte(rec.shortCodeNorm)) == 1
		if (tokenMatch || shortMatch) && matchedIdx == -1 {
			matchedIdx = i
		}
	}

	if matchedIdx >= 0 {
		a.pairings = append(a.pairings[:matchedIdx], a.pairings[matchedIdx+1:]...)
		delete(a.failures, ip)
		return true, false
	}

	a.failures[ip] = append(a.failures[ip], now)
	return false, false
}

// IssueSessionCookie signs a new stateless session cookie with a 12-hour TTL.
// Secure is always true (modern browsers treat http://localhost as a Secure Context).
func (a *AuthManager) IssueSessionCookie(via string) (*http.Cookie, time.Time, error) {
	if via != "remote" {
		via = "local"
	}

	a.mu.RLock()
	keyCopy := make([]byte, len(a.signingKey))
	copy(keyCopy, a.signingKey)
	now := a.now().UTC()
	a.mu.RUnlock()

	exp := now.Add(SessionTTL)
	claims := SessionClaims{
		IssuedAt:  now.Unix(),
		ExpiresAt: exp.Unix(),
		Via:       via,
	}
	rawJSON, err := json.Marshal(claims)
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("marshal session claims: %w", err)
	}

	payload := base64.RawURLEncoding.EncodeToString(rawJSON)
	sig := computeHMAC(keyCopy, payload)
	sigB64 := base64.RawURLEncoding.EncodeToString(sig)

	cookie := &http.Cookie{
		Name:     SessionCookieName,
		Value:    payload + "." + sigB64,
		Path:     "/",
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteStrictMode,
		Expires:  exp,
		MaxAge:   int(SessionTTL.Seconds()),
	}
	return cookie, exp, nil
}

// ClearSessionCookie returns an expired cookie that clears dotdev_session.
func (a *AuthManager) ClearSessionCookie() *http.Cookie {
	return &http.Cookie{
		Name:     SessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteStrictMode,
		Expires:  time.Unix(0, 0).UTC(),
		MaxAge:   -1,
	}
}

// VerifySession validates the dotdev_session cookie signature, current signing
// key, and expiration timestamp.
func (a *AuthManager) VerifySession(r *http.Request) (*SessionClaims, bool) {
	if r == nil {
		return nil, false
	}
	cookie, err := r.Cookie(SessionCookieName)
	if err != nil || cookie == nil || strings.TrimSpace(cookie.Value) == "" {
		return nil, false
	}

	parts := strings.Split(cookie.Value, ".")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return nil, false
	}
	payload, sigB64 := parts[0], parts[1]

	gotSig, err := base64.RawURLEncoding.DecodeString(sigB64)
	if err != nil {
		return nil, false
	}

	a.mu.RLock()
	expectedSig := computeHMAC(a.signingKey, payload)
	now := a.now().UTC().Unix()
	a.mu.RUnlock()

	if subtle.ConstantTimeCompare(gotSig, expectedSig) != 1 {
		return nil, false
	}

	rawJSON, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return nil, false
	}

	var claims SessionClaims
	if err := json.Unmarshal(rawJSON, &claims); err != nil {
		return nil, false
	}
	if claims.ExpiresAt <= now || claims.IssuedAt > now+60 {
		return nil, false
	}
	if claims.Via != "local" && claims.Via != "remote" {
		return nil, false
	}
	return &claims, true
}

// RevokeAll rotates the in-memory 32-byte signing key (immediately invalidating
// all issued session cookies), notifies active revocation watchers, and clears
// all pending pairing codes.
func (a *AuthManager) RevokeAll() error {
	newKey, err := randomBytes(32)
	if err != nil {
		return fmt.Errorf("rotate signing key: %w", err)
	}
	a.mu.Lock()
	a.signingKey = newKey
	a.pairings = nil
	close(a.revocationCh)
	a.revocationCh = make(chan struct{})
	a.mu.Unlock()
	return nil
}

func (a *AuthManager) pruneExpiredLocked(now time.Time) {
	if len(a.pairings) == 0 {
		return
	}
	kept := a.pairings[:0]
	for _, rec := range a.pairings {
		if now.Before(rec.expiresAt) {
			kept = append(kept, rec)
		}
	}
	a.pairings = kept
}

func (a *AuthManager) pruneFailuresLocked(ip string, now time.Time) {
	entries := a.failures[ip]
	if len(entries) == 0 {
		return
	}
	cutoff := now.Add(-RateLimitWindow)
	kept := entries[:0]
	for _, ts := range entries {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	if len(kept) == 0 {
		delete(a.failures, ip)
		return
	}
	a.failures[ip] = kept
}

func computeHMAC(key []byte, payload string) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(payload))
	return mac.Sum(nil)
}

func randomBytes(n int) ([]byte, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	return b, nil
}

// generateCrockfordShortCode produces 8 uniform Crockford Base32 characters
// (40 bits of cryptographic entropy).
func generateCrockfordShortCode() (string, error) {
	raw, err := randomBytes(5)
	if err != nil {
		return "", err
	}
	var bits uint64
	for _, b := range raw {
		bits = (bits << 8) | uint64(b)
	}
	out := make([]byte, 8)
	for i := 7; i >= 0; i-- {
		out[i] = crockfordAlphabet[bits&0x1f]
		bits >>= 5
	}
	return string(out), nil
}

func normalizeCrockfordInput(raw string) string {
	var b strings.Builder
	b.Grow(len(raw))
	for _, r := range strings.ToUpper(raw) {
		switch r {
		case '-', ' ', '\t':
			continue
		case 'O':
			b.WriteByte('0')
		case 'I', 'L':
			b.WriteByte('1')
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func normalizeClientIP(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "unknown"
	}
	if strings.HasPrefix(s, "ts:") || strings.HasPrefix(s, "xff:") {
		return s
	}
	if host, _, err := net.SplitHostPort(s); err == nil && host != "" {
		return host
	}
	return s
}
