package deploy

import (
	"context"
	"fmt"
	"strings"
	"time"

	"minikloud/internal/kube"
	"minikloud/internal/spec"
	"minikloud/internal/store"
)

// staleAfter is how long a backup schedule may go without a success before
// something is wrong: twice its longest quiet stretch, and an hour for the
// backup itself to take.
func staleAfter(schedule string, from time.Time) (time.Duration, bool) {
	c, ok := spec.ParseCron(schedule)
	if !ok {
		return 0, false
	}
	gap, ok := c.LongestGap(from)
	if !ok {
		return 0, false
	}
	return 2*gap + time.Hour, true
}

// backupProblem says whether a backup CronJob has stopped doing its work. A
// failed run leaves a pod that the pod check tells about; this is for the
// backup that quietly does not happen: a suspended schedule, a cluster that
// was down over the night, a CronJob the scheduler lost.
func backupProblem(c kube.CronJob, now time.Time) (key, text string) {
	key = fmt.Sprintf("%s/%s/stale", c.Namespace, c.Name)
	what := strings.TrimSuffix(c.Name, "-backup")
	if c.Suspended {
		return key, fmt.Sprintf("app %s: the backup schedule of %s is suspended, so nothing is being backed up", c.App, what)
	}
	limit, ok := staleAfter(c.Schedule, now)
	if !ok {
		return "", ""
	}
	last, since := c.LastSuccess, "has not succeeded since"
	if last.IsZero() {
		last, since = c.Created, "has never succeeded; it was made"
	}
	if last.IsZero() || now.Sub(last) <= limit {
		return "", ""
	}
	return key, fmt.Sprintf("app %s: the backup of %s %s %s ago (schedule %q)", c.App, what, since, humanAge(now.Sub(last)), c.Schedule)
}

func humanAge(d time.Duration) string {
	switch {
	case d < 2*time.Hour:
		return fmt.Sprintf("%d minutes", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d hours", int(d.Hours()))
	default:
		return fmt.Sprintf("%d days", int(d.Hours()/24))
	}
}

// BackupWarnings says where the data of an app is at risk, for the page and
// the command line to show: a database that is not backed up, or whose backups
// are only on the cluster that holds it.
func (e *Engine) BackupWarnings(ctx context.Context, app store.App) ([]string, error) {
	s, err := e.Spec(app)
	if err != nil {
		return nil, err
	}
	if len(s.Attachments) == 0 {
		return nil, nil
	}
	cluster, err := e.store.Cluster(ctx, app.ClusterID)
	if err != nil {
		return nil, err
	}
	off, err := e.offsiteOf(cluster)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, name := range sortedKeys(s.Attachments) {
		a := s.Attachments[name]
		if !a.Engine.Provisionable() {
			continue
		}
		_, _, on := a.BackupPolicy()
		switch {
		case a.Engine == spec.EngineS3:
			out = append(out, fmt.Sprintf("%s: the files in this bucket are not backed up.", name))
		case !on:
			out = append(out, fmt.Sprintf("%s: scheduled backups are off, so nothing protects its data.", name))
		case off == nil:
			out = append(out, fmt.Sprintf("%s: its backups are kept on the cluster that holds the data. If the cluster is lost, so are they. Set up offsite backups for the cluster.", name))
		}
	}
	return out, nil
}

// StaleBackups says which attachments have no recent backup, from a listing
// of what is on the volumes, for an app deployed at since. A backup older than the schedule allows means the
// schedule is not producing them.
func StaleBackups(settings []BackupSetting, files []BackupFile, since, now time.Time) []string {
	newest := map[string]time.Time{}
	for _, f := range files {
		if f.TakenAt.After(newest[f.Attachment]) {
			newest[f.Attachment] = f.TakenAt
		}
	}
	var out []string
	for _, st := range settings {
		if !st.Enabled {
			continue
		}
		limit, ok := staleAfter(st.Schedule, now)
		if !ok {
			continue
		}
		t, have := newest[st.Attachment]
		switch {
		case !have:
			// A new database has had no night to be backed up in yet.
			if now.Sub(since) > limit {
				out = append(out, fmt.Sprintf("%s: there is no backup, though the app has run for %s.", st.Attachment, humanAge(now.Sub(since))))
			}
		case now.Sub(t) > limit:
			out = append(out, fmt.Sprintf("%s: the newest backup is %s old, but the schedule %q should make one at least every %s.", st.Attachment, humanAge(now.Sub(t)), st.Schedule, humanAge(limit)))
		}
	}
	return out
}
