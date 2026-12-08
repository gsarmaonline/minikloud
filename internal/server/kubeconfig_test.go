package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"minikloud/internal/store"
)

const testKubeconfig = `apiVersion: v1
kind: Config
clusters:
- name: c
  cluster: {server: "https://k8s.example.com", certificate-authority-data: QUJD}
users:
- name: u
  user: {token: SECRET-TOKEN}
contexts:
- name: x
  context: {cluster: c, user: u}
current-context: x
`

// A kubectl that answers the checks of a registration, or fails them.
func fakeKubectl(t *testing.T, script string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "kubectl"), []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
}

func TestRegisterKubeconfigCluster(t *testing.T) {
	h, st := newTestServer(t, nil)
	cookie := login(t, h, st)
	body := func(name, cfg string) string {
		b, _ := json.Marshal(map[string]string{"name": name, "kind": "kubeconfig", "kubeconfig": cfg})
		return string(b)
	}

	fakeKubectl(t, `case "$1 $2" in
"auth can-i") echo yes ;;
"get nodes") echo node/a; echo node/b ;;
esac`)
	rec := do(h, "POST", "/api/clusters", body("eks", testKubeconfig), cookie)
	if rec.Code != http.StatusCreated {
		t.Fatalf("register: %d %s", rec.Code, rec.Body)
	}
	var v clusterView
	json.Unmarshal(rec.Body.Bytes(), &v)
	if v.Kind != "kubeconfig" || v.Capabilities.Platform || v.Capabilities.Builds || v.Capabilities.Nodes {
		t.Fatalf("view: %+v", v)
	}
	c, err := st.Cluster(t.Context(), v.ID)
	if err != nil || strings.Contains(c.Kubeconfig, "SECRET-TOKEN") {
		t.Fatalf("the kubeconfig is stored in the clear: %v", err)
	}
	if rec := do(h, "POST", "/api/clusters", body("eks", testKubeconfig), cookie); rec.Code != http.StatusConflict {
		t.Fatalf("a second cluster of the same name: %d", rec.Code)
	}

	// The kubeconfig is kept; it does not come back out.
	if rec := do(h, "GET", "/api/clusters/"+itoa(v.ID)+"/kubeconfig", "", cookie); rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), "SECRET-TOKEN") {
		t.Fatalf("download: %d %s", rec.Code, rec.Body)
	}

	// No bundle is applied to a cluster minikloud did not install.
	rec = do(h, "GET", "/api/clusters/"+itoa(v.ID)+"/platform", "", cookie)
	var p platformView
	json.Unmarshal(rec.Body.Bytes(), &p)
	if rec.Code != http.StatusOK || p.Managed || !p.Ready || len(p.Components) != 0 {
		t.Fatalf("platform: %d %+v", rec.Code, p)
	}
	if rec := do(h, "POST", "/api/clusters/"+itoa(v.ID)+"/platform/apply", "{}", cookie); rec.Code != http.StatusConflict {
		t.Fatalf("apply on a kubeconfig cluster: %d %s", rec.Code, rec.Body)
	}

	// TLS names an issuer that is already there.
	rec = do(h, "PUT", "/api/clusters/"+itoa(v.ID)+"/tls", `{"issuer":"company-issuer"}`, cookie)
	json.Unmarshal(rec.Body.Bytes(), &p)
	if rec.Code != http.StatusOK || p.Issuer != "company-issuer" {
		t.Fatalf("issuer: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "PUT", "/api/clusters/"+itoa(v.ID)+"/tls", `{"issuer":"Bad Name!"}`, cookie); rec.Code != http.StatusBadRequest {
		t.Fatalf("a bad issuer name: %d", rec.Code)
	}

	// A machine cannot join a cluster that has no machines of minikloud's.
	n, _ := st.CreateNode(t.Context(), store.Node{Name: "n1", Host: "10.0.0.1", Port: 22, Username: "root"})
	if rec := do(h, "PUT", "/api/nodes/"+itoa(n.ID)+"/cluster", `{"cluster_id":`+itoa(v.ID)+`}`, cookie); rec.Code != http.StatusConflict {
		t.Fatalf("a node joined a kubeconfig cluster: %d %s", rec.Code, rec.Body)
	}
}

func TestRegisterKubeconfigRefusals(t *testing.T) {
	h, st := newTestServer(t, nil)
	cookie := login(t, h, st)
	post := func(cfg string) *httptest.ResponseRecorder {
		b, _ := json.Marshal(map[string]string{"name": "eks", "kind": "kubeconfig", "kubeconfig": cfg})
		return do(h, "POST", "/api/clusters", string(b), cookie)
	}

	// Rules of the file are checked before anything runs.
	if rec := post(strings.Replace(testKubeconfig, "{token: SECRET-TOKEN}", "{exec: {command: /bin/sh, args: [-c, id]}}", 1)); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "runs") {
		t.Fatalf("an arbitrary exec helper: %d %s", rec.Code, rec.Body)
	}

	// A cluster that cannot be reached, or credentials that cannot deploy,
	// are refused with what kubectl said, and nothing is stored.
	fakeKubectl(t, `echo "error: Unable to connect to the server: dial tcp: i/o timeout"; exit 1`)
	rec := post(testKubeconfig)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "Unable to connect") {
		t.Fatalf("unreachable: %d %s", rec.Code, rec.Body)
	}
	fakeKubectl(t, `case "$1 $2" in "auth can-i") echo no ;; "get nodes") echo node/a ;; esac`)
	if rec := post(testKubeconfig); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "cluster admin") {
		t.Fatalf("read-only credentials: %d %s", rec.Code, rec.Body)
	}
	clusters, _ := st.ListClusters(t.Context())
	if len(clusters) != 0 {
		t.Fatalf("a refused kubeconfig was stored: %+v", clusters)
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
