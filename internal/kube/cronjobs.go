package kube

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

const cronMarker = "@@cronjobs"

// AlertsScript prints what the alert check looks at: the pods of every app as
// JSON, a marker line, then the backup CronJobs of every app as JSON.
func AlertsScript() string {
	return AllPodsScript() + "echo " + cronMarker + `
kubectl get cronjobs -A -l minikloud.io/role=backup -o json </dev/null 2>"$err" || { tail -n 1 "$err"; exit 1; }
`
}

// CronJob is a scheduled backup of an app.
type CronJob struct {
	Name      string
	Namespace string
	App       string
	Schedule  string
	Suspended bool
	// Created is when the CronJob was made, LastSuccess when one of its Jobs
	// last finished well. LastSuccess is zero for a schedule that has not yet.
	Created     time.Time
	LastSuccess time.Time
}

type cronList struct {
	Items []struct {
		Metadata struct {
			Name              string            `json:"name"`
			Namespace         string            `json:"namespace"`
			Labels            map[string]string `json:"labels"`
			CreationTimestamp string            `json:"creationTimestamp"`
		} `json:"metadata"`
		Spec struct {
			Schedule string `json:"schedule"`
			Suspend  *bool  `json:"suspend"`
		} `json:"spec"`
		Status struct {
			LastSuccessfulTime string `json:"lastSuccessfulTime"`
		} `json:"status"`
	} `json:"items"`
}

// ParseAlertData reads the output of AlertsScript.
func ParseAlertData(out []byte) ([]Pod, []CronJob, error) {
	podPart, cronPart, _ := strings.Cut(string(out), "\n"+cronMarker+"\n")
	pods, err := ParsePods([]byte(podPart))
	if err != nil {
		return nil, nil, err
	}
	crons, err := parseCronJobs([]byte(cronPart))
	return pods, crons, err
}

func parseCronJobs(data []byte) ([]CronJob, error) {
	if strings.TrimSpace(string(data)) == "" {
		return nil, nil
	}
	var l cronList
	if err := json.Unmarshal(data, &l); err != nil {
		return nil, fmt.Errorf("read cronjobs: %w", err)
	}
	var out []CronJob
	for _, it := range l.Items {
		c := CronJob{Name: it.Metadata.Name, Namespace: it.Metadata.Namespace, App: it.Metadata.Labels["minikloud.io/app"],
			Schedule: it.Spec.Schedule, Suspended: it.Spec.Suspend != nil && *it.Spec.Suspend}
		c.Created, _ = time.Parse(time.RFC3339, it.Metadata.CreationTimestamp)
		c.LastSuccess, _ = time.Parse(time.RFC3339, it.Status.LastSuccessfulTime)
		out = append(out, c)
	}
	return out, nil
}
