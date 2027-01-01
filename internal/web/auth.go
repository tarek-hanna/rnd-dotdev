package web

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	// SessionCookieName is the HMAC-signed session cookie name.
	SessionCookieName = "dotdev_session"
	// SessionTTL is the lifetime of a paired browser session.
	SessionTTL = 12 * time.Hour
	// PairingTTL is the lifetime of an ephemeral pairing token and short code.
	PairingTTL = 5 * time.Minute
	// RateLimitMaxAttempts is the maximum failed pairing attempts per IP per window.
	RateLimitMaxAttempts = 5
	// RateLimitWindow is the sliding window duration for pairing rate limiting.
	RateLimitWindow = 60 * time.Second

	crockfordAlphabet       = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
	sessionStoreVersion     = 1
	lastSeenPersistInterval = time.Minute
)

// PairingCode represents a newly generated single-use pairing credential.
type PairingCode struct {
	Token     string    `json:"-"`
	ShortCode string    `json:"code"`
	URL       string    `json:"url"`
	ExpiresAt time.Time `json:"expiresAt"`
	SVG       string    `json:"svg"`
}

// ActiveSession is the JSON-safe public view of an active paired device session.
type ActiveSession struct {
	ID            string    `json:"id"`
	Device        string    `json:"device"`
	Via           string    `json:"via"`
	TailscaleUser string    `json:"tailscaleUser,omitempty"`
	CreatedAt     time.Time `json:"createdAt"`
	LastSeenAt    time.Time `json:"lastSeenAt"`
	ExpiresAt     time.Time `json:"expiresAt"`
	Current       bool      `json:"current"`
}

// SessionRecord is the persisted representation of an active session in sessions.json.
type SessionRecord struct {
	ID            string    `json:"id"`
	Device        string    `json:"device"`
	Via           string    `json:"via"`
	TailscaleUser string    `json:"tailscale_user,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
	LastSeenAt    time.Time `json:"last_seen_at"`
	ExpiresAt     time.Time `json:"expires_at"`
}

type sessionStoreFile struct {
	Version    int             `json:"version"`
	SigningKey string          `json:"signing_key"`
	Sessions   []SessionRecord `json:"sessions"`
}

// SessionClaims represents the verified payload stored inside dotdev_session.
type SessionClaims struct {
	SessionID string `json:"sid"`
	IssuedAt  int64  `json:"iat"`
	ExpiresAt int64  `json:"exp"`
	Via       string `json:"via"`
	Device    string `json:"dev,omitempty"`
}

type pairingRecord struct {
	token         string
	shortCodeNorm string
	expiresAt     time.Time
}

// AuthManager manages HMAC-SHA256 session cookies, persistent multi-device
// session tracking, and in-memory single-use pairing credentials with
// sliding-window IP rate limiting.
type AuthManager struct {
	mu              sync.RWMutex
	storePath       string
	signingKey      []byte
	sessions        map[string]SessionRecord
	sessionRevokeCh map[string]chan struct{}
	lastPersisted   map[string]time.Time
	pairings        []pairingRecord
	failures        map[string][]time.Time
	revocationCh    chan struct{}
	now             func() time.Time
}

// NewAuthManager creates a purely in-memory AuthManager with a fresh 32-byte
// random HMAC key (does not read or write disk).
func NewAuthManager() (*AuthManager, error) {
	return NewAuthManagerWithStore("")
}

// NewAuthManagerWithStore creates an AuthManager backed by path (e.g.
// ~/.config/dotdev/openshell/sessions.json). When path is empty, the manager
// operates purely in memory.
func NewAuthManagerWithStore(path string) (*AuthManager, error) {
	cleanPath := strings.TrimSpace(path)
	a := &AuthManager{
		storePath:       cleanPath,
		sessions:        make(map[string]SessionRecord),
		sessionRevokeCh: make(map[string]chan struct{}),
		lastPersisted:   make(map[string]time.Time),
		failures:        make(map[string][]time.Time),
		revocationCh:    make(chan struct{}),
		now:             time.Now,
	}

	if cleanPath == "" {
		key, err := randomBytes(32)
		if err != nil {
			return nil, fmt.Errorf("generate signing key: %w", err)
		}
		a.signingKey = key
		return a, nil
	}

	data, err := os.ReadFile(cleanPath)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("read sessions store %s: %w", cleanPath, err)
		}
		key, keyErr := randomBytes(32)
		if keyErr != nil {
			return nil, fmt.Errorf("generate signing key: %w", keyErr)
		}
		a.signingKey = key
		if saveErr := a.persistLocked(); saveErr != nil {
			return nil, saveErr
		}
		return a, nil
	}

	var stored sessionStoreFile
	if err := json.Unmarshal(data, &stored); err != nil {
		return nil, fmt.Errorf("parse sessions store %s: %w", cleanPath, err)
	}

	needsPersist := false
	rawKey := strings.TrimSpace(stored.SigningKey)
	if rawKey == "" {
		key, keyErr := randomBytes(32)
		if keyErr != nil {
			return nil, fmt.Errorf("generate signing key: %w", keyErr)
		}
		a.signingKey = key
		needsPersist = true
	} else {
		key, decErr := base64.RawURLEncoding.DecodeString(rawKey)
		if decErr != nil {
			return nil, fmt.Errorf("decode signing key in %s: %w", cleanPath, decErr)
		}
		if len(key) != 32 {
			return nil, fmt.Errorf("invalid signing key size in %s: got %d bytes, want 32", cleanPath, len(key))
		}
		a.signingKey = key

		now := a.now().UTC()
		for _, rec := range stored.Sessions {
			if strings.TrimSpace(rec.ID) == "" || !now.Before(rec.ExpiresAt) {
				needsPersist = true
				continue
			}
			if rec.Via != "remote" {
				rec.Via = "local"
			}
			if strings.TrimSpace(rec.Device) == "" {
				rec.Device = "Browser"
			}
			if rec.LastSeenAt.IsZero() {
				rec.LastSeenAt = rec.CreatedAt
			}
			a.sessions[rec.ID] = rec
			a.sessionRevokeCh[rec.ID] = make(chan struct{})
			a.lastPersisted[rec.ID] = rec.LastSeenAt
		}
	}

	if needsPersist {
		if saveErr := a.persistLocked(); saveErr != nil {
			return nil, saveErr
		}
	}

	return a, nil
}

// ParseDeviceLabel converts a raw User-Agent header into a clean, short
// human-readable device label (e.g. "iPhone · Safari", "macOS · Chrome").
func ParseDeviceLabel(userAgent string) string {
	ua := strings.TrimSpace(userAgent)
	if ua == "" {
		return "Browser"
	}
	lower := strings.ToLower(ua)

	var osLabel string
	switch {
	case strings.Contains(lower, "iphone") || strings.Contains(lower, "ipod"):
		osLabel = "iPhone"
	case strings.Contains(lower, "ipad"):
		osLabel = "iPad"
	case strings.Contains(lower, "android"):
		osLabel = "Android"
	case strings.Contains(lower, "macintosh") || strings.Contains(lower, "mac os x") || strings.Contains(lower, "macos"):
		osLabel = "macOS"
	case strings.Contains(lower, "windows"):
		osLabel = "Windows"
	case strings.Contains(lower, "cros"):
		osLabel = "ChromeOS"
	case strings.Contains(lower, "linux") || strings.Contains(lower, "x11"):
		osLabel = "Linux"
	}

	var browserLabel string
	switch {
	case strings.Contains(lower, "edg/") || strings.Contains(lower, "edga/") || strings.Contains(lower, "edgios/") || strings.Contains(lower, "edge/"):
		browserLabel = "Edge"
	case strings.Contains(lower, "opr/") || strings.Contains(lower, "opera"):
		browserLabel = "Opera"
	case strings.Contains(lower, "firefox/") || strings.Contains(lower, "fxios/"):
		browserLabel = "Firefox"
	case strings.Contains(lower, "chrome/") || strings.Contains(lower, "crios/") || strings.Contains(lower, "chromium/"):
		browserLabel = "Chrome"
	case strings.Contains(lower, "safari/"):
		browserLabel = "Safari"
	}

	switch {
	case osLabel != "" && browserLabel != "":
		return osLabel + " · " + browserLabel
	case osLabel != "":
		return osLabel
	case browserLabel != "":
		return browserLabel
	default:
		return "Browser"
	}
}

// RevocationNotify returns a channel that is closed the next time RevokeAll is called.
func (a *AuthManager) RevocationNotify() <-chan struct{} {
	a.mu.RLock()
	ch := a.revocationCh
	a.mu.RUnlock()
	return ch
}

// SessionRevocationNotify returns a channel that closes when EITHER the given
// session ID is revoked OR RevokeAll() runs. If sid is not currently active,
// an already-closed channel is returned.
func (a *AuthManager) SessionRevocationNotify(sid string) <-chan struct{} {
	a.mu.RLock()
	ch, ok := a.sessionRevokeCh[sid]
	a.mu.RUnlock()
	if !ok {
		closed := make(chan struct{})
		close(closed)
		return closed
	}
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

// IssueSessionCookie signs a new tracked session cookie with a 12-hour TTL,
// stores the SessionRecord, and persists sessions.json when configured.
// Secure is always true (modern browsers treat http://localhost as a Secure Context).
func (a *AuthManager) IssueSessionCookie(via, device, tailscaleUser string) (*http.Cookie, SessionRecord, error) {
	if via != "remote" {
		via = "local"
	}
	device = strings.TrimSpace(device)
	if device == "" {
		device = "Browser"
	}
	tailscaleUser = strings.TrimSpace(tailscaleUser)

	sidBytes, err := randomBytes(16)
	if err != nil {
		return nil, SessionRecord{}, fmt.Errorf("generate session id: %w", err)
	}
	sid := hex.EncodeToString(sidBytes)

	a.mu.Lock()
	defer a.mu.Unlock()

	now := a.now().UTC()
	exp := now.Add(SessionTTL)
	a.pruneExpiredSessionsLocked(now)

	rec := SessionRecord{
		ID:            sid,
		Device:        device,
		Via:           via,
		TailscaleUser: tailscaleUser,
		CreatedAt:     now,
		LastSeenAt:    now,
		ExpiresAt:     exp,
	}

	claims := SessionClaims{
		SessionID: sid,
		IssuedAt:  now.Unix(),
		ExpiresAt: exp.Unix(),
		Via:       via,
		Device:    device,
	}
	rawJSON, err := json.Marshal(claims)
	if err != nil {
		return nil, SessionRecord{}, fmt.Errorf("marshal session claims: %w", err)
	}

	payload := base64.RawURLEncoding.EncodeToString(rawJSON)
	sig := computeHMAC(a.signingKey, payload)
	sigB64 := base64.RawURLEncoding.EncodeToString(sig)

	a.sessions[sid] = rec
	a.sessionRevokeCh[sid] = make(chan struct{})
	a.lastPersisted[sid] = now

	if err := a.persistLocked(); err != nil {
		delete(a.sessions, sid)
		delete(a.sessionRevokeCh, sid)
		delete(a.lastPersisted, sid)
		return nil, SessionRecord{}, err
	}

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
	return cookie, rec, nil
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
// key, expiration timestamp, and server-side active session membership.
// Updates LastSeenAt (persisting to disk at most once per minute per session).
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
	now := a.now().UTC()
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
	nowUnix := now.Unix()
	if strings.TrimSpace(claims.SessionID) == "" {
		return nil, false
	}
	if claims.ExpiresAt <= nowUnix || claims.IssuedAt > nowUnix+60 {
		return nil, false
	}
	if claims.Via != "local" && claims.Via != "remote" {
		return nil, false
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	now = a.now().UTC()
	rec, exists := a.sessions[claims.SessionID]
	if !exists || !now.Before(rec.ExpiresAt) {
		if exists {
			a.deleteSessionLocked(claims.SessionID)
			_ = a.persistLocked()
		}
		return nil, false
	}

	if claims.Device == "" {
		claims.Device = rec.Device
	}

	if now.After(rec.LastSeenAt) {
		rec.LastSeenAt = now
		a.sessions[claims.SessionID] = rec
		if lastPersisted, ok := a.lastPersisted[claims.SessionID]; !ok || now.Sub(lastPersisted) >= lastSeenPersistInterval {
			a.lastPersisted[claims.SessionID] = now
			_ = a.persistLocked()
		}
	}

	return &claims, true
}

// ListSessions prunes expired sessions and returns all active sessions sorted
// newest-first by CreatedAt, marking the session matching currentSID.
func (a *AuthManager) ListSessions(currentSID string) []ActiveSession {
	a.mu.Lock()
	defer a.mu.Unlock()

	now := a.now().UTC()
	if a.pruneExpiredSessionsLocked(now) {
		_ = a.persistLocked()
	}

	out := make([]ActiveSession, 0, len(a.sessions))
	for _, rec := range a.sessions {
		out = append(out, ActiveSession{
			ID:            rec.ID,
			Device:        rec.Device,
			Via:           rec.Via,
			TailscaleUser: rec.TailscaleUser,
			CreatedAt:     rec.CreatedAt,
			LastSeenAt:    rec.LastSeenAt,
			ExpiresAt:     rec.ExpiresAt,
			Current:       currentSID != "" && rec.ID == currentSID,
		})
	}

	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// RevokeSession removes sid from the active session table, closes its
// per-session revocation channel (immediately cancelling active SSE streams
// for that device), and persists sessions.json when configured.
func (a *AuthManager) RevokeSession(sid string) (bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	now := a.now().UTC()
	a.pruneExpiredSessionsLocked(now)

	if _, exists := a.sessions[sid]; !exists {
		return false, nil
	}

	a.deleteSessionLocked(sid)
	if err := a.persistLocked(); err != nil {
		return true, err
	}
	return true, nil
}

// RevokeAll rotates the 32-byte signing key (immediately invalidating all
// issued session cookies), clears all tracked sessions, closes global and
// per-session revocation channels, clears pending pairing codes, and persists
// sessions.json atomically when configured.
func (a *AuthManager) RevokeAll() error {
	newKey, err := randomBytes(32)
	if err != nil {
		return fmt.Errorf("rotate signing key: %w", err)
	}
	a.mu.Lock()
	defer a.mu.Unlock()

	a.signingKey = newKey
	a.pairings = nil
	a.sessions = make(map[string]SessionRecord)
	a.lastPersisted = make(map[string]time.Time)

	for sid, ch := range a.sessionRevokeCh {
		close(ch)
		delete(a.sessionRevokeCh, sid)
	}
	close(a.revocationCh)
	a.revocationCh = make(chan struct{})

	return a.persistLocked()
}

func (a *AuthManager) deleteSessionLocked(sid string) {
	delete(a.sessions, sid)
	delete(a.lastPersisted, sid)
	if ch, ok := a.sessionRevokeCh[sid]; ok {
		close(ch)
		delete(a.sessionRevokeCh, sid)
	}
}

func (a *AuthManager) pruneExpiredSessionsLocked(now time.Time) bool {
	pruned := false
	for sid, rec := range a.sessions {
		if !now.Before(rec.ExpiresAt) {
			a.deleteSessionLocked(sid)
			pruned = true
		}
	}
	return pruned
}

func (a *AuthManager) persistLocked() error {
	if a.storePath == "" {
		return nil
	}

	dir := filepath.Dir(a.storePath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create sessions directory %s: %w", dir, err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return fmt.Errorf("chmod sessions directory %s: %w", dir, err)
	}

	records := make([]SessionRecord, 0, len(a.sessions))
	for _, rec := range a.sessions {
		records = append(records, rec)
	}
	sort.Slice(records, func(i, j int) bool {
		if !records[i].CreatedAt.Equal(records[j].CreatedAt) {
			return records[i].CreatedAt.After(records[j].CreatedAt)
		}
		return records[i].ID < records[j].ID
	})

	payload := sessionStoreFile{
		Version:    sessionStoreVersion,
		SigningKey: base64.RawURLEncoding.EncodeToString(a.signingKey),
		Sessions:   records,
	}
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal sessions store: %w", err)
	}
	data = append(data, '\n')
	return writeFileAtomic(a.storePath, data, 0o600)
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+"-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp file for %s: %w", path, err)
	}
	tmpName := tmp.Name()
	defer func() {
		if tmpName != "" {
			_ = os.Remove(tmpName)
		}
	}()

	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temp file for %s: %w", path, err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp file for %s: %w", path, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp file for %s: %w", path, err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("rename temp file to %s: %w", path, err)
	}
	tmpName = ""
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
