package server

import (
	"net/http"
	"strconv"
	"testing"
	"testing/fstest"

	"minikloud/internal/store"
)

func TestTerminalAndMetricsNeedALoginAndARealThing(t *testing.T) {
	h, st := newTestServer(t, fstest.MapFS{"index.html": {Data: []byte("x")}})
	for _, path := range []string{"/api/nodes/1/terminal", "/api/metrics?subject=node:1"} {
		if rec := do(h, "GET", path, ""); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s without a login: %d", path, rec.Code)
		}
	}
	cookie := login(t, h, st)
	if rec := do(h, "GET", "/api/nodes/99/terminal", "", cookie); rec.Code != http.StatusNotFound {
		t.Errorf("terminal of no node: %d %s", rec.Code, rec.Body)
	}
	for _, subject := range []string{"node:99", "node:x", "app:99", "attachment:1", "attachment:x/db", "volume:1", ""} {
		if rec := do(h, "GET", "/api/metrics?subject="+subject, "", cookie); rec.Code != http.StatusNotFound {
			t.Errorf("metrics of %q: %d %s", subject, rec.Code, rec.Body)
		}
	}
	n, err := st.CreateNode(t.Context(), store.Node{Name: "n1", Host: "10.0.0.1", Port: 22, Username: "root"})
	if err != nil {
		t.Fatal(err)
	}
	rec := do(h, "GET", "/api/metrics?subject=node:"+strconv.FormatInt(n.ID, 10)+"&range=1h", "", cookie)
	if rec.Code != http.StatusOK {
		t.Errorf("metrics of a node: %d %s", rec.Code, rec.Body)
	}
}

func TestExecRefusesBeforeOpeningAnything(t *testing.T) {
	h, st := newTestServer(t, fstest.MapFS{"index.html": {Data: []byte("x")}})
	if rec := do(h, "GET", "/api/apps/1/exec?pod=web-1&arg=ls", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("without a login: %d", rec.Code)
	}
	cookie := login(t, h, st)
	if rec := do(h, "GET", "/api/apps/99/exec?pod=web-1&arg=ls", "", cookie); rec.Code != http.StatusNotFound {
		t.Errorf("no such app: %d %s", rec.Code, rec.Body)
	}
	c, err := st.CreateCluster(t.Context(), "c1", "tok")
	if err != nil {
		t.Fatal(err)
	}
	app, err := st.CreateApp(t.Context(), "demo", c.ID, []byte("sealed"))
	if err != nil {
		t.Fatal(err)
	}
	id := strconv.FormatInt(app.ID, 10)
	for _, q := range []string{"pod=web%3B1&arg=ls", "pod=web-1", "pod=web-1&container=a%3Bb&arg=ls"} {
		if rec := do(h, "GET", "/api/apps/"+id+"/exec?"+q, "", cookie); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", q, rec.Code, rec.Body)
		}
	}
}
