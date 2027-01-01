package web

import (
	"net/http"
	"time"
)

func (s *Server) handleGetProfile(w http.ResponseWriter, r *http.Request) {
	profile, err := s.svc.GetProfile(r.Context())
	if err != nil {
		writeServiceError(w, err)
		return
	}
	s.populateProfileSession(r, profile)
	writeJSON(w, http.StatusOK, profile)
}

func (s *Server) handleUpdateGitIdentity(w http.ResponseWriter, r *http.Request) {
	var req UpdateGitIdentityRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	profile, err := s.svc.UpdateGitIdentity(r.Context(), req.Username, req.Email)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	s.populateProfileSession(r, profile)
	writeJSON(w, http.StatusOK, profile)
}

func (s *Server) populateProfileSession(r *http.Request, profile *ProfileResponse) {
	if profile == nil {
		return
	}
	claims := sessionClaimsFromContext(r.Context())
	if claims == nil {
		profile.Sessions = []ActiveSession{}
		return
	}
	exp := time.Unix(claims.ExpiresAt, 0).UTC()
	profile.Session = SessionInfo{
		SessionID:     claims.SessionID,
		Device:        claims.Device,
		Via:           claims.Via,
		ExpiresAt:     &exp,
		TailscaleUser: s.tailscaleUserFromRequest(r, claims.Via),
	}
	profile.Sessions = s.auth.ListSessions(claims.SessionID)
}
