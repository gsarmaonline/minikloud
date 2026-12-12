package deploy

import (
	"encoding/base64"
	"minikloud/internal/kube"
	"strconv"
	"strings"
	"testing"
)

func TestBrowsePostgres(t *testing.T) {
	v, err := parsePostgres([]byte(`[{"schema":"public","name":"users","rows":3,"bytes":8192}]`+"\n"+
		`{"version":"PostgreSQL 16","size":1,"connections":1,"max_connections":100}`+"\n"+
		`[{"schema":"public","table":"users","name":"users_pkey","scans":4,"primary":true}]`), BrowseQuery{})
	if err != nil || len(v.Tables) != 1 || v.Tables[0].Name != "users" || v.PgStats == nil || len(v.Indexes) != 1 || v.Indexes[0].Table != "users" {
		t.Fatalf("tables: %+v %v", v, err)
	}
	out := "[\"id\",\"name\",\"bio\"]\n" +
		`{"columns":[{"name":"id","type":"integer","nullable":false,"default":null}],"indexes":[{"name":"users_pkey","def":"CREATE UNIQUE INDEX users_pkey ON public.users USING btree (id)","unique":true,"primary":true,"valid":true,"bytes":8192,"scans":7,"tup_read":9,"tup_fetch":9,"blks_hit":20,"blks_read":1}],"constraints":[],"stats":{"kind":"r","table_bytes":8192,"index_bytes":8192,"total_bytes":16384,"seq_scan":2,"idx_scan":7}}` + "\n" +
		`{"id":1,"name":"ann","bio":null}` + "\n" +
		`{"id":2,"name":"bob","bio":"` + strings.Repeat("x", 900) + `"}` + "\n" +
		`{"id":3,"name":"cy","bio":{"a":1}}` + "\n"
	v, err = parsePostgres([]byte(out), BrowseQuery{Table: "public.users", Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Rows) != 2 || !v.HasMore || *v.Rows[0][1] != "ann" || v.Rows[0][2] != nil || len(*v.Rows[1][2]) > maxCell+4 {
		t.Fatalf("rows: %+v", v)
	}
	if v.Meta == nil || len(v.Meta.Indexes) != 1 || v.Meta.Indexes[0].Scans != 7 || *v.Meta.Stats.SeqScan != 2 || v.Meta.Stats.Live != nil {
		t.Fatalf("meta: %+v", v.Meta)
	}
	if _, err := parsePostgres([]byte("ERROR:  relation does not exist\n"), BrowseQuery{Table: "public.nope"}); !IsBrowseError(err) {
		t.Fatalf("error: %v", err)
	}
}

func TestBrowsePostgresScript(t *testing.T) {
	for _, bad := range []string{"users", "public.users; drop table x", `public."users"`, "a.b.c", "public.", ".users", "pu blic.users"} {
		if _, err := postgresScript("shop", "db", BrowseQuery{Table: bad}); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
	s, err := postgresScript("shop", "db", BrowseQuery{Table: "public.users", Offset: 100, Limit: 10000})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"kubectl -n app-shop exec -i db-0 -c data", "default_transaction_read_only=on", `"public"."users" offset 100 limit 101`} {
		if !strings.Contains(s, want) {
			t.Errorf("script lacks %q:\n%s", want, s)
		}
	}
}

func TestBrowseRedis(t *testing.T) {
	v, err := parseRedis([]byte("@@size\n12\n\n@@scan\n[\"17\",[\"a\",\"b\"]]\n\n"), BrowseQuery{})
	if err != nil || *v.DBSize != 12 || v.Cursor != "17" || len(v.Keys) != 2 {
		t.Fatalf("keys: %+v %v", v, err)
	}
	v, _ = parseRedis([]byte("@@size\n1\n\n@@scan\n[\"0\",[\"a\"]]\n"), BrowseQuery{})
	if v.Cursor != "" {
		t.Errorf("finished scan has a cursor: %q", v.Cursor)
	}
	v, err = parseRedis([]byte("@@type\n\"hash\"\n\n@@ttl\n-1\n\n@@size\n2\n\n@@value\n[\"0\",[\"f\",\"1\",\"g\",\"2\"]]\n"), BrowseQuery{Key: "h"})
	if err != nil || v.Key.Type != "hash" || v.Key.Cut || len(v.Key.Value.([][2]any)) != 2 {
		t.Fatalf("hash: %+v %v", v.Key, err)
	}
	v, _ = parseRedis([]byte("@@type\n\"string\"\n\n@@ttl\n60\n\n@@size\n9000\n\n@@value\n\"abc\"\n"), BrowseQuery{Key: "s"})
	if v.Key.Value != "abc" || !v.Key.Cut || v.Key.TTL != 60 {
		t.Fatalf("string: %+v", v.Key)
	}
	if _, err := parseRedis([]byte("@@type\n\"none\"\n"), BrowseQuery{Key: "x"}); !IsBrowseError(err) {
		t.Errorf("missing key: %v", err)
	}
	s, err := redisScript("shop", "cache", BrowseQuery{Key: "it's"})
	if err != nil || !strings.Contains(s, `'it'\''s'`) || strings.Contains(strings.ToLower(s), "flushall") {
		t.Fatalf("script: %v\n%s", err, s)
	}
	if _, err := redisScript("shop", "cache", BrowseQuery{Cursor: "0; flushall"}); err == nil {
		t.Error("cursor accepted")
	}
}

func TestBrowseS3(t *testing.T) {
	list := `@@list
[{"Name":"b.txt","Size":3,"MimeType":"text/plain","ModTime":"2026-01-01T00:00:00Z","IsDir":false},
{"Name":"dir","Size":0,"MimeType":"inode/directory","IsDir":true}]`
	v, err := parseS3([]byte(list), "shop", BrowseQuery{Prefix: "/x/"})
	if err != nil || len(v.Objects) != 2 || !v.Objects[0].Dir || v.Prefix != "x" {
		t.Fatalf("list: %+v %v", v, err)
	}
	obj := func(body []byte, size int) string {
		return `@@meta
[{"Name":"a","Size":` + strings.TrimSpace(strings.Repeat(" ", 0)) + itoa(size) + `,"MimeType":"text/plain","IsDir":false}]
@@data
` + base64.StdEncoding.EncodeToString(body) + "\n"
	}
	v, err = parseS3([]byte(obj([]byte("hello\n"), 6)), "shop", BrowseQuery{Key: "a"})
	if err != nil || v.Object.Text != "hello\n" || v.Object.Binary || v.Object.Cut {
		t.Fatalf("text: %+v %v", v.Object, err)
	}
	v, _ = parseS3([]byte(obj([]byte{0x89, 'P', 'N', 'G', 0, 1}, 90000)), "shop", BrowseQuery{Key: "a"})
	if !v.Object.Binary || v.Object.Text != "" || !v.Object.Cut {
		t.Fatalf("binary: %+v", v.Object)
	}
	// A preview cut in the middle of a character is still text.
	v, _ = parseS3([]byte(obj([]byte("é")[:1], 2)), "shop", BrowseQuery{Key: "a"})
	if v.Object.Binary {
		t.Fatalf("cut character: %+v", v.Object)
	}
	for _, bad := range []string{"../x", "a/../b", "a\x00b"} {
		if _, err := s3Script("shop", "files", "shop", BrowseQuery{Key: bad}); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

func itoa(n int) string { return strconv.Itoa(n) }

func TestPodMeasures(t *testing.T) {
	i := func(n int64) *int64 { return &n }
	pods := []kube.Pod{
		{Name: "web-abc-1", App: "shop", Process: "web", Phase: "Running", Ready: true, MilliCPU: i(20), MemoryBytes: i(100)},
		{Name: "web-abc-2", App: "shop", Process: "web", Phase: "Running", Restarts: 2, MilliCPU: i(30), MemoryBytes: i(50)},
		{Name: "db-0", App: "shop", Process: "db", Phase: "Running", Ready: true, MilliCPU: i(5), MemoryBytes: i(900)},
		{Name: "db-backup-1", App: "shop", Process: "db-backup", Phase: "Succeeded"},
		{Name: "other-0", App: "ghost", Process: "x", Phase: "Running"},
	}
	got := podMeasures(pods, map[string]int64{"shop": 7})
	app, db := got["app:7"], got["attachment:7/db"]
	if app["cpu"] != 50 || app["mem"] != 150 || app["restarts"] != 2 || app["pods"] != 2 || app["ready"] != 1 {
		t.Errorf("app: %v", app)
	}
	if db["cpu"] != 5 || db["mem"] != 900 || db["pods"] != 1 {
		t.Errorf("db: %v", db)
	}
	if len(got) != 2 {
		t.Errorf("subjects: %v", got)
	}
}

func TestQuery(t *testing.T) {
	for sql, want := range map[string]bool{
		"select 1": true, "  SELECT 1": true, "-- hi\nwith a as (select 1) select * from a": true, "/* x */ (select 1)": true,
		"explain analyze select 1": true, "show all": true, "update t set a = 1": false, "insert into t values (1) returning id": false, "drop table t": false,
	} {
		if returnsRows(sql) != want {
			t.Errorf("returnsRows(%q) = %v", sql, !want)
		}
	}
	for _, bad := range []string{"", "  ", "select '\x00'", "select 1\nMK_SQL\n; drop table x", strings.Repeat("x", maxSQL+1)} {
		if _, _, err := postgresQuery("shop", "db", bad, false); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
	s, _, err := postgresQuery("shop", "db", "select 1", false)
	if err != nil || !strings.Contains(s, "default_transaction_read_only=on") || !strings.Contains(s, "--csv") {
		t.Fatalf("read script: %v\n%s", err, s)
	}
	s, rows, _ := postgresQuery("shop", "db", "update t set a = 1", true)
	if rows || strings.Contains(s, "read_only") || strings.Contains(s, "--csv") {
		t.Fatalf("write script:\n%s", s)
	}

	res, err := parseQuery([]byte("id,name\n1,ann\n2,@@NULL@@\n3,\"a,\nb\"\n\n@@EXIT 0"), true, 0)
	if err != nil || len(res.Rows) != 3 || *res.Rows[0][1] != "ann" || res.Rows[1][1] != nil || *res.Rows[2][1] != "a,\nb" {
		t.Fatalf("rows: %+v %v", res, err)
	}
	res, err = parseQuery([]byte("UPDATE 3\n\n@@EXIT 0"), false, 0)
	if err != nil || res.Text != "UPDATE 3" || res.Rows != nil {
		t.Fatalf("text: %+v %v", res, err)
	}
	if _, err := parseQuery([]byte("ERROR:  relation \"x\" does not exist\nLINE 1: select * from x\n\n@@EXIT 1"), true, 0); !IsBrowseError(err) || !strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("error: %v", err)
	}
	big := "n\n" + strings.Repeat("1\n", MaxQueryRows+5) + "\n@@EXIT 0"
	if res, _ := parseQuery([]byte(big), true, 0); len(res.Rows) != MaxQueryRows || !res.Truncated {
		t.Fatalf("cap: %d %v", len(res.Rows), res.Truncated)
	}
	if res, _ := parseQuery([]byte("n\n1\n2\n"), true, 0); !res.Truncated {
		t.Fatal("output cut by the size limit is not reported")
	}
}
