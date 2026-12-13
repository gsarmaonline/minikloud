package kube

import (
	"strings"
	"testing"
)

const podsJSON = `{"items":[
 {"metadata":{"name":"web-7d9-abc","labels":{"minikloud.io/process":"web"}},
  "spec":{"nodeName":"n1","containers":[{"name":"app"}]},
  "status":{"phase":"Running","startTime":"2026-12-08T10:00:00Z",
   "conditions":[{"type":"Ready","status":"True"}],
   "containerStatuses":[{"restartCount":0,"state":{"running":{}}}]}},
 {"metadata":{"name":"api-1","labels":{"minikloud.io/process":"api"}},
  "spec":{"nodeName":"n2","containers":[{"name":"app"}]},
  "status":{"phase":"Running","conditions":[{"type":"Ready","status":"False"}],
   "containerStatuses":[{"restartCount":4,"state":{"waiting":{"Reason":"CrashLoopBackOff"}},
     "lastState":{"terminated":{"Reason":"Error"}}}]}},
 {"metadata":{"name":"worker-1","labels":{"minikloud.io/process":"worker"}},
  "spec":{"containers":[{"name":"app"}]},
  "status":{"phase":"Running","conditions":[{"type":"Ready","status":"True"}],
   "containerStatuses":[{"restartCount":1,"state":{"running":{}},
     "lastState":{"terminated":{"Reason":"OOMKilled"}}}]}},
 {"metadata":{"name":"db-0","labels":{"minikloud.io/process":"db"}},
  "spec":{"containers":[{"name":"db"}]},
  "status":{"phase":"Pending","initContainerStatuses":[{"restartCount":0,"state":{"waiting":{"Reason":"PodInitializing"}}}]}}
]}`

func TestParsePods(t *testing.T) {
	out := podsJSON + "\n" + topMarker + "\nweb-7d9-abc   12m   34Mi\nworker-1 1   1Gi\nbad line\n"
	pods, err := ParsePods([]byte(out))
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]Pod{}
	var order []string
	for _, p := range pods {
		by[p.Name] = p
		order = append(order, p.Process)
	}
	if strings.Join(order, ",") != "api,db,web,worker" {
		t.Errorf("order = %v, want sorted by process", order)
	}
	if p := by["web-7d9-abc"]; !p.Ready || p.MilliCPU == nil || *p.MilliCPU != 12 || *p.MemoryBytes != 34<<20 || p.Node != "n1" {
		t.Errorf("web = %+v", p)
	}
	if p := by["api-1"]; p.Reason != "CrashLoopBackOff" || p.Restarts != 4 || p.Ready || p.MilliCPU != nil {
		t.Errorf("api = %+v, want crash loop, 4 restarts, no sample", p)
	}
	if p := by["worker-1"]; p.Reason != "OOMKilled" || *p.MilliCPU != 1000 || *p.MemoryBytes != 1<<30 {
		t.Errorf("worker = %+v, want OOMKilled and 1 core", p)
	}
	if p := by["db-0"]; p.Reason != "" || p.Phase != "Pending" {
		t.Errorf("db = %+v: PodInitializing is not a problem", p)
	}
}

func TestParsePodsWithoutMetrics(t *testing.T) {
	pods, err := ParsePods([]byte(podsJSON + "\n" + topMarker + "\n"))
	if err != nil || len(pods) != 4 {
		t.Fatalf("pods = %d, err = %v", len(pods), err)
	}
	for _, p := range pods {
		if p.MilliCPU != nil {
			t.Errorf("%s has a sample without metrics", p.Name)
		}
	}
}

func TestLogsScript(t *testing.T) {
	got, err := LogsScript("app-x", "web-1", "app", 50, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"-n app-x logs web-1", "--tail=50", "-c app", "--previous"} {
		if !strings.Contains(got, want) {
			t.Errorf("script %q lacks %q", got, want)
		}
	}
	if s, _ := LogsScript("app-x", "web-1", "", 99999, false); !strings.Contains(s, "--tail=200") {
		t.Errorf("an absurd tail is not reset: %q", s)
	}
	for _, bad := range []string{"web; rm -rf /", "Web", "", "a b", "$(x)"} {
		if _, err := LogsScript("app-x", bad, "", 10, false); err == nil {
			t.Errorf("pod name %q was accepted", bad)
		}
	}
	if _, err := LogsScript("app-x", "web-1", "a;b", 10, false); err == nil {
		t.Error("container name a;b was accepted")
	}
}

func TestLogsScriptSince(t *testing.T) {
	got, err := LogsScript("app-x", "web-1", "", 100, false, "15m")
	if err != nil || !strings.Contains(got, "--since=15m") {
		t.Fatalf("since: %q %v", got, err)
	}
	for _, bad := range []string{"15", "0m", "1d", "10m; reboot", "-5m", "m"} {
		if _, err := LogsScript("app-x", "web-1", "", 100, false, bad); err == nil {
			t.Errorf("since %q accepted", bad)
		}
	}
}

func TestExecArgsQuotesEveryWord(t *testing.T) {
	got, err := ExecArgs("app-x", "web-1", "app", []string{"sh", "-c", "echo 'hi'; rm -rf /"}, true, true)
	if err != nil {
		t.Fatal(err)
	}
	want := `-n app-x exec -i -t web-1 -c app -- 'sh' '-c' 'echo '\''hi'\''; rm -rf /'`
	if got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
	if got, _ := ExecArgs("app-x", "web-1", "", []string{"ls"}, false, false); strings.Contains(got, " -i") || strings.Contains(got, " -t") || strings.Contains(got, " -c") {
		t.Fatalf("plain: %s", got)
	}
	for name, f := range map[string]func() (string, error){
		"bad pod":       func() (string, error) { return ExecArgs("a", "web;1", "", []string{"ls"}, false, false) },
		"bad container": func() (string, error) { return ExecArgs("a", "web-1", "c;d", []string{"ls"}, false, false) },
		"no command":    func() (string, error) { return ExecArgs("a", "web-1", "", nil, false, false) },
		"nul":           func() (string, error) { return ExecArgs("a", "web-1", "", []string{"a\x00b"}, false, false) },
		"too many":      func() (string, error) { return ExecArgs("a", "web-1", "", make([]string, 65), false, false) },
	} {
		if _, err := f(); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}
