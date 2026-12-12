package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"minikloud/internal/secretstore"
)

type secretStoreView struct {
	secretstore.Config
	// Error is why the chosen store cannot be used right now.
	Error string `json:"error,omitempty"`
}

func (s *Server) secretStoreView(ctx context.Context) (secretStoreView, error) {
	c, err := s.secretstore.Config(ctx)
	if err != nil {
		return secretStoreView{}, err
	}
	v := secretStoreView{Config: c}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if b, err := s.secretstore.Backend(ctx); err != nil {
		v.Error = err.Error()
	} else if err := b.Check(ctx); err != nil {
		v.Error = err.Error()
	}
	return v, nil
}

func (s *Server) getSecretStore(w http.ResponseWriter, r *http.Request) {
	v, err := s.secretStoreView(r.Context())
	if err != nil {
		s.internalError(w, "secret store", err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

// setSecretStore chooses where secrets are kept, after trying it. Secrets
// already in the old store are not copied: they stay where they are.
func (s *Server) setSecretStore(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Kind    string `json:"kind"`
		Address string `json:"address"`
		Mount   string `json:"mount"`
		Token   string `json:"token"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.Kind != secretstore.Builtin && req.Kind != secretstore.OpenBao {
		writeError(w, http.StatusBadRequest, "the secret store must be builtin or openbao")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	if err := s.secretstore.Save(ctx, req.Kind, strings.TrimSpace(req.Address), strings.TrimSpace(req.Mount), strings.TrimSpace(req.Token)); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.getSecretStore(w, r)
}

type secretsView struct {
	Kind    string   `json:"kind"`
	Secrets []string `json:"secrets"`
	Error   string   `json:"error,omitempty"`
}

// listSecrets returns the names of the secrets. Values are never returned.
func (s *Server) listSecrets(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	b, err := s.secretstore.Backend(ctx)
	if err != nil {
		writeJSON(w, http.StatusOK, secretsView{Secrets: []string{}, Error: err.Error()})
		return
	}
	out := secretsView{Kind: b.Kind(), Secrets: []string{}}
	if names, err := b.List(ctx); err != nil {
		out.Error = err.Error()
	} else if names != nil {
		out.Secrets = names
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) putSecret(w http.ResponseWriter, r *http.Request) {
	path := r.PathValue("path")
	if !secretstore.ValidPath(path) {
		writeError(w, http.StatusBadRequest, "use letters, digits, '.', '_', '-' in a name, and '/' between parts")
		return
	}
	var req struct {
		Value  string            `json:"value"`
		Fields map[string]string `json:"fields"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	fields := req.Fields
	if req.Value != "" {
		if fields == nil {
			fields = map[string]string{}
		}
		fields[secretstore.DefaultField] = req.Value
	}
	if len(fields) == 0 {
		writeError(w, http.StatusBadRequest, "a secret needs a value")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	b, err := s.secretstore.Backend(ctx)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	if err := b.Put(ctx, path, fields); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) deleteSecret(w http.ResponseWriter, r *http.Request) {
	path := r.PathValue("path")
	if !secretstore.ValidPath(path) {
		writeError(w, http.StatusBadRequest, "invalid name")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	b, err := s.secretstore.Backend(ctx)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	if err := b.Delete(ctx, path); errors.Is(err, secretstore.ErrNotFound) {
		writeError(w, http.StatusNotFound, "no such secret")
		return
	} else if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
