package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net"
	"net/http"
	"net/http/httputil"
	"strconv"
	"strings"
	"sync"
	"time"

	"minikloud/internal/kube"
	"minikloud/internal/platform"
	"minikloud/internal/store"
)

// A portal is the web UI of a platform component (Argo CD, Grafana), reached
// through minikloud. Nothing is exposed on the cluster: minikloud opens a
// connection to the Service through the cluster's server node over SSH, and
// signs the admin in, so following the link lands inside the tool.
//
// The tools are configured to serve from /portal/<cluster>/<component>/, so
// the proxy passes the path through unchanged.

const (
	addrTTL  = 10 * time.Minute
	tokenTTL = 6 * time.Hour
)

type portals struct {
	mu         sync.Mutex
	addrs      map[string]timed
	tokens     map[string]timed
	transports map[int64]*http.Transport
}

type timed struct {
	value string
	at    time.Time
}

func portalKey(cluster int64, component string) string {
	return strconv.FormatInt(cluster, 10) + "/" + component
}

func (p *portals) get(m *map[string]timed, key string, ttl time.Duration) (string, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	e, ok := (*m)[key]
	if !ok || time.Since(e.at) > ttl {
		return "", false
	}
	return e.value, true
}

func (p *portals) put(m *map[string]timed, key, value string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if *m == nil {
		*m = map[string]timed{}
	}
	(*m)[key] = timed{value: value, at: time.Now()}
}

func (p *portals) forget(key string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.addrs, key)
	delete(p.tokens, key)
}

// transport sends requests for one cluster through its server node. Each
// cluster has its own, because two clusters can have the same Service address.
func (s *Server) portalTransport(cluster int64) *http.Transport {
	p := &s.portals
	p.mu.Lock()
	defer p.mu.Unlock()
	if t, ok := p.transports[cluster]; ok {
		return t
	}
	if p.transports == nil {
		p.transports = map[int64]*http.Transport{}
	}
	t := &http.Transport{
		DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
			return s.nodes.DialServer(ctx, cluster, addr)
		},
		MaxIdleConnsPerHost: 8,
		IdleConnTimeout:     60 * time.Second,
	}
	p.transports[cluster] = t
	return t
}

// portalAddr finds host:port of the Service behind a portal.
func (s *Server) portalAddr(ctx context.Context, cluster int64, c platform.Component) (string, error) {
	key := portalKey(cluster, c.Name)
	if a, ok := s.portals.get(&s.portals.addrs, key, addrTTL); ok {
		return a, nil
	}
	var out bytes.Buffer
	script := fmt.Sprintf("exec 2>&1\nkubectl -n %s get service %s -o jsonpath='{.spec.clusterIP}'\n", c.Namespace, c.Portal.Service)
	if err := s.nodes.RunOnServer(ctx, cluster, script, &out); err != nil {
		return "", err
	}
	ip := strings.TrimSpace(out.String())
	if net.ParseIP(ip) == nil {
		return "", fmt.Errorf("the service %s has no address yet", c.Portal.Service)
	}
	addr := net.JoinHostPort(ip, strconv.Itoa(c.Portal.Port))
	s.portals.put(&s.portals.addrs, key, addr)
	return addr, nil
}

// argoToken logs in to Argo CD as admin with the initial password.
func (s *Server) argoToken(ctx context.Context, cluster int64, c platform.Component, addr string) (string, error) {
	key := portalKey(cluster, c.Name)
	if t, ok := s.portals.get(&s.portals.tokens, key, tokenTTL); ok {
		return t, nil
	}
	var out bytes.Buffer
	script := "exec 2>&1\nkubectl -n " + c.Namespace + " get secret argocd-initial-admin-secret -o jsonpath='{.data.password}' | base64 -d\n"
	if err := s.nodes.RunOnServer(ctx, cluster, script, &out); err != nil {
		return "", errors.New("Argo CD's initial admin password is gone (it was deleted or changed), so minikloud cannot sign in for you")
	}
	password := strings.TrimSpace(out.String())
	body, _ := json.Marshal(map[string]string{"username": "admin", "password": password})
	url := "http://" + addr + "/portal/" + strconv.FormatInt(cluster, 10) + "/" + c.Name + "/api/v1/session"
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Transport: s.portalTransport(cluster), Timeout: 20 * time.Second}).Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var res struct {
		Token string `json:"token"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&res) != nil || res.Token == "" {
		return "", fmt.Errorf("Argo CD did not accept the admin login (%d)", resp.StatusCode)
	}
	s.portals.put(&s.portals.tokens, key, res.Token)
	return res.Token, nil
}

func portalError(w http.ResponseWriter, status int, title, detail string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	fmt.Fprintf(w, `<!doctype html><meta charset=utf-8><title>%s</title>
<body style="font:16px system-ui;max-width:560px;margin:15vh auto;padding:0 1rem">
<h2>%s</h2><p style="color:#555">%s</p><p><a href="/platform">Back to the platform</a></p>`,
		html.EscapeString(title), html.EscapeString(title), html.EscapeString(detail))
}

// portal proxies the web UI of a component to a logged-in user.
func (s *Server) portal(w http.ResponseWriter, r *http.Request) {
	if !s.loggedIn(r) {
		if r.Method == http.MethodGet {
			http.Redirect(w, r, "/login", http.StatusFound)
			return
		}
		writeError(w, http.StatusUnauthorized, "not logged in")
		return
	}
	cluster, err := strconv.ParseInt(r.PathValue("cluster"), 10, 64)
	if err != nil || cluster < 1 {
		http.NotFound(w, r)
		return
	}
	c, ok := s.platform.Bundle().Lookup(r.PathValue("component"))
	if !ok || c.Portal == nil {
		http.NotFound(w, r)
		return
	}
	ctx := r.Context()
	installed, err := s.store.ClusterComponents(ctx, cluster)
	if err != nil || !hasComponent(installed, c.Name) {
		portalError(w, http.StatusNotFound, c.Title+" is not installed on this cluster", "Turn it on and apply the platform first.")
		return
	}
	key := portalKey(cluster, c.Name)

	lctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	addr, err := s.portalAddr(lctx, cluster, c)
	var header http.Header = http.Header{}
	if err == nil {
		switch c.Portal.Login {
		case "grafana":
			header.Set("X-WEBAUTH-USER", "admin")
		case "forgejo":
			header.Set("X-WEBAUTH-USER", "minikloud")
		case "argocd":
			var token string
			if token, err = s.argoToken(lctx, cluster, c, addr); err == nil {
				header.Set("Authorization", "Bearer "+token)
			} else if !strings.Contains(err.Error(), "initial admin password") {
				// The password is fine but the login failed: try again next time.
				s.portals.forget(key)
			}
		}
	}
	cancel()
	if err != nil {
		s.portals.forget(key)
		portalError(w, http.StatusBadGateway, c.Title+" is not reachable", err.Error())
		return
	}

	proxy := &httputil.ReverseProxy{
		Transport: s.portalTransport(cluster),
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL.Scheme = "http"
			pr.Out.URL.Host = addr
			// pr.Out.Host stays the one the browser used, so the tool builds
			// its own links for this address.
			if c.Portal.StripPrefix {
				prefix := "/portal/" + strconv.FormatInt(cluster, 10) + "/" + c.Name
				pr.Out.URL.Path = strings.TrimPrefix(pr.Out.URL.Path, prefix)
				if pr.Out.URL.Path == "" {
					pr.Out.URL.Path = "/"
				}
				pr.Out.URL.RawPath = ""
			}
			pr.SetXForwarded()
			dropCookie(pr.Out, sessionCookie)
			pr.Out.Header.Del("X-Webauth-User")
			pr.Out.Header.Del("Authorization")
			for k, v := range header {
				pr.Out.Header[k] = v
			}
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			s.portals.forget(key)
			portalError(w, http.StatusBadGateway, c.Title+" is not reachable", err.Error())
		},
	}
	proxy.ServeHTTP(w, r)
}

func hasComponent(installed []store.InstalledComponent, name string) bool {
	for _, ic := range installed {
		if ic.Component == name {
			return true
		}
	}
	return false
}

// dropCookie removes one cookie from a request, so minikloud's session is not
// handed to the tool behind the portal.
func dropCookie(r *http.Request, name string) {
	cookies := r.Cookies()
	r.Header.Del("Cookie")
	for _, c := range cookies {
		if c.Name != name {
			r.AddCookie(c)
		}
	}
}

type componentDetail struct {
	Name        string          `json:"name"`
	Title       string          `json:"title"`
	Description string          `json:"description"`
	Namespace   string          `json:"namespace"`
	Version     string          `json:"version"`
	Installed   string          `json:"installed"`
	PortalURL   string          `json:"portal_url,omitempty"`
	Workloads   []kube.Workload `json:"workloads"`
	Pods        []kube.Pod      `json:"pods"`
	Error       string          `json:"error,omitempty"`
}

// installedComponent finds a component of the bundle that is installed on a
// cluster, or writes the error.
func (s *Server) installedComponent(w http.ResponseWriter, r *http.Request) (int64, platform.Component, string, bool) {
	id, ok := pathID(w, r)
	if !ok {
		return 0, platform.Component{}, "", false
	}
	c, ok := s.platform.Bundle().Lookup(r.PathValue("name"))
	if !ok {
		writeError(w, http.StatusNotFound, "no such component")
		return 0, c, "", false
	}
	installed, err := s.store.ClusterComponents(r.Context(), id)
	if s.nodeErr(w, "component", err) {
		return 0, c, "", false
	}
	for _, ic := range installed {
		if ic.Component == c.Name {
			return id, c, ic.Version, true
		}
	}
	writeError(w, http.StatusNotFound, c.Title+" is not installed on this cluster")
	return 0, c, "", false
}

func (s *Server) componentDetail(w http.ResponseWriter, r *http.Request) {
	id, c, version, ok := s.installedComponent(w, r)
	if !ok {
		return
	}
	out := componentDetail{Name: c.Name, Title: c.Title, Description: c.Description, Namespace: c.Namespace,
		Version: c.Version, Installed: version, Workloads: []kube.Workload{}, Pods: []kube.Pod{}}
	if c.Portal != nil {
		out.PortalURL = fmt.Sprintf("/portal/%d/%s/%s", id, c.Name, c.Portal.Landing)
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()

	var wl bytes.Buffer
	if err := s.nodes.RunOnServer(ctx, id, kube.GetScript(c.Namespace), &wl); err != nil {
		out.Error = err.Error()
		writeJSON(w, http.StatusOK, out)
		return
	}
	if ws, err := kube.Parse(wl.Bytes()); err == nil {
		out.Workloads = ws
	}
	var pods bytes.Buffer
	if err := s.nodes.RunOnServer(ctx, id, kube.PodsScript(c.Namespace), &pods); err != nil {
		out.Error = err.Error()
	} else if ps, err := kube.ParsePods(pods.Bytes()); err == nil {
		out.Pods = ps
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) componentLogs(w http.ResponseWriter, r *http.Request) {
	id, c, _, ok := s.installedComponent(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	tail, _ := strconv.Atoi(q.Get("tail"))
	script, err := kube.LogsScript(c.Namespace, q.Get("pod"), q.Get("container"), tail, q.Get("previous") == "true")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	var out bytes.Buffer
	if err := s.nodes.RunOnServer(ctx, id, script, &out); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, logsView{Log: out.String()})
}

// forgeDial opens a connection to the Forgejo of a cluster, for git sync.
func (s *Server) forgeDial(ctx context.Context, cluster int64) (net.Conn, error) {
	c, ok := s.platform.Bundle().Lookup("forgejo")
	if !ok {
		return nil, errors.New("this bundle has no Forgejo")
	}
	installed, err := s.store.ClusterComponents(ctx, cluster)
	if err != nil {
		return nil, err
	}
	if !hasComponent(installed, c.Name) {
		return nil, fmt.Errorf("Forgejo is not installed on cluster %d: turn it on in the cluster's platform and apply it", cluster)
	}
	addr, err := s.portalAddr(ctx, cluster, c)
	if err != nil {
		return nil, err
	}
	conn, err := s.nodes.DialServer(ctx, cluster, addr)
	if err != nil {
		s.portals.forget(portalKey(cluster, c.Name))
	}
	return conn, err
}
