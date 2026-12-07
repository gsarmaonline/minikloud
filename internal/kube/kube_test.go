package kube

import "testing"

func TestParse(t *testing.T) {
	ws, err := Parse([]byte(`{"items":[
	 {"kind":"StatefulSet","metadata":{"name":"db","namespace":"b"},"spec":{"replicas":1},"status":{"readyReplicas":1}},
	 {"kind":"Deployment","metadata":{"name":"web","namespace":"b"},"spec":{},"status":{}},
	 {"kind":"DaemonSet","metadata":{"name":"agent","namespace":"a"},"status":{"desiredNumberScheduled":3,"numberReady":3}},
	 {"kind":"CronJob","metadata":{"name":"job","namespace":"b"},"spec":{"schedule":"* * * * *"},"status":{"lastScheduleTime":"2026-12-07T00:00:00Z"}},
	 {"kind":"Pod","metadata":{"name":"p","namespace":"b"}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(ws) != 4 {
		t.Fatalf("workloads: %+v", ws)
	}
	order := []string{"agent", "job", "web", "db"} // namespace, then kind: CronJob, Deployment, StatefulSet
	for i, name := range order {
		if ws[i].Name != name {
			t.Fatalf("order: %+v", ws)
		}
	}
	web := ws[2]
	if web.Desired != 1 || web.Ready != 0 || web.Healthy() {
		t.Fatalf("a deployment with no replica count is one desired pod: %+v", web)
	}
	if !ws[0].Healthy() || !ws[1].Healthy() || ws[1].Schedule != "* * * * *" || ws[1].LastRun == "" {
		t.Fatalf("daemonset and cronjob: %+v", ws)
	}
	if _, err := Parse([]byte("not json")); err == nil {
		t.Fatal("parsed garbage")
	}
}
