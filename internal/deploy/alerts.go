package deploy

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"minikloud/internal/kube"
	"minikloud/internal/store"
)

// AlertView is the alert setting of a cluster. The URL usually holds a
// token, so only its host is shown.
type AlertView struct {
	Enabled bool   `json:"enabled"`
	Host    string `json:"host,omitempty"`
}

func validAlertURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || len(raw) > 2000 {
		return nil, invalid("the alert URL must be an http or https address, such as a Slack incoming webhook")
	}
	return u, nil
}

func (e *Engine) alertURLOf(c store.Cluster) (string, error) {
	if len(c.AlertURL) == 0 {
		return "", nil
	}
	plain, err := e.box.Open(c.AlertURL)
	return string(plain), err
}

// Alerts returns whether alerts are on for a cluster.
func (e *Engine) Alerts(ctx context.Context, clusterID int64) (AlertView, error) {
	c, err := e.store.Cluster(ctx, clusterID)
	if err != nil {
		return AlertView{}, err
	}
	raw, err := e.alertURLOf(c)
	if err != nil || raw == "" {
		return AlertView{}, err
	}
	u, err := url.Parse(raw)
	if err != nil {
		return AlertView{}, err
	}
	return AlertView{Enabled: true, Host: u.Host}, nil
}

// SetAlerts sets the webhook alerts of a cluster go to. An empty URL turns
// them off.
func (e *Engine) SetAlerts(ctx context.Context, clusterID int64, raw string) (AlertView, error) {
	if _, err := e.store.Cluster(ctx, clusterID); err != nil {
		return AlertView{}, err
	}
	if raw == "" {
		return AlertView{}, e.store.SetClusterAlertURL(ctx, clusterID, nil)
	}
	u, err := validAlertURL(raw)
	if err != nil {
		return AlertView{}, err
	}
	sealed, err := e.box.Seal([]byte(raw))
	if err != nil {
		return AlertView{}, err
	}
	if err := e.store.SetClusterAlertURL(ctx, clusterID, sealed); err != nil {
		return AlertView{}, err
	}
	return AlertView{Enabled: true, Host: u.Host}, nil
}

// TestAlert sends a message to the cluster's webhook and reports what came
// back.
func (e *Engine) TestAlert(ctx context.Context, clusterID int64) error {
	c, err := e.store.Cluster(ctx, clusterID)
	if err != nil {
		return err
	}
	raw, err := e.alertURLOf(c)
	if err != nil {
		return err
	}
	if raw == "" {
		return &store.Precondition{Msg: "alerts are off for this cluster"}
	}
	return e.post(ctx, raw, fmt.Sprintf("minikloud: a test alert for cluster %s", c.Name))
}

// post sends a message as JSON. "text" is what Slack and Mattermost read,
// "content" is what Discord reads.
func (e *Engine) post(ctx context.Context, raw, text string) error {
	body, _ := json.Marshal(map[string]string{"text": text, "content": text})
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, raw, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := e.client.Do(req)
	if err != nil {
		// The URL holds a token and is part of the error text; show the host only.
		if u, perr := url.Parse(raw); perr == nil {
			return fmt.Errorf("could not reach %s: %s", u.Host, strings.ReplaceAll(err.Error(), raw, u.Host))
		}
		return fmt.Errorf("could not reach the alert URL")
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("the alert URL answered %s", resp.Status)
	}
	return nil
}

// notify tells a cluster's webhook, if it has one, without holding anything
// up. A failure is only logged: an alert must never fail the work it is about.
func (e *Engine) notify(clusterID int64, text string) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		c, err := e.store.Cluster(ctx, clusterID)
		if err != nil {
			return
		}
		raw, err := e.alertURLOf(c)
		if err != nil || raw == "" {
			return
		}
		if err := e.post(ctx, raw, text); err != nil {
			e.logger.Warn("send alert", "cluster", clusterID, "err", err)
		}
	}()
}

// problem is something wrong with a pod, tracked across checks.
type problem struct {
	cluster  int64
	text     string
	seen     int
	notified bool
	// once problems (a failed backup) are told a single time and have no
	// recovery message.
	once bool
}

// badReasons are the waiting reasons of a pod that will not come up by itself.
var badReasons = map[string]bool{
	"CrashLoopBackOff": true, "ImagePullBackOff": true, "ErrImagePull": true,
	"CreateContainerConfigError": true, "CreateContainerError": true, "InvalidImageName": true,
}

// failedBackupAge is how long a failed backup pod is still news. Older ones
// are left behind by the CronJob's history, and would be announced again after
// every restart of minikloud.
const failedBackupAge = 12 * time.Hour

func podProblem(p kube.Pod, now time.Time) (key, text string, once bool) {
	// A crashing container is "CrashLoopBackOff" while it waits and "Error" or
	// "OOMKilled" for the moment it runs, so the reason alone flips between
	// checks. Several restarts of a pod that has not given up are a crash loop.
	if p.Phase == "Running" && p.Restarts >= 3 && (p.Reason == "Error" || p.Reason == "OOMKilled") {
		p.Reason = "CrashLoopBackOff"
	}
	if badReasons[p.Reason] {
		return fmt.Sprintf("%s/%s/%s", p.Namespace, p.Process, p.Reason),
			fmt.Sprintf("app %s: %s is %s (pod %s)", p.App, p.Process, p.Reason, p.Name), false
	}
	// A scheduled backup that failed leaves its pod behind.
	if p.Phase == "Failed" && strings.HasSuffix(p.Process, "-backup") && recent(p.StartedAt, now, failedBackupAge) {
		return fmt.Sprintf("%s/%s", p.Namespace, p.Name),
			fmt.Sprintf("app %s: the backup %s failed (pod %s)", p.App, p.Process, p.Name), true
	}
	return "", "", false
}

func recent(started string, now time.Time, within time.Duration) bool {
	t, err := time.Parse(time.RFC3339, started)
	return err == nil && now.Sub(t) < within
}

// RunAlerts checks the pods of every cluster that has an alert webhook until
// ctx ends. A problem is told once it has been seen twice in a row, so a pod
// that is restarting after a deploy stays quiet, and once more when it is
// gone.
func (e *Engine) RunAlerts(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			e.checkPods(ctx)
		}
	}
}

func (e *Engine) checkPods(ctx context.Context) {
	clusters, err := e.store.ListClusters(ctx)
	if err != nil {
		e.logger.Warn("alerts: list clusters", "err", err)
		return
	}
	for _, c := range clusters {
		if len(c.AlertURL) == 0 || !c.Reachable() {
			e.forgetProblems(c.ID, nil, false)
			continue
		}
		cctx, cancel := context.WithTimeout(ctx, 40*time.Second)
		var out bytes.Buffer
		err := e.runner.RunOnServer(cctx, c.ID, kube.AlertsScript(), &out)
		cancel()
		if err != nil {
			continue // the cluster is down or busy; say nothing and look again
		}
		pods, crons, err := kube.ParseAlertData(out.Bytes())
		if err != nil {
			continue
		}
		e.updateProblems(c.ID, pods, crons...)
	}
}

func (e *Engine) updateProblems(clusterID int64, pods []kube.Pod, crons ...kube.CronJob) {
	current := map[string]problem{}
	now := time.Now()
	for _, p := range pods {
		if key, text, once := podProblem(p, now); key != "" {
			current[fmt.Sprintf("%d/%s", clusterID, key)] = problem{cluster: clusterID, text: text, once: once}
		}
	}
	for _, c := range crons {
		if key, text := backupProblem(c, now); key != "" {
			current[fmt.Sprintf("%d/%s", clusterID, key)] = problem{cluster: clusterID, text: text}
		}
	}
	var toSend []string
	e.mu.Lock()
	for key, cur := range current {
		st, ok := e.problems[key]
		if !ok {
			st = &problem{cluster: clusterID, text: cur.text, once: cur.once}
			e.problems[key] = st
		}
		st.seen++
		if !st.notified && (st.once || st.seen >= 2) {
			st.notified = true
			toSend = append(toSend, "⚠️ "+st.text)
		}
	}
	for key, st := range e.problems {
		if st.cluster != clusterID {
			continue
		}
		if _, ok := current[key]; !ok {
			if st.notified && !st.once {
				toSend = append(toSend, "✅ Recovered: "+st.text)
			}
			delete(e.problems, key)
		}
	}
	e.mu.Unlock()
	for _, text := range toSend {
		e.notify(clusterID, text)
	}
}

// forgetProblems drops what is tracked for a cluster that has no webhook, so
// turning alerts on later does not announce old problems as new.
func (e *Engine) forgetProblems(clusterID int64, _ []kube.Pod, _ bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for key, st := range e.problems {
		if st.cluster == clusterID {
			delete(e.problems, key)
		}
	}
}
