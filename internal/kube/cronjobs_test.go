package kube

import (
	"strings"
	"testing"
	"time"
)

func TestParseAlertData(t *testing.T) {
	out := `{"items":[{"metadata":{"name":"web-1","namespace":"app-x","labels":{"minikloud.io/app":"x","minikloud.io/process":"web"}},"spec":{"nodeName":"n1","containers":[{"name":"web"}]},"status":{"phase":"Running"}}]}
@@cronjobs
{"items":[
 {"metadata":{"name":"db-backup","namespace":"app-x","labels":{"minikloud.io/app":"x"},"creationTimestamp":"2026-12-01T00:00:00Z"},
  "spec":{"schedule":"0 2 * * *","suspend":false},"status":{"lastSuccessfulTime":"2026-12-12T02:00:05Z"}},
 {"metadata":{"name":"cache-backup","namespace":"app-x","labels":{"minikloud.io/app":"x"},"creationTimestamp":"2026-12-10T00:00:00Z"},
  "spec":{"schedule":"0 3 * * 0","suspend":true},"status":{}}]}`
	pods, crons, err := ParseAlertData([]byte(out))
	if err != nil || len(pods) != 1 || pods[0].Name != "web-1" || len(crons) != 2 {
		t.Fatalf("%v %v %v", pods, crons, err)
	}
	db, cache := crons[0], crons[1]
	if db.App != "x" || db.Schedule != "0 2 * * *" || db.Suspended || !db.LastSuccess.Equal(time.Date(2026, 12, 12, 2, 0, 5, 0, time.UTC)) || db.Created.IsZero() {
		t.Fatalf("db: %+v", db)
	}
	if !cache.Suspended || !cache.LastSuccess.IsZero() {
		t.Fatalf("cache: %+v", cache)
	}
	// No CronJobs at all is not an error.
	if _, crons, err := ParseAlertData([]byte(`{"items":[]}` + "\n@@cronjobs\n")); err != nil || len(crons) != 0 {
		t.Fatalf("empty: %v %v", crons, err)
	}
	if _, _, err := ParseAlertData([]byte("not json")); err == nil {
		t.Fatal("garbage accepted")
	}
	if s := AlertsScript(); !strings.Contains(s, "get cronjobs -A -l minikloud.io/role=backup") || !strings.Contains(s, "@@cronjobs") {
		t.Fatalf("script:\n%s", s)
	}
}
