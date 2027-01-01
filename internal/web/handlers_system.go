package web

import (
	"net/http"

	"dotdev/internal/version"
)

func (s *Server) handleSystemInfo(w http.ResponseWriter, r *http.Request) {
	checks, ok, err := s.svc.Doctor(r.Context())
	if err != nil {
		writeServiceError(w, err)
		return
	}
	if checks == nil {
		checks = []DoctorCheckItem{}
	}
	writeJSON(w, http.StatusOK, SystemInfoResponse{
		Version:      version.Version,
		Commit:       version.Commit,
		BuildDate:    version.BuildDate,
		ReadOnly:     s.readOnly,
		RemoteURL:    s.remoteURL,
		DoctorOK:     ok,
		DoctorChecks: checks,
	})
}

func (s *Server) handleSystemDoctor(w http.ResponseWriter, r *http.Request) {
	checks, ok, err := s.svc.Doctor(r.Context())
	if err != nil {
		writeServiceError(w, err)
		return
	}
	if checks == nil {
		checks = []DoctorCheckItem{}
	}
	writeJSON(w, http.StatusOK, DoctorResponse{
		OK:     ok,
		Checks: checks,
	})
}
