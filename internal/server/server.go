// Package server wires the JSON API and the embedded SPA into one handler.
package server

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io/fs"
	"log/slog"
	"net/http"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"minikloud/internal/cloud"
	"minikloud/internal/config"
	"minikloud/internal/deploy"
	"minikloud/internal/gitsync"
	"minikloud/internal/nodes"
	"minikloud/internal/platform"
	"minikloud/internal/secrets"
	"minikloud/internal/secretstore"
	"minikloud/internal/store"
	"minikloud/internal/tfstate"
	"minikloud/internal/tsdb"
)

type Server struct {
	cfg         config.Config
	store       *store.Store
	nodes       *nodes.Manager
	platform    *platform.Engine
	deploy      *deploy.Engine
	box         *secrets.Box
	cloud       *cloud.Provisioner
	logger      *slog.Logger
	tfstate     *tfstate.Service
	portals     portals
	secretstore *secretstore.Service
	gitsync     *gitsync.Service
	tsdb        *tsdb.VM
}

// New returns the HTTP handler: JSON API under /api/, and the SPA for
// everything else.
func New(cfg config.Config, st *store.Store, nm *nodes.Manager, pe *platform.Engine, de *deploy.Engine, box *secrets.Box, cl *cloud.Provisioner, dist, site fs.FS, logger *slog.Logger, opts ...Option) http.Handler {
	s := &Server{cfg: cfg, store: st, nodes: nm, platform: pe, deploy: de, box: box, cloud: cl, logger: logger, tfstate: tfstate.New(st, box), secretstore: secretstore.New(st, box).WithCluster(nm)}

	for _, o := range opts {
		o(s)
	}
	if s.tsdb == nil {
		s.tsdb = tsdb.New(nm, st.MetricsHome, logger)
	}
	if s.gitsync == nil {
		s.gitsync = gitsync.New(st, de, pe, box, filepath.Join(cfg.DataDir, "gitsync"), nil, logger)
	}
	s.gitsync.WithCheck(s.checkResources).WithForge(s.forgeDial)

	api := http.NewServeMux()
	api.HandleFunc("GET /api/health", health)
	api.HandleFunc("POST /api/auth/login", s.login)
	api.HandleFunc("POST /api/auth/logout", s.logout)
	api.HandleFunc("GET /api/auth/me", s.siteMayAsk(s.requireAuth(s.me)))

	api.HandleFunc("GET /api/tokens", s.requireAuth(s.listTokens))
	api.HandleFunc("POST /api/tokens", s.requireAuth(s.createToken))
	api.HandleFunc("DELETE /api/tokens/{id}", s.requireAuth(s.deleteToken))
	api.HandleFunc("GET /api/ssh-key", s.requireAuth(s.sshKey))
	api.HandleFunc("GET /api/nodes", s.requireAuth(s.listNodes))
	api.HandleFunc("POST /api/nodes", s.requireAuth(s.createNode))
	api.HandleFunc("GET /api/nodes/{id}", s.requireAuth(s.getNode))
	api.HandleFunc("DELETE /api/nodes/{id}", s.requireAuth(s.deleteNode))
	api.HandleFunc("POST /api/nodes/{id}/check", s.requireAuth(s.checkNode))
	api.HandleFunc("POST /api/nodes/{id}/install-key", s.requireAuth(s.installNodeKey))
	api.HandleFunc("POST /api/nodes/{id}/reset-host-key", s.requireAuth(s.resetNodeHostKey))
	api.HandleFunc("PUT /api/nodes/{id}/cluster", s.requireAuth(s.setNodeCluster))
	api.HandleFunc("PUT /api/nodes/{id}/auth", s.requireAuth(s.setNodeAuth))
	api.HandleFunc("POST /api/nodes/{id}/k3s/install", s.requireAuth(s.installK3s))
	api.HandleFunc("POST /api/nodes/{id}/k3s/uninstall", s.requireAuth(s.uninstallK3s))

	api.HandleFunc("GET /api/git-sync", s.requireAuth(s.getGitSync))
	api.HandleFunc("PUT /api/git-sync", s.requireAuth(s.setGitSync))
	api.HandleFunc("POST /api/git-sync/export", s.requireAuth(s.gitSyncExport))
	api.HandleFunc("POST /api/git-sync/plan", s.requireAuth(s.gitSyncPlan))
	api.HandleFunc("POST /api/git-sync/apply", s.requireAuth(s.gitSyncApply))
	api.HandleFunc("POST /api/git-sync/rotate-hook", s.requireAuth(s.rotateGitSyncHook))

	api.HandleFunc("GET /api/secret-store", s.requireAuth(s.getSecretStore))
	api.HandleFunc("PUT /api/secret-store", s.requireAuth(s.setSecretStore))
	api.HandleFunc("GET /api/openbao", s.requireAuth(s.listOpenBao))
	api.HandleFunc("GET /api/secrets", s.requireAuth(s.listSecrets))
	api.HandleFunc("PUT /api/secrets/{path...}", s.requireAuth(s.putSecret))
	api.HandleFunc("DELETE /api/secrets/{path...}", s.requireAuth(s.deleteSecret))
	api.HandleFunc("GET /api/clusters", s.requireAuth(s.listClusters))
	api.HandleFunc("POST /api/clusters", s.requireAuth(s.createCluster))
	api.HandleFunc("GET /api/clusters/{id}", s.requireAuth(s.getCluster))
	api.HandleFunc("DELETE /api/clusters/{id}", s.requireAuth(s.deleteCluster))
	api.HandleFunc("GET /api/cloud/accounts", s.requireAuth(s.listCloudAccounts))
	api.HandleFunc("POST /api/cloud/accounts", s.requireAuth(s.createCloudAccount))
	api.HandleFunc("GET /api/tailscale", s.requireAuth(s.tailscaleStatus))
	api.HandleFunc("PUT /api/tailscale", s.requireAuth(s.setTailscaleKey))
	api.HandleFunc("DELETE /api/tailscale", s.requireAuth(s.deleteTailscaleKey))
	api.HandleFunc("PATCH /api/cloud/accounts/{id}", s.requireAuth(s.updateCloudAccount))
	api.HandleFunc("DELETE /api/cloud/accounts/{id}", s.requireAuth(s.deleteCloudAccount))
	api.HandleFunc("GET /api/cloud/accounts/{id}/options", s.requireAuth(s.cloudOptions))
	api.HandleFunc("GET /api/cloud/accounts/{id}/discover", s.requireAuth(s.discoverImports))
	api.HandleFunc("GET /api/imports", s.requireAuth(s.listImports))
	api.HandleFunc("POST /api/imports", s.requireAuth(s.createImports))
	api.HandleFunc("POST /api/imports/refresh", s.requireAuth(s.refreshImports))
	api.HandleFunc("DELETE /api/imports/{id}", s.requireAuth(s.forgetImport))
	api.HandleFunc("GET /api/imports/{id}/apps", s.requireAuth(s.importedClusterApps))
	api.HandleFunc("GET /api/imports/{id}/logs", s.requireAuth(s.importedClusterLogs))
	api.HandleFunc("POST /api/clusters/{id}/provision", s.requireAuth(s.provisionServers))
	api.HandleFunc("POST /api/nodes/{id}/destroy", s.requireAuth(s.destroyServer))
	api.HandleFunc("GET /api/clusters/{id}/cloud", s.requireAuth(s.cloudStatus))
	api.HandleFunc("POST /api/clusters/{id}/cloud/reconcile", s.requireAuth(s.reconcileCloud))
	api.HandleFunc("POST /api/nodes/{id}/replace", s.requireAuth(s.replaceServer))
	api.HandleFunc("POST /api/clusters/{id}/terraform/adopt", s.requireAuth(s.adoptCluster))
	api.HandleFunc("GET /api/clusters/{id}/terraform", s.requireAuth(s.exportTerraform))
	api.HandleFunc("GET /api/clusters/{id}/kubeconfig", s.requireAuth(s.clusterKubeconfig))
	api.HandleFunc("GET /api/clusters/{id}/platform", s.requireAuth(s.getPlatform))
	api.HandleFunc("PUT /api/clusters/{id}/platform/addons", s.requireAuth(s.setPlatformAddons))
	api.HandleFunc("PUT /api/clusters/{id}/tls", s.requireAuth(s.setTLS))
	api.HandleFunc("GET /api/clusters/{id}/offsite", s.requireAuth(s.getOffsite))
	api.HandleFunc("PUT /api/clusters/{id}/offsite", s.requireAuth(s.setOffsite))
	api.HandleFunc("POST /api/clusters/{id}/offsite/test", s.requireAuth(s.testOffsite))
	api.HandleFunc("GET /api/clusters/{id}/alerts", s.requireAuth(s.getAlerts))
	api.HandleFunc("PUT /api/clusters/{id}/alerts", s.requireAuth(s.setAlerts))
	api.HandleFunc("POST /api/clusters/{id}/alerts/test", s.requireAuth(s.testAlerts))
	api.HandleFunc("POST /api/clusters/{id}/platform/apply", s.requireAuth(s.applyPlatform))
	api.HandleFunc("GET /api/clusters/{id}/platform/health", s.requireAuth(s.platformHealth))
	api.HandleFunc("GET /api/clusters/{id}/platform/components/{name}", s.requireAuth(s.componentDetail))
	api.HandleFunc("GET /api/clusters/{id}/platform/components/{name}/logs", s.requireAuth(s.componentLogs))

	api.HandleFunc("POST /api/compose/import", s.requireAuth(s.importCompose))
	api.HandleFunc("GET /api/environments", s.requireAuth(s.listEnvironments))
	api.HandleFunc("POST /api/environments", s.requireAuth(s.createEnvironment))
	api.HandleFunc("PATCH /api/environments/{id}", s.requireAuth(s.updateEnvironment))
	api.HandleFunc("DELETE /api/environments/{id}", s.requireAuth(s.deleteEnvironment))
	api.HandleFunc("POST /api/apps/{id}/environments", s.requireAuth(s.addToEnvironment))
	api.HandleFunc("GET /api/apps/{id}/promote", s.requireAuth(s.promotionPlan))
	api.HandleFunc("POST /api/apps/{id}/promote", s.requireAuth(s.promote))
	api.HandleFunc("GET /api/cloud/capabilities", s.requireAuth(s.capabilities))
	api.HandleFunc("GET /api/resources", s.requireAuth(s.listResources))
	api.HandleFunc("GET /api/attachments", s.requireAuth(s.listAttachments))
	api.HandleFunc("GET /api/metrics", s.requireAuth(s.metrics))
	api.HandleFunc("GET /api/metrics/home", s.requireAuth(s.getMetricsHome))
	api.HandleFunc("PUT /api/metrics/home", s.requireAuth(s.setMetricsHome))
	api.HandleFunc("GET /api/nodes/{id}/terminal", s.requireAuth(s.nodeTerminal))
	api.HandleFunc("GET /api/apps/{id}/exec", s.requireAuth(s.execApp))
	api.HandleFunc("GET /api/apps/{id}/resources", s.requireAuth(s.appResources))
	api.HandleFunc("POST /api/apps/{id}/resources/check", s.requireAuth(s.checkAppResources))
	api.HandleFunc("DELETE /api/resources/{app}/{name}", s.requireAuth(s.destroyResource))
	api.HandleFunc("GET /api/resources/{app}/{name}/terraform", s.requireAuth(s.exportResource))
	api.HandleFunc("GET /api/apps", s.requireAuth(s.listApps))
	api.HandleFunc("POST /api/apps", s.requireAuth(s.createApp))
	api.HandleFunc("GET /api/apps/{id}", s.requireAuth(s.getApp))
	api.HandleFunc("PUT /api/apps/{id}/spec", s.requireAuth(s.updateAppSpec))
	api.HandleFunc("PUT /api/apps/{id}/scale", s.requireAuth(s.scaleApp))
	api.HandleFunc("POST /api/apps/{id}/deploy", s.requireAuth(s.deployApp))
	api.HandleFunc("GET /api/apps/{id}/releases", s.requireAuth(s.listReleases))
	api.HandleFunc("POST /api/apps/{id}/releases/{release}/rollback", s.requireAuth(s.rollbackApp))
	api.HandleFunc("GET /api/apps/{id}/hook", s.requireAuth(s.getHook))
	api.HandleFunc("POST /api/apps/{id}/hook", s.requireAuth(s.rotateHook))
	api.HandleFunc("PUT /api/apps/{id}/hook", s.requireAuth(s.setHook))
	api.HandleFunc("POST /api/apps/{id}/hook/secret", s.requireAuth(s.rotateHookSigning))
	api.HandleFunc("GET /api/apps/{id}/backups", s.requireAuth(s.listBackups))
	api.HandleFunc("POST /api/apps/{id}/backups", s.requireAuth(s.backupNow))
	api.HandleFunc("POST /api/apps/{id}/backups/restore", s.requireAuth(s.restoreBackup))
	api.HandleFunc("POST /api/apps/{id}/backups/verify", s.requireAuth(s.verifyBackup))
	api.HandleFunc("GET /api/apps/{id}/status", s.requireAuth(s.appStatus))
	api.HandleFunc("GET /api/apps/{id}/pods", s.requireAuth(s.appPods))
	api.HandleFunc("GET /api/apps/{id}/logs", s.requireAuth(s.appLogs))
	api.HandleFunc("GET /api/apps/{id}/data/{name}", s.requireAuth(s.browseData))
	api.HandleFunc("POST /api/apps/{id}/data/{name}/query", s.requireAuth(s.runQuery))
	api.HandleFunc("DELETE /api/apps/{id}", s.requireAuth(s.deleteApp))

	api.HandleFunc("GET /api/tfstates", s.requireAuth(s.listStates))
	api.HandleFunc("POST /api/tfstates", s.requireAuth(s.createState))
	api.HandleFunc("DELETE /api/tfstates/{name}", s.requireAuth(s.deleteState))
	api.HandleFunc("POST /api/tfstates/{name}/token", s.requireAuth(s.rotateStateToken))
	api.HandleFunc("DELETE /api/tfstates/{name}/lock", s.requireAuth(s.forceUnlockState))
	api.HandleFunc("GET /api/tfstates/{name}/versions", s.requireAuth(s.stateVersions))
	api.HandleFunc("POST /api/tfstates/{name}/versions/{version}/restore", s.requireAuth(s.restoreState))
	api.HandleFunc("GET /api/jobs/{id}", s.requireAuth(s.getJob))
	api.HandleFunc("/api/", func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, http.StatusNotFound, "not found")
	})

	mux := http.NewServeMux()
	// A Git host calls this on a push. It is not behind the JSON rule, because
	// hosts differ in the content type they send.
	mux.HandleFunc("POST /api/hooks/{id}/{token}", s.hook)
	mux.HandleFunc("POST /api/git-sync/hook/{token}", s.gitSyncHook)
	// Terraform's "http" backend: guarded by the token of a state, not by a
	// session, and Terraform's methods are not all POST.
	mux.HandleFunc("GET /api/tfstate/{name}", s.stateAuth(s.stateGet))
	mux.HandleFunc("POST /api/tfstate/{name}", s.stateAuth(s.statePut))
	mux.HandleFunc("DELETE /api/tfstate/{name}", s.stateAuth(s.stateDelete))
	mux.HandleFunc("LOCK /api/tfstate/{name}/lock", s.stateAuth(s.stateLock))
	mux.HandleFunc("UNLOCK /api/tfstate/{name}/lock", s.stateAuth(s.stateUnlock))
	// The web UIs of platform components, proxied and signed in. Cluster
	// and component are in the path because the UIs are configured to serve
	// from it, so the proxy passes paths through unchanged.
	mux.HandleFunc("/portal/{cluster}/{component}/", s.portal)
	mux.Handle("/api/", requireJSON(api))
	spa := spaHandler(dist)
	if site == nil {
		mux.Handle("/", spa)
	} else {
		mux.Handle("/about/", s.siteHandler(site))
		// Someone who is not logged in lands on the website; a logged-in
		// user lands on the dashboard. Deep links go to the app as before,
		// which sends them to the login page.
		mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/" && !s.loggedIn(r) {
				http.Redirect(w, r, "/about/", http.StatusFound)
				return
			}
			spa.ServeHTTP(w, r)
		})
	}
	return logRequests(logger, mux)
}

func health(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// spaHandler serves static files from dist and falls back to index.html so
// client-side routes resolve.
func spaHandler(dist fs.FS) http.Handler {
	_, err := fs.Stat(dist, "index.html")
	built := err == nil
	files := &staticFiles{fsys: dist, gz: map[string][]byte{}}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !built {
			http.Error(w, "frontend not built: run `make web-build`, or use the Vite dev server on :5173",
				http.StatusServiceUnavailable)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		path := strings.TrimPrefix(r.URL.Path, "/")
		if path != "" {
			if info, err := fs.Stat(dist, path); err == nil && !info.IsDir() {
				files.serve(w, r, path)
				return
			}
		}
		files.serve(w, r, "index.html")
	})
}

// staticFiles serves the built frontend. Files under assets/ have a hash in
// their name, so the browser may keep them for good; the page that names them
// must be asked about every time. Text files are sent compressed (once, then
// from memory) to browsers that accept it: the bundle is a quarter of its size.
type staticFiles struct {
	fsys fs.FS
	mu   sync.Mutex
	gz   map[string][]byte
}

var compressible = map[string]bool{".js": true, ".css": true, ".html": true, ".svg": true, ".json": true, ".map": true}

func (f *staticFiles) serve(w http.ResponseWriter, r *http.Request, name string) {
	if strings.HasPrefix(name, "assets/") {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "no-cache")
	}
	ext := strings.ToLower(path.Ext(name))
	if compressible[ext] && strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
		if data, err := f.compressed(name); err == nil {
			w.Header().Set("Content-Encoding", "gzip")
			w.Header().Add("Vary", "Accept-Encoding")
			http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(data))
			return
		}
	}
	http.ServeFileFS(w, r, f.fsys, name)
}

func (f *staticFiles) compressed(name string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if b, ok := f.gz[name]; ok {
		return b, nil
	}
	raw, err := fs.ReadFile(f.fsys, name)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	zw, _ := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	zw.Write(raw)
	zw.Close()
	f.gz[name] = buf.Bytes()
	return f.gz[name], nil
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (s *statusRecorder) WriteHeader(code int) {
	s.status = code
	s.ResponseWriter.WriteHeader(code)
}

// Unwrap lets http.ResponseController reach the real writer, so flushing and
// protocol upgrades (the portals' WebSockets) work through the logger.
func (s *statusRecorder) Unwrap() http.ResponseWriter { return s.ResponseWriter }

func logRequests(logger *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		logger.Info("request",
			"method", r.Method,
			"path", r.URL.Path,
			"status", rec.status,
			"duration", time.Since(start),
		)
	})
}
