package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/coder/websocket"
	"gopkg.in/yaml.v3"
)

func TestNormalizeURL(t *testing.T) {
	for in, want := range map[string]string{
		"mk.example.com":          "https://mk.example.com",
		"https://mk.example.com/": "https://mk.example.com",
		"localhost:8080":          "http://localhost:8080",
		"127.0.0.1:18080":         "http://127.0.0.1:18080",
		"http://10.0.0.5:8080":    "http://10.0.0.5:8080",
	} {
		got, err := normalizeURL(in)
		if err != nil || got != want {
			t.Errorf("%q: got %q, %v; want %q", in, got, err, want)
		}
	}
	if _, err := normalizeURL(""); err == nil {
		t.Error("empty address accepted")
	}
}

func TestPickApp(t *testing.T) {
	apps := []App{
		{Name: "solo"},
		{Name: "shop-dev", Base: "shop", Environment: "dev"},
		{Name: "shop-prod", Base: "shop", Environment: "prod"},
	}
	if a, err := pickApp(apps, "solo", ""); err != nil || a.Name != "solo" {
		t.Fatalf("by name: %v %v", a, err)
	}
	if a, err := pickApp(apps, "shop-dev", ""); err != nil || a.Name != "shop-dev" {
		t.Fatalf("by full name: %v %v", a, err)
	}
	if a, err := pickApp(apps, "shop", "prod"); err != nil || a.Name != "shop-prod" {
		t.Fatalf("by base and env: %v %v", a, err)
	}
	if _, err := pickApp(apps, "shop", ""); err == nil || !strings.Contains(err.Error(), "dev, prod") {
		t.Fatalf("several environments should ask for -e: %v", err)
	}
	if _, err := pickApp(apps, "nope", ""); err == nil || !strings.Contains(err.Error(), "solo") {
		t.Fatalf("unknown app should list the apps: %v", err)
	}
	if _, err := pickApp(apps, "shop", "qa"); err == nil {
		t.Fatal("unknown environment accepted")
	}
}

func TestScaleChanges(t *testing.T) {
	a := App{Name: "x", Services: []AppService{{Name: "web", Replicas: 2, Size: "small"}, {Name: "worker", Replicas: 1, Size: "medium"}}}
	got, err := scaleChanges(a, []string{"web=3", "worker=large"})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]scaleChange{"web": {3, "small"}, "worker": {1, "large"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
	got, _ = scaleChanges(a, []string{"web=5:large"})
	if got["web"] != (scaleChange{5, "large"}) {
		t.Fatalf("both: %v", got)
	}
	for _, bad := range []string{"db=2", "web=lots", "web=2:3:x"} {
		if _, err := scaleChanges(a, []string{bad}); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestNewLines(t *testing.T) {
	cases := []struct {
		prev, cur, want []string
	}{
		{[]string{"a", "b", "c"}, []string{"a", "b", "c"}, nil},
		{[]string{"a", "b", "c"}, []string{"b", "c", "d", "e"}, []string{"d", "e"}},
		{[]string{"a", "b"}, []string{"x", "y"}, []string{"x", "y"}},
		{[]string{"a", "b"}, []string{"a", "b", "c"}, []string{"c"}},
	}
	for i, c := range cases {
		if got := newLines(c.prev, c.cur); len(got) != len(c.want) || (len(got) > 0 && !reflect.DeepEqual(got, c.want)) {
			t.Errorf("case %d: got %v want %v", i, got, c.want)
		}
	}
}

func TestConfigEdits(t *testing.T) {
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte("name: x\nservices:\n  web:\n    image: nginx\n"), &doc); err != nil {
		t.Fatal(err)
	}
	setKey(&doc, "config", "A", "1")
	setKey(&doc, "config", "B", "two")
	setKey(&doc, "secrets", "S", "hunter2")
	setKey(&doc, "config", "A", "3")
	out, _ := yaml.Marshal(&doc)
	var sp struct {
		Config  map[string]string `yaml:"config"`
		Secrets map[string]string `yaml:"secrets"`
	}
	if err := yaml.Unmarshal(out, &sp); err != nil {
		t.Fatal(err)
	}
	if sp.Config["A"] != "3" || sp.Config["B"] != "two" || sp.Secrets["S"] != "hunter2" {
		t.Fatalf("after set: %s", out)
	}
	if !removeKey(&doc, "config", "A") || removeKey(&doc, "config", "A") {
		t.Fatal("remove reported wrongly")
	}
	removeKey(&doc, "secrets", "S")
	out, _ = yaml.Marshal(&doc)
	if strings.Contains(string(out), "secrets") || !strings.Contains(string(out), "image: nginx") {
		t.Fatalf("an empty section should go, the rest stay: %s", out)
	}
}

func TestSimpleSpec(t *testing.T) {
	text, err := simpleSpec("shop", "web", "nginx", "", "", "", "shop.example.com", 80)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"name: shop", "image: nginx", "port: 80", "shop.example.com"} {
		if !strings.Contains(text, want) {
			t.Errorf("spec lacks %q:\n%s", want, text)
		}
	}
	text, _ = simpleSpec("api", "web", "", "https://github.com/me/api", "main", "", "", 0)
	if !strings.Contains(text, "repo: https://github.com/me/api") || !strings.Contains(text, "ref: main") || strings.Contains(text, "image:") {
		t.Errorf("git spec:\n%s", text)
	}
}

func TestClientSendsTokenAndReadsErrors(t *testing.T) {
	var gotAuth, gotType string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotType = r.Header.Get("Authorization"), r.Header.Get("Content-Type")
		switch r.URL.Path {
		case "/ok":
			_, _ = w.Write([]byte(`{"x":1}`))
		case "/denied":
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"not logged in"}`))
		default:
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":"the app is being deployed"}`))
		}
	}))
	defer srv.Close()
	c := newClient(srv.URL, "mk_abc")
	var out struct{ X int }
	if err := c.Do("POST", "/ok", nil, &out); err != nil || out.X != 1 {
		t.Fatalf("ok: %v %v", out, err)
	}
	if gotAuth != "Bearer mk_abc" || gotType != "application/json" {
		t.Fatalf("headers: %q %q (a bodyless POST must still say JSON)", gotAuth, gotType)
	}
	err := c.Do("GET", "/denied", nil, nil)
	if err == nil || !strings.Contains(err.Error(), "mk login") {
		t.Fatalf("401 should point at mk login: %v", err)
	}
	var ae *APIError
	err = c.Do("GET", "/busy", nil, nil)
	if e, ok := err.(*APIError); !ok || e.Status != http.StatusConflict || e.Msg != "the app is being deployed" {
		t.Fatalf("409: %v (%v)", err, ae)
	}
}

func TestFollowPrintsOnlyNewLog(t *testing.T) {
	var polls atomic.Int32
	logs := []string{"one\n", "one\ntwo\n", "one\ntwo\nthree\n"}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := int(polls.Add(1)) - 1
		j := Job{ID: 7, Status: "running", Log: logs[min(n, 2)]}
		if n >= 2 {
			j.Status = "succeeded"
		}
		_ = json.NewEncoder(w).Encode(j)
	}))
	defer srv.Close()
	var buf bytes.Buffer
	if err := newClient(srv.URL, "t").Follow(&buf, 7); err != nil {
		t.Fatal(err)
	}
	if buf.String() != "one\ntwo\nthree\n" {
		t.Fatalf("printed %q", buf.String())
	}

	failing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(Job{ID: 8, Status: "failed", Log: "boom", Error: "exit 1"})
	}))
	defer failing.Close()
	buf.Reset()
	err := newClient(failing.URL, "t").Follow(&buf, 8)
	if err == nil || !strings.Contains(err.Error(), "exit 1") || !strings.HasSuffix(buf.String(), "boom\n") {
		t.Fatalf("failed job: %v %q", err, buf.String())
	}
}

func TestConfigRoundTrip(t *testing.T) {
	t.Setenv("MK_CONFIG", filepath.Join(t.TempDir(), "sub", "config.json"))
	if got := loadConfig(); got != (Config{}) {
		t.Fatalf("empty: %v", got)
	}
	if err := saveConfig(Config{URL: "http://x", Token: "mk_t"}); err != nil {
		t.Fatal(err)
	}
	if got := loadConfig(); got.URL != "http://x" || got.Token != "mk_t" {
		t.Fatalf("loaded %v", got)
	}
	p, _ := configPath()
	if st, _ := os.Stat(p); st.Mode().Perm() != 0o600 {
		t.Fatalf("the token file is %v; it must be private", st.Mode().Perm())
	}
}

func TestHumanBytes(t *testing.T) {
	for in, want := range map[int64]string{500: "500 B", 2048: "2.0 KB", 5 << 20: "5.0 MB", 3 << 30: "3.0 GB"} {
		if got := humanBytes(in); got != want {
			t.Errorf("%d: %q want %q", in, got, want)
		}
	}
}

func TestSessionRelaysOutputAndExitStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer mk_t" || r.URL.Query().Get("pod") != "web-1" {
			http.Error(w, `{"error":"no"}`, http.StatusUnauthorized)
			return
		}
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		ctx := r.Context()
		_ = conn.Write(ctx, websocket.MessageBinary, []byte("hel"))
		_ = conn.Write(ctx, websocket.MessageBinary, []byte("lo\n"))
		_ = conn.Write(ctx, websocket.MessageText, []byte(`{"type":"exit","code":5}`))
		conn.Close(websocket.StatusNormalClosure, "")
	}))
	defer srv.Close()

	var out bytes.Buffer
	code, err := newClient(srv.URL, "mk_t").session("/x", url.Values{"pod": {"web-1"}}, false, false, &out)
	if err != nil || code != 5 || out.String() != "hello\n" {
		t.Fatalf("code=%d err=%v out=%q", code, err, out.String())
	}
	_, err = newClient(srv.URL, "wrong").session("/x", url.Values{"pod": {"web-1"}}, false, false, &out)
	if err == nil || !strings.Contains(err.Error(), "mk login") {
		t.Fatalf("a refused session should say why: %v", err)
	}
}

func TestWebSocketURL(t *testing.T) {
	c := newClient("https://mk.example.com", "t")
	if got := c.wsURL("/api/x", url.Values{"a": {"1"}}); got != "wss://mk.example.com/api/x?a=1" {
		t.Fatal(got)
	}
	if got := newClient("http://localhost:8080", "t").wsURL("/y", nil); got != "ws://localhost:8080/y" {
		t.Fatal(got)
	}
}
