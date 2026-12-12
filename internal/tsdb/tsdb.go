// Package tsdb keeps minikloud's measurements in the VictoriaMetrics of a
// cluster: samples are pushed to it, and charts are read from it with
// PromQL. minikloud reaches it through the cluster's server node, like it
// reaches the web UIs of the platform, so nothing is exposed.
package tsdb

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	namespace = "victoria-metrics"
	service   = "victoria-metrics"
	port      = "8428"
	addrTTL   = 5 * time.Minute
)

// ErrNoHome is returned while no cluster has been chosen to keep measurements.
var ErrNoHome = errors.New("no cluster keeps the measurements yet: choose one in Settings")

// Cluster is what is needed of a cluster: to run a command on its server node
// and to open a connection from it.
type Cluster interface {
	RunOnServer(ctx context.Context, clusterID int64, script string, log io.Writer) error
	DialServer(ctx context.Context, clusterID int64, addr string) (net.Conn, error)
}

// Sink takes the measurements. A nil Sink is not used: callers check.
type Sink interface {
	Add(ctx context.Context, kind, id, name string, at time.Time, values map[string]float64) error
	Forget(ctx context.Context, kind, id string)
}

// Names are the measures of each kind of thing.
var Names = map[string][]string{
	"node":       {"cpu", "mem", "disk", "net_rx", "net_tx", "load"},
	"app":        {"cpu", "mem", "pods", "ready", "restarts"},
	"attachment": {"cpu", "mem", "pods", "ready", "restarts"},
}

// Point is one value at one time, in Unix seconds.
type Point struct {
	T int64   `json:"t"`
	V float64 `json:"v"`
}

// Series is one measure of one thing.
type Series struct {
	Metric string
	ID     string
	Points []Point
}

// Query asks for the measures of things of one kind, averaged over Step.
type Query struct {
	Kind     string
	IDs      []string
	Name     string // an attachment's name
	From, To time.Time
	Step     time.Duration
}

// ParseSubject splits "node:2", "app:5" or "attachment:5/db".
func ParseSubject(s string) (kind, id, name string, ok bool) {
	kind, rest, found := strings.Cut(s, ":")
	if !found || Names[kind] == nil {
		return "", "", "", false
	}
	id, name, _ = strings.Cut(rest, "/")
	if !digits.MatchString(id) || (kind == "attachment") != (name != "") || (name != "" && !label.MatchString(name)) {
		return "", "", "", false
	}
	return kind, id, name, true
}

var (
	digits = regexp.MustCompile(`^[0-9]{1,18}$`)
	label  = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$`)
)

// VM talks to the VictoriaMetrics of the home cluster.
type VM struct {
	cluster Cluster
	home    func(context.Context) (int64, bool, error)
	logger  *slog.Logger

	mu       sync.Mutex
	addrs    map[int64]cachedAddr
	clients  map[int64]*http.Client
	lastWarn time.Time
}

type cachedAddr struct {
	addr string
	at   time.Time
}

// New returns a VM. home says which cluster keeps the measurements.
func New(c Cluster, home func(context.Context) (int64, bool, error), logger *slog.Logger) *VM {
	return &VM{cluster: c, home: home, logger: logger, addrs: map[int64]cachedAddr{}, clients: map[int64]*http.Client{}}
}

func (v *VM) target(ctx context.Context) (int64, *http.Client, string, error) {
	id, ok, err := v.home(ctx)
	if err != nil {
		return 0, nil, "", err
	}
	if !ok {
		return 0, nil, "", ErrNoHome
	}
	addr, err := v.address(ctx, id)
	if err != nil {
		return 0, nil, "", err
	}
	return id, v.client(id), addr, nil
}

func (v *VM) address(ctx context.Context, cluster int64) (string, error) {
	v.mu.Lock()
	c, ok := v.addrs[cluster]
	v.mu.Unlock()
	if ok && time.Since(c.at) < addrTTL {
		return c.addr, nil
	}
	var out bytes.Buffer
	// The chart's Service is headless, with no address of its own: then the
	// pod behind it is the address, which a restart changes, and a failed
	// request makes this look again.
	script := fmt.Sprintf(`ip=$(kubectl -n %[1]s get service %[2]s -o jsonpath='{.spec.clusterIP}' </dev/null 2>&1) || { echo "$ip"; exit 1; }
if [ "$ip" = None ] || [ -z "$ip" ]; then
  ip=$(kubectl -n %[1]s get endpoints %[2]s -o jsonpath='{.subsets[0].addresses[0].ip}' </dev/null 2>/dev/null)
fi
echo "$ip"
`, namespace, service)
	if err := v.cluster.RunOnServer(ctx, cluster, script, &out); err != nil {
		if strings.Contains(out.String(), "NotFound") || strings.Contains(out.String(), "not found") {
			return "", errors.New("VictoriaMetrics is not turned on for that cluster: turn it on in the cluster's Platform tab")
		}
		return "", fmt.Errorf("find VictoriaMetrics: %w", err)
	}
	ip := strings.TrimSpace(out.String())
	if net.ParseIP(ip) == nil {
		return "", errors.New("VictoriaMetrics has no address yet")
	}
	addr := net.JoinHostPort(ip, port)
	v.mu.Lock()
	v.addrs[cluster] = cachedAddr{addr, time.Now()}
	v.mu.Unlock()
	return addr, nil
}

func (v *VM) client(cluster int64) *http.Client {
	v.mu.Lock()
	defer v.mu.Unlock()
	if c, ok := v.clients[cluster]; ok {
		return c
	}
	c := &http.Client{
		Timeout: 20 * time.Second,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
				return v.cluster.DialServer(ctx, cluster, addr)
			},
			MaxIdleConnsPerHost: 4,
			IdleConnTimeout:     60 * time.Second,
		},
	}
	v.clients[cluster] = c
	return c
}

func (v *VM) forget(cluster int64) {
	v.mu.Lock()
	delete(v.addrs, cluster)
	v.mu.Unlock()
}

func (v *VM) do(ctx context.Context, method, path string, q url.Values, body []byte) ([]byte, error) {
	cluster, client, addr, err := v.target(ctx)
	if err != nil {
		return nil, err
	}
	u := "http://" + addr + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, u, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		v.forget(cluster)
		return nil, fmt.Errorf("reach VictoriaMetrics: %w", err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if resp.StatusCode/100 != 2 {
		return nil, fmt.Errorf("VictoriaMetrics answered %d: %s", resp.StatusCode, strings.TrimSpace(firstLine(string(data))))
	}
	return data, nil
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}

// Check says whether a cluster's VictoriaMetrics answers.
func (v *VM) Check(ctx context.Context, cluster int64) error {
	addr, err := v.address(ctx, cluster)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/health", nil)
	if err != nil {
		return err
	}
	resp, err := v.client(cluster).Do(req)
	if err != nil {
		v.forget(cluster)
		return fmt.Errorf("reach VictoriaMetrics: %w", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("VictoriaMetrics answered %d", resp.StatusCode)
	}
	return nil
}

func labels(kind, id, name string) string {
	s := fmt.Sprintf(`kind="%s",id="%s"`, kind, id)
	if name != "" {
		s += fmt.Sprintf(`,name="%s"`, name)
	}
	return s
}

// Add pushes the values measured for one thing at one time.
func (v *VM) Add(ctx context.Context, kind, id, name string, at time.Time, values map[string]float64) error {
	if len(values) == 0 {
		return nil
	}
	if _, ok, _ := v.home(ctx); !ok {
		return nil // nowhere to keep them, and not an error
	}
	names := make([]string, 0, len(values))
	for m := range values {
		names = append(names, m)
	}
	sort.Strings(names)
	var b strings.Builder
	for _, m := range names {
		fmt.Fprintf(&b, "minikloud_%s{%s} %s %d\n", m, labels(kind, id, name), strconv.FormatFloat(values[m], 'g', -1, 64), at.UnixMilli())
	}
	if _, err := v.do(ctx, http.MethodPost, "/api/v1/import/prometheus", nil, []byte(b.String())); err != nil {
		v.mu.Lock()
		quiet := time.Since(v.lastWarn) < 10*time.Minute
		if !quiet {
			v.lastWarn = time.Now()
		}
		v.mu.Unlock()
		if !quiet {
			v.logger.Warn("keep measurements", "err", err)
		}
		return err
	}
	return nil
}

// Forget deletes what was measured for a thing, and for what is under it.
func (v *VM) Forget(ctx context.Context, kind, id string) {
	if !digits.MatchString(id) || Names[kind] == nil {
		return
	}
	match := fmt.Sprintf(`{kind="%s",id="%s"}`, kind, id)
	if kind == "app" { // its data services go with it
		match = fmt.Sprintf(`{kind=~"app|attachment",id="%s"}`, id)
	}
	_, _ = v.do(ctx, http.MethodPost, "/api/v1/admin/tsdb/delete_series", url.Values{"match[]": {match}}, nil)
}

type rangeResponse struct {
	Status string `json:"status"`
	Error  string `json:"error"`
	Data   struct {
		Result []struct {
			Metric map[string]string `json:"metric"`
			Values [][2]any          `json:"values"`
		} `json:"result"`
	} `json:"data"`
}

// Query reads the measures of the things asked for.
func (v *VM) Query(ctx context.Context, q Query) ([]Series, error) {
	names := Names[q.Kind]
	if names == nil || len(q.IDs) == 0 {
		return nil, fmt.Errorf("nothing to measure")
	}
	for _, id := range q.IDs {
		if !digits.MatchString(id) {
			return nil, fmt.Errorf("bad id %q", id)
		}
	}
	if q.Name != "" && !label.MatchString(q.Name) {
		return nil, fmt.Errorf("bad name %q", q.Name)
	}
	if q.Step < time.Minute {
		q.Step = time.Minute
	}
	sel := fmt.Sprintf(`kind="%s",id=~"%s"`, q.Kind, strings.Join(q.IDs, "|"))
	if q.Name != "" {
		sel += fmt.Sprintf(`,name="%s"`, q.Name)
	}
	type result struct {
		series []Series
		err    error
	}
	results := make([]result, len(names))
	var wg sync.WaitGroup
	for i, m := range names {
		wg.Add(1)
		go func() {
			defer wg.Done()
			expr := fmt.Sprintf(`avg_over_time(minikloud_%s{%s}[%ds])`, m, sel, int(q.Step.Seconds()))
			data, err := v.do(ctx, http.MethodPost, "/api/v1/query_range", url.Values{
				"query": {expr},
				"start": {strconv.FormatInt(q.From.Unix(), 10)},
				"end":   {strconv.FormatInt(q.To.Unix(), 10)},
				"step":  {strconv.Itoa(int(q.Step.Seconds()))},
			}, nil)
			if err != nil {
				results[i].err = err
				return
			}
			var r rangeResponse
			if err := json.Unmarshal(data, &r); err != nil || r.Status != "success" {
				results[i].err = fmt.Errorf("unreadable answer from VictoriaMetrics")
				return
			}
			for _, res := range r.Data.Result {
				s := Series{Metric: m, ID: res.Metric["id"]}
				for _, p := range res.Values {
					t, _ := p[0].(float64)
					str, _ := p[1].(string)
					f, err := strconv.ParseFloat(str, 64)
					if err != nil {
						continue
					}
					s.Points = append(s.Points, Point{T: int64(t), V: f})
				}
				results[i].series = append(results[i].series, s)
			}
		}()
	}
	wg.Wait()
	var out []Series
	for _, r := range results {
		if r.err != nil {
			return nil, r.err
		}
		out = append(out, r.series...)
	}
	return out, nil
}
