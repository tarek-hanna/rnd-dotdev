package web

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

func (s *Server) handleListPorts(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := ValidateWorkspaceName(name); err != nil {
		writeServiceError(w, err)
		return
	}
	ports, err := s.svc.ListPorts(r.Context(), name)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	if ports == nil {
		ports = []PortItem{}
	}
	writeJSON(w, http.StatusOK, ports)
}

func (s *Server) handleExposePorts(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := ValidateWorkspaceName(name); err != nil {
		writeServiceError(w, err)
		return
	}
	var req ExposePortsRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	ports, err := s.svc.ExposePorts(r.Context(), name, req.Ports)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	if ports == nil {
		ports = []PortItem{}
	}
	writeJSON(w, http.StatusOK, ports)
}

func (s *Server) handleStopPort(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := ValidateWorkspaceName(name); err != nil {
		writeServiceError(w, err)
		return
	}

	rawPort := strings.TrimSpace(r.PathValue("port"))
	if strings.EqualFold(rawPort, "all") {
		if err := s.svc.StopAllPorts(r.Context(), name); err != nil {
			writeServiceError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, ActionResult{
			Status:  "ok",
			Message: fmt.Sprintf("stopped all port forwards for workspace %q", name),
		})
		return
	}

	portNum, err := strconv.Atoi(rawPort)
	if err != nil || portNum < 1 || portNum > 65535 {
		writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("invalid port %q (expected 1-65535 or all)", rawPort))
		return
	}
	if err := s.svc.StopPort(r.Context(), name, portNum); err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ActionResult{
		Status:  "ok",
		Message: fmt.Sprintf("stopped port forward %d for workspace %q", portNum, name),
	})
}
