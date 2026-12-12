package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"minikloud/internal/store"
	"minikloud/internal/tsdb"
)

// WithMetrics uses a VictoriaMetrics client that the caller also feeds.
func WithMetrics(v *tsdb.VM) Option { return func(s *Server) { s.tsdb = v } }

type series struct {
	Metric string       `json:"metric"`
	Label  string       `json:"label,omitempty"`
	Points []tsdb.Point `json:"points"`
}

type metricsView struct {
	From   int64    `json:"from"`
	To     int64    `json:"to"`
	Step   int64    `json:"step"`
	Series []series `json:"series"`
	// Error says why nothing could be read: no cluster keeps the
	// measurements, or its VictoriaMetrics does not answer.
	Error string `json:"error,omitempty"`
	// NoHome is true when the reason is that no cluster was chosen.
	NoHome bool `json:"no_home,omitempty"`
}

// ranges are the spans the page can ask for, and how coarse each one is, so a
// chart has a few hundred points whatever its span.
var ranges = map[string]struct{ span, step time.Duration }{
	"1h":  {time.Hour, time.Minute},
	"6h":  {6 * time.Hour, 2 * time.Minute},
	"24h": {24 * time.Hour, 5 * time.Minute},
	"7d":  {7 * 24 * time.Hour, 30 * time.Minute},
	"14d": {14 * 24 * time.Hour, time.Hour},
}

// metrics returns what was measured for a node, a cluster, an app or a data
// service of one: GET /api/metrics?subject=node:2&range=24h. A cluster has the
// series of each of its nodes, with the node's name as the label.
func (s *Server) metrics(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	rg, ok := ranges[q.Get("range")]
	if !ok {
		rg = ranges["24h"]
	}
	query, labels, err := s.metricQuery(r.Context(), q.Get("subject"))
	if err != nil {
		if errors.Is(err, errBadSubject) {
			writeError(w, http.StatusNotFound, err.Error())
			return
		}
		s.internalError(w, "metrics", err)
		return
	}
	to := time.Now()
	query.From, query.To, query.Step = to.Add(-rg.span), to, rg.step
	out := metricsView{From: query.From.Unix(), To: to.Unix(), Step: int64(rg.step / time.Second), Series: []series{}}
	if len(query.IDs) > 0 {
		ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
		defer cancel()
		got, err := s.tsdb.Query(ctx, query)
		if err != nil {
			out.Error, out.NoHome = err.Error(), errors.Is(err, tsdb.ErrNoHome)
			writeJSON(w, http.StatusOK, out)
			return
		}
		for _, g := range got {
			out.Series = append(out.Series, series{Metric: g.Metric, Label: labels[g.ID], Points: g.Points})
		}
		sort.SliceStable(out.Series, func(i, j int) bool {
			if out.Series[i].Metric != out.Series[j].Metric {
				return out.Series[i].Metric < out.Series[j].Metric
			}
			return out.Series[i].Label < out.Series[j].Label
		})
	}
	writeJSON(w, http.StatusOK, out)
}

// metricQuery says what a subject is made of: a cluster is its nodes, and a
// label names each.
func (s *Server) metricQuery(ctx context.Context, subject string) (tsdb.Query, map[string]string, error) {
	kind, rest, _ := strings.Cut(subject, ":")
	if kind == "cluster" {
		id, err := strconv.ParseInt(rest, 10, 64)
		if err != nil {
			return tsdb.Query{}, nil, errBadSubject
		}
		if _, err := s.store.Cluster(ctx, id); err != nil {
			return tsdb.Query{}, nil, errBadSubject
		}
		nodes, err := s.store.ListNodes(ctx)
		if err != nil {
			return tsdb.Query{}, nil, err
		}
		q := tsdb.Query{Kind: "node"}
		labels := map[string]string{}
		for _, n := range nodes {
			if n.ClusterID != nil && *n.ClusterID == id {
				nid := strconv.FormatInt(n.ID, 10)
				q.IDs = append(q.IDs, nid)
				labels[nid] = n.Name
			}
		}
		return q, labels, nil
	}
	k, id, name, ok := tsdb.ParseSubject(subject)
	if !ok {
		return tsdb.Query{}, nil, errBadSubject
	}
	n, _ := strconv.ParseInt(id, 10, 64)
	var err error
	if k == "node" {
		_, err = s.store.Node(ctx, n)
	} else {
		_, err = s.store.App(ctx, n)
	}
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return tsdb.Query{}, nil, errBadSubject
		}
		return tsdb.Query{}, nil, err
	}
	return tsdb.Query{Kind: k, IDs: []string{id}, Name: name}, map[string]string{}, nil
}

type subjectError string

func (e subjectError) Error() string { return string(e) }

const errBadSubject = subjectError("no such thing to measure")

type metricsHomeView struct {
	ClusterID   *int64 `json:"cluster_id"`
	ClusterName string `json:"cluster_name,omitempty"`
	// Error is set when the chosen cluster's VictoriaMetrics does not answer.
	Error string `json:"error,omitempty"`
}

func (s *Server) getMetricsHome(w http.ResponseWriter, r *http.Request) {
	id, ok, err := s.store.MetricsHome(r.Context())
	if err != nil {
		s.internalError(w, "metrics home", err)
		return
	}
	out := metricsHomeView{}
	if ok {
		out.ClusterID = &id
		if c, err := s.store.Cluster(r.Context(), id); err == nil {
			out.ClusterName = c.Name
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		if err := s.tsdb.Check(ctx, id); err != nil {
			out.Error = err.Error()
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// setMetricsHome chooses the cluster that keeps the measurements, and refuses
// one whose VictoriaMetrics does not answer.
func (s *Server) setMetricsHome(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ClusterID *int64 `json:"cluster_id"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<10)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.ClusterID != nil {
		if _, err := s.store.Cluster(r.Context(), *req.ClusterID); err != nil {
			writeError(w, http.StatusNotFound, "no such cluster")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		if err := s.tsdb.Check(ctx, *req.ClusterID); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	if err := s.store.SetMetricsHome(r.Context(), req.ClusterID); err != nil {
		s.internalError(w, "set metrics home", err)
		return
	}
	s.getMetricsHome(w, r)
}
