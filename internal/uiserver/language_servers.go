package uiserver

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/baum-ai/baum/internal/codeintel"
)

func (a LocalAPI) getLanguageServers(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if a.CodeIntel == nil {
		writeJSON(w, codeintel.ServersResponse{Available: false, Servers: []codeintel.ServerInfo{}})
		return
	}
	writeJSON(w, a.CodeIntel.Servers())
}

func (a LocalAPI) installLanguageServer(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if a.CodeIntel == nil {
		http.Error(w, "code intelligence is not available", http.StatusServiceUnavailable)
		return
	}
	if err := a.CodeIntel.InstallServer(r.PathValue("id")); err != nil {
		switch {
		case errors.Is(err, codeintel.ErrUnknownServer):
			http.Error(w, "unknown language server", http.StatusNotFound)
		case errors.Is(err, codeintel.ErrInstallUnsupported):
			http.Error(w, err.Error(), http.StatusBadRequest)
		default:
			http.Error(w, "could not install language server", http.StatusInternalServerError)
		}
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(a.CodeIntel.Servers())
}

func (a LocalAPI) removeLanguageServer(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if a.CodeIntel == nil {
		http.Error(w, "code intelligence is not available", http.StatusServiceUnavailable)
		return
	}
	if err := a.CodeIntel.RemoveServer(r.PathValue("id")); err != nil {
		switch {
		case errors.Is(err, codeintel.ErrUnknownServer):
			http.Error(w, "unknown language server", http.StatusNotFound)
		case errors.Is(err, codeintel.ErrServerInstalling):
			http.Error(w, "language server is currently installing", http.StatusConflict)
		case errors.Is(err, codeintel.ErrInstallUnsupported):
			http.Error(w, err.Error(), http.StatusBadRequest)
		default:
			http.Error(w, "could not remove language server", http.StatusInternalServerError)
		}
		return
	}
	writeJSON(w, a.CodeIntel.Servers())
}
