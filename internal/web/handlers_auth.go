package web

import (
	"net"
	"net/http"
	"strings"
	"time"
)

func (s *Server) handleAuthMe(w http.ResponseWriter, r *http.Request) {
	resp := AuthMeResponse{
		Authenticated: false,
		ReadOnly:      s.readOnly,
		RemoteURL:     s.remoteURL,
		HostCapabilities: HostCapabilities{
			Editors: s.editorsAvailable,
		},
	}

	if claims, ok := s.auth.VerifySession(r); ok {
		exp := time.Unix(claims.ExpiresAt, 0).UTC()
		resp.Authenticated = true
		resp.Via = claims.Via
		resp.ExpiresAt = &exp
		resp.TailscaleUser = s.tailscaleUserFromRequest(r, claims.Via)
	}

	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleAuthPair(w http.ResponseWriter, r *http.Request) {
	var req PairRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	ok, rateLimited := s.auth.RedeemPairing(s.pairingClientKey(r), req.Code)
	if rateLimited {
		writeJSONError(w, http.StatusTooManyRequests, "too many failed pairing attempts; try again in a minute")
		return
	}
	if !ok {
		writeJSONError(w, http.StatusUnauthorized, "invalid or expired pairing code")
		return
	}

	via := s.detectRequestVia(r)
	device := ParseDeviceLabel(r.UserAgent())
	tsUser := s.tailscaleUserFromRequest(r, via)
	cookie, rec, err := s.auth.IssueSessionCookie(via, device, tsUser)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to issue session cookie")
		return
	}
	http.SetCookie(w, cookie)

	writeJSON(w, http.StatusOK, PairResponse{
		Authenticated: true,
		Via:           via,
		ExpiresAt:     rec.ExpiresAt,
	})
}

func (s *Server) handleAuthLogout(w http.ResponseWriter, r *http.Request) {
	if claims := sessionClaimsFromContext(r.Context()); claims != nil && claims.SessionID != "" {
		if _, err := s.auth.RevokeSession(claims.SessionID); err != nil {
			writeJSONError(w, http.StatusInternalServerError, "failed to revoke session")
			return
		}
	}
	http.SetCookie(w, s.auth.ClearSessionCookie())
	writeJSON(w, http.StatusOK, ActionResult{
		Status:  "ok",
		Message: "signed out",
	})
}

func (s *Server) handleAuthSessions(w http.ResponseWriter, r *http.Request) {
	currentSID := ""
	if claims := sessionClaimsFromContext(r.Context()); claims != nil {
		currentSID = claims.SessionID
	}
	writeJSON(w, http.StatusOK, SessionsResponse{
		Sessions: s.auth.ListSessions(currentSID),
	})
}

func (s *Server) handleAuthRevokeSession(w http.ResponseWriter, r *http.Request) {
	targetID := strings.TrimSpace(r.PathValue("id"))
	if targetID == "" {
		writeJSONError(w, http.StatusBadRequest, "session id is required")
		return
	}

	found, err := s.auth.RevokeSession(targetID)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to revoke session")
		return
	}
	if !found {
		writeJSONError(w, http.StatusNotFound, "session not found")
		return
	}

	currentRevoked := false
	if claims := sessionClaimsFromContext(r.Context()); claims != nil && claims.SessionID == targetID {
		currentRevoked = true
		http.SetCookie(w, s.auth.ClearSessionCookie())
	}

	writeJSON(w, http.StatusOK, RevokeSessionResponse{
		Status:         "ok",
		Message:        "session revoked",
		CurrentRevoked: currentRevoked,
	})
}

func (s *Server) handleAuthPairCode(w http.ResponseWriter, r *http.Request) {
	pair, err := s.auth.GeneratePairing(s.pairBaseURL(r))
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to generate pairing code")
		return
	}
	writeJSON(w, http.StatusOK, PairCodeResponse{
		Code:      pair.ShortCode,
		URL:       pair.URL,
		ExpiresAt: pair.ExpiresAt,
		SVG:       pair.SVG,
	})
}

func (s *Server) handleAuthRevokeAll(w http.ResponseWriter, r *http.Request) {
	if err := s.auth.RevokeAll(); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to revoke sessions")
		return
	}
	if newPairing, err := s.auth.GeneratePairing(s.pairBaseURL(r)); err == nil && s.onRevoke != nil {
		s.onRevoke(newPairing)
	}
	http.SetCookie(w, s.auth.ClearSessionCookie())
	writeJSON(w, http.StatusOK, ActionResult{
		Status:  "ok",
		Message: "all sessions revoked",
	})
}

// pairingClientKey derives the rate-limiting key for POST /api/auth/pair.
// When --remote is enabled and the request arrives from the local reverse proxy
// (loopback RemoteAddr), trusted Tailscale / X-Forwarded-For metadata is used
// so independent remote clients do not share a single 127.0.0.1 bucket.
// Direct local requests without --remote always ignore proxy headers.
func (s *Server) pairingClientKey(r *http.Request) string {
	if r == nil {
		return "unknown"
	}
	if s.remoteURL != "" && isLoopbackRemoteAddr(r.RemoteAddr) {
		if tsUser := strings.ToLower(strings.TrimSpace(r.Header.Get("Tailscale-User-Login"))); tsUser != "" {
			return "ts:" + tsUser
		}
		if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
			first := strings.TrimSpace(strings.Split(xff, ",")[0])
			if ip := net.ParseIP(first); ip != nil {
				return "xff:" + ip.String()
			}
		}
	}
	return r.RemoteAddr
}

func isLoopbackRemoteAddr(remoteAddr string) bool {
	host := strings.TrimSpace(remoteAddr)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
