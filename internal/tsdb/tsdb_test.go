package tsdb

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeCluster struct {
	backend string // host:port of the stand-in VictoriaMetrics
	kubectl string // what kubectl answers
}

func (f fakeCluster) RunOnServer(_ context.Context, _ int64, _ string, log io.Writer) error {
	io.WriteString(log, f.kubectl)
	if strings.Contains(f.kubectl, "NotFound") {
		return io.ErrUnexpectedEOF
	}
	return nil
}

func (f fakeCluster) DialServer(ctx context.Context, _ int64, _ string) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, "tcp", f.backend)
}

func newVM(t *testing.T, h http.Handler, kubectl string, home bool) *VM {
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return New(fakeCluster{backend: srv.Listener.Addr().String(), kubectl: kubectl},
		func(context.Context) (int64, bool, error) { return 1, home, nil }, slog.New(slog.NewTextHandler(io.Discard, nil)))
}

func TestSubjects(t *testing.T) {
	for s, want := range map[string]bool{"node:2": true, "app:15": true, "attachment:5/db": true, "attachment:5": false, "node:2/x": false,
		"node:x": false, "volume:1": false, "attachment:5/DB": false, "app:1}": false, "": false} {
		if _, _, _, ok := ParseSubject(s); ok != want {
			t.Errorf("%q: %v", s, ok)
		}
	}
}

func TestPushAndRead(t *testing.T) {
	var mu sync.Mutex
	var pushed, queries []string
	vm := newVM(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/api/v1/import/prometheus":
			b, _ := io.ReadAll(r.Body)
			pushed = append(pushed, string(b))
			w.WriteHeader(http.StatusNoContent)
		case "/api/v1/query_range":
			r.ParseForm()
			queries = append(queries, r.Form.Get("query"))
			io.WriteString(w, `{"status":"success","data":{"resultType":"matrix","result":[
			 {"metric":{"id":"2"},"values":[[1700000000,"12.5"],[1700000300,"13"]]},
			 {"metric":{"id":"3"},"values":[[1700000000,"1"]]}]}}`)
		case "/health":
			io.WriteString(w, "OK")
		}
	}), "10.43.0.5", true)
	ctx := context.Background()

	at := time.UnixMilli(1700000123456)
	if err := vm.Add(ctx, "attachment", "5", "db", at, map[string]float64{"mem": 2048, "cpu": 8}); err != nil {
		t.Fatal(err)
	}
	want := "minikloud_cpu{kind=\"attachment\",id=\"5\",name=\"db\"} 8 1700000123456\nminikloud_mem{kind=\"attachment\",id=\"5\",name=\"db\"} 2048 1700000123456\n"
	if len(pushed) != 1 || pushed[0] != want {
		t.Fatalf("pushed %q", pushed)
	}

	got, err := vm.Query(ctx, Query{Kind: "node", IDs: []string{"2", "3"}, From: time.Unix(1700000000, 0), To: time.Unix(1700000600, 0), Step: 5 * time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 12 || got[0].Metric == "" || got[0].Points[0].V != 12.5 {
		t.Fatalf("series: %d %+v", len(got), got[0])
	}
	found := false
	for _, q := range queries {
		if q == `avg_over_time(minikloud_cpu{kind="node",id=~"2|3"}[300s])` {
			found = true
		}
	}
	if !found {
		t.Fatalf("queries: %q", queries)
	}
	if _, err := vm.Query(ctx, Query{Kind: "node", IDs: []string{`2"}or{x="`}}); err == nil {
		t.Error("an id with quotes was accepted")
	}
	if err := vm.Check(ctx, 1); err != nil {
		t.Error(err)
	}
}

func TestNoHomeAndNotInstalled(t *testing.T) {
	ctx := context.Background()
	none := newVM(t, http.NotFoundHandler(), "10.43.0.5", false)
	if err := none.Add(ctx, "node", "1", "", time.Now(), map[string]float64{"cpu": 1}); err != nil {
		t.Errorf("a push with nowhere to go is an error: %v", err)
	}
	if _, err := none.Query(ctx, Query{Kind: "node", IDs: []string{"1"}}); err != ErrNoHome {
		t.Errorf("query: %v", err)
	}
	missing := newVM(t, http.NotFoundHandler(), `Error from server (NotFound): services "victoria-metrics" not found`, true)
	if err := missing.Check(ctx, 1); err == nil || !strings.Contains(err.Error(), "turn it on") {
		t.Errorf("check: %v", err)
	}
}
