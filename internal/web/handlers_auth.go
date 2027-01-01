package web

import (
	"net/http"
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

	ok, rateLimited := s.auth.RedeemPairing(r.RemoteAddr, req.Code)
	if rateLimited {
		writeJSONError(w, http.StatusTooManyRequests, "too many failed pairing attempts; try again in a minute")
		return
	}
	if !ok {
		writeJSONError(w, http.StatusUnauthorized, "invalid or expired pairing code")
		return
	}

	via := s.detectRequestVia(r)
	cookie, exp, err := s.auth.IssueSessionCookie(via, s.shouldSetSecureCookie(r))
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to issue session cookie")
		return
	}
	http.SetCookie(w, cookie)

	writeJSON(w, http.StatusOK, PairResponse{
		Authenticated: true,
		Via:           via,
		ExpiresAt:     exp,
	})
}

func (s *Server) handleAuthLogout(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, s.auth.ClearSessionCookie(s.shouldSetSecureCookie(r)))
	writeJSON(w, http.StatusOK, ActionResult{
		Status:  "ok",
		Message: "signed out",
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
	http.SetCookie(w, s.auth.ClearSessionCookie(s.shouldSetSecureCookie(r)))
	writeJSON(w, http.StatusOK, ActionResult{
		Status:  "ok",
		Message: "all sessions revoked",
	})
}
