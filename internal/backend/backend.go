// Package backend is how the engines reach a cluster. They hand over a shell
// script that calls kubectl; the backend of the cluster's kind decides where
// it runs and what kubectl talks to.
package backend

import (
	"context"
	"fmt"
	"io"
	"time"

	"minikloud/internal/store"
)

// Runner runs a script against a cluster, streaming its output to log. The
// script calls kubectl, merges stderr into stdout, and on failure its last
// output line is the error.
type Runner interface {
	RunOnServer(ctx context.Context, clusterID int64, script string, log io.Writer) error
}

// Jobs runs a stored job: its output streams into the job's log, whatever
// cluster it works on.
type Jobs interface {
	RunJob(job store.Job, timeout time.Duration, fn func(context.Context, io.Writer) error, after func(context.Context, error))
}

// Router sends each script to the backend of its cluster's kind. It also
// runs jobs, which the engines need beside scripts.
type Router struct {
	Jobs
	store    *store.Store
	backends map[string]Runner
}

// NewRouter returns a Router over the backends, by cluster kind.
func NewRouter(st *store.Store, jobs Jobs, backends map[string]Runner) *Router {
	return &Router{Jobs: jobs, store: st, backends: backends}
}

// RunOnServer implements Runner.
func (r *Router) RunOnServer(ctx context.Context, clusterID int64, script string, log io.Writer) error {
	c, err := r.store.Cluster(ctx, clusterID)
	if err != nil {
		return err
	}
	b, ok := r.backends[c.Kind]
	if !ok {
		return fmt.Errorf("cluster %s has kind %q, which this minikloud cannot reach", c.Name, c.Kind)
	}
	return b.RunOnServer(ctx, clusterID, script, log)
}
