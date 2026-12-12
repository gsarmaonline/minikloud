package server

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"minikloud/internal/deploy"
	"minikloud/internal/store"
)

type dataResponse struct {
	deploy.DataView
	// Error says why the service could not be read, for a service that is
	// not running yet or refused the read.
	Error string `json:"error,omitempty"`
}

// browseData reads what one database, cache or bucket of an app holds. It
// never writes.
func (s *Server) browseData(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	app, err := s.store.App(r.Context(), id)
	if s.appErr(w, "browse data", err) {
		return
	}
	if app.DeployedAt == nil && app.Status == store.AppDraft {
		writeJSON(w, http.StatusOK, dataResponse{Error: "The app has not been deployed yet."})
		return
	}
	q := r.URL.Query()
	offset, _ := strconv.Atoi(q.Get("offset"))
	limit, _ := strconv.Atoi(q.Get("limit"))
	query := deploy.BrowseQuery{Table: q.Get("table"), Offset: offset, Limit: limit, Match: q.Get("match"),
		Cursor: q.Get("cursor"), Key: q.Get("key"), Prefix: q.Get("prefix")}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	view, err := s.deploy.Browse(ctx, app, r.PathValue("name"), query)
	if deploy.IsBrowseError(err) {
		writeJSON(w, http.StatusOK, dataResponse{Error: err.Error()})
		return
	}
	if s.appErr(w, "browse data", err) {
		return
	}
	writeJSON(w, http.StatusOK, dataResponse{DataView: view})
}
