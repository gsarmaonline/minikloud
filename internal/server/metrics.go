package server

import (
	"context"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"minikloud/internal/store"
)

type series struct {
	Metric string        `json:"metric"`
	Label  string        `json:"label,omitempty"`
	Points []store.Point `json:"points"`
}

type metricsView struct {
	From   int64    `json:"from"`
	To     int64    `json:"to"`
	Step   int64    `json:"step"`
	Series []series `json:"series"`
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
	subjects, err := s.metricSubjects(r.Context(), q.Get("subject"))
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	to := time.Now()
	from := to.Add(-rg.span)
	out := metricsView{From: from.Unix(), To: to.Unix(), Step: int64(rg.step / time.Second), Series: []series{}}
	for _, sub := range subjects {
		got, err := s.store.Metrics(r.Context(), sub.key, from, to, out.Step)
		if err != nil {
			s.internalError(w, "metrics", err)
			return
		}
		names := make([]string, 0, len(got))
		for m := range got {
			names = append(names, m)
		}
		sort.Strings(names)
		for _, m := range names {
			out.Series = append(out.Series, series{Metric: m, Label: sub.label, Points: got[m]})
		}
	}
	writeJSON(w, http.StatusOK, out)
}

type metricSubject struct{ key, label string }

func (s *Server) metricSubjects(ctx context.Context, subject string) ([]metricSubject, error) {
	kind, rest, _ := strings.Cut(subject, ":")
	switch kind {
	case "node":
		id, err := strconv.ParseInt(rest, 10, 64)
		if err != nil {
			return nil, errBadSubject
		}
		if _, err := s.store.Node(ctx, id); err != nil {
			return nil, errBadSubject
		}
		return []metricSubject{{key: subject}}, nil
	case "app":
		id, err := strconv.ParseInt(rest, 10, 64)
		if err != nil {
			return nil, errBadSubject
		}
		if _, err := s.store.App(ctx, id); err != nil {
			return nil, errBadSubject
		}
		return []metricSubject{{key: subject}}, nil
	case "attachment":
		idText, name, _ := strings.Cut(rest, "/")
		id, err := strconv.ParseInt(idText, 10, 64)
		if err != nil || name == "" {
			return nil, errBadSubject
		}
		if _, err := s.store.App(ctx, id); err != nil {
			return nil, errBadSubject
		}
		return []metricSubject{{key: subject}}, nil
	case "cluster":
		id, err := strconv.ParseInt(rest, 10, 64)
		if err != nil {
			return nil, errBadSubject
		}
		if _, err := s.store.Cluster(ctx, id); err != nil {
			return nil, errBadSubject
		}
		nodes, err := s.store.ListNodes(ctx)
		if err != nil {
			return nil, err
		}
		var out []metricSubject
		for _, n := range nodes {
			if n.ClusterID != nil && *n.ClusterID == id {
				out = append(out, metricSubject{key: "node:" + strconv.FormatInt(n.ID, 10), label: n.Name})
			}
		}
		return out, nil
	}
	return nil, errBadSubject
}

type subjectError string

func (e subjectError) Error() string { return string(e) }

const errBadSubject = subjectError("no such thing to measure")
