package store

import (
	"context"
	"testing"
	"time"

	"minikloud/internal/inventory"
)

const acct = "123456789012"

func open(t *testing.T) *Store {
	t.Helper()
	s, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func res(arn, typ, region, collector string, rels ...inventory.Relation) inventory.Resource {
	return inventory.Resource{
		ARN: arn, AccountID: acct, Region: region, Service: "ec2", Type: typ,
		ResourceID: arn, Name: arn, State: "available",
		Tags:      map[string]string{"env": "dev"},
		Collector: collector, CollectorRegion: region,
		Data:      []byte(`{"k":1}`),
		Relations: rels,
	}
}

func save(t *testing.T, s *Store, now time.Time, result inventory.ScanResult) int64 {
	t.Helper()
	ctx := context.Background()
	sc, err := s.CreateScan(ctx, "manual", now)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SaveResult(ctx, sc.ID, result, now); err != nil {
		t.Fatal(err)
	}
	return sc.ID
}

func TestSaveResultUpsertsAndMarksDeleted(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	vpc := res("vpc-1", inventory.TypeVPC, "us-east-1", "ec2")
	sub := res("subnet-1", inventory.TypeSubnet, "us-east-1", "ec2",
		inventory.Relation{Target: "vpc-1", Kind: inventory.RelInVPC})
	db := res("db-1", inventory.TypeDBInstance, "us-east-1", "rds")
	save(t, s, t0, inventory.ScanResult{
		AccountID: acct,
		Resources: []inventory.Resource{vpc, sub, db},
		Succeeded: []inventory.CollectorKey{{Collector: "ec2", Region: "us-east-1"}, {Collector: "rds", Region: "us-east-1"}},
	})

	// Second scan: subnet is gone (ec2 succeeded), rds failed so db-1 must
	// not be marked deleted.
	t1 := t0.Add(time.Hour)
	save(t, s, t1, inventory.ScanResult{
		AccountID: acct,
		Resources: []inventory.Resource{vpc},
		Succeeded: []inventory.CollectorKey{{Collector: "ec2", Region: "us-east-1"}},
		Errors:    []inventory.CollectorError{{CollectorKey: inventory.CollectorKey{Collector: "rds", Region: "us-east-1"}, Error: "boom"}},
	})

	live, total, err := s.ListResources(ctx, ResourceFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if total != 2 || len(live) != 2 {
		t.Fatalf("live = %d (%+v), want vpc-1 and db-1", total, live)
	}
	got, err := s.GetResource(ctx, "subnet-1")
	if err != nil {
		t.Fatal(err)
	}
	if got.DeletedAt == nil || !got.DeletedAt.Equal(t1) {
		t.Fatalf("subnet deleted_at = %v, want %v", got.DeletedAt, t1)
	}
	v, err := s.GetResource(ctx, "vpc-1")
	if err != nil {
		t.Fatal(err)
	}
	if !v.FirstSeen.Equal(t0) || !v.LastSeen.Equal(t1) {
		t.Fatalf("vpc first/last = %v/%v", v.FirstSeen, v.LastSeen)
	}
	if string(v.Data) != `{"k":1}` || v.Tags["env"] != "dev" {
		t.Fatalf("vpc data/tags = %s / %v", v.Data, v.Tags)
	}
	// The deleted subnet no longer shows up as an incoming relation.
	if len(v.Related) != 0 {
		t.Fatalf("vpc related = %+v, want none", v.Related)
	}

	// Subnet comes back: deleted_at clears, first_seen is kept.
	t2 := t1.Add(time.Hour)
	save(t, s, t2, inventory.ScanResult{
		AccountID: acct,
		Resources: []inventory.Resource{vpc, sub},
		Succeeded: []inventory.CollectorKey{{Collector: "ec2", Region: "us-east-1"}},
	})
	got, _ = s.GetResource(ctx, "subnet-1")
	if got.DeletedAt != nil || !got.FirstSeen.Equal(t0) {
		t.Fatalf("subnet after return: deleted=%v first=%v", got.DeletedAt, got.FirstSeen)
	}
	if len(got.Related) != 1 || got.Related[0].Direction != "out" || !got.Related[0].Known {
		t.Fatalf("subnet related = %+v", got.Related)
	}
}

func TestListResourcesFilters(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	save(t, s, time.Now(), inventory.ScanResult{
		AccountID: acct,
		Resources: []inventory.Resource{
			res("vpc-a", inventory.TypeVPC, "us-east-1", "ec2"),
			res("vpc-b", inventory.TypeVPC, "eu-west-1", "ec2"),
			res("db_x", inventory.TypeDBInstance, "eu-west-1", "rds"),
		},
	})

	cases := []struct {
		name string
		f    ResourceFilter
		want int
	}{
		{"all", ResourceFilter{}, 3},
		{"region", ResourceFilter{Regions: []string{"eu-west-1"}}, 2},
		{"type", ResourceFilter{Types: []string{inventory.TypeVPC}}, 2},
		{"both", ResourceFilter{Regions: []string{"eu-west-1"}, Types: []string{inventory.TypeVPC}}, 1},
		{"query", ResourceFilter{Query: "vpc-"}, 2},
		{"query underscore is literal", ResourceFilter{Query: "vpc_a"}, 0},
		{"query underscore match", ResourceFilter{Query: "db_x"}, 1},
		{"tag query", ResourceFilter{Query: "dev"}, 3},
	}
	for _, tc := range cases {
		_, total, err := s.ListResources(ctx, tc.f)
		if err != nil {
			t.Fatal(err)
		}
		if total != tc.want {
			t.Errorf("%s: total = %d, want %d", tc.name, total, tc.want)
		}
	}

	page, total, _ := s.ListResources(ctx, ResourceFilter{Limit: 2, Offset: 2})
	if total != 3 || len(page) != 1 {
		t.Fatalf("page len=%d total=%d", len(page), total)
	}
}

func TestGraphAndStats(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	save(t, s, time.Now(), inventory.ScanResult{
		AccountID: acct,
		Resources: []inventory.Resource{
			res("vpc-1", inventory.TypeVPC, "us-east-1", "ec2"),
			res("i-1", inventory.TypeInstance, "us-east-1", "ec2",
				inventory.Relation{Target: "vpc-1", Kind: inventory.RelInVPC},
				inventory.Relation{Target: "sg-unknown", Kind: inventory.RelSecurityGroup}),
			res("vpc-2", inventory.TypeVPC, "eu-west-1", "ec2"),
		},
	})

	g, err := s.Graph(ctx, ResourceFilter{Regions: []string{"us-east-1"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(g.Nodes) != 2 || len(g.Edges) != 1 || g.Edges[0].Target != "vpc-1" {
		t.Fatalf("graph = %+v", g)
	}

	st, err := s.Stats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if st.Total != 3 || len(st.ByRegion) != 2 || st.ByType[0] != (Count{inventory.TypeVPC, 2}) {
		t.Fatalf("stats = %+v", st)
	}

	d, _ := s.GetResource(ctx, "i-1")
	var unknown bool
	for _, r := range d.Related {
		if r.ARN == "sg-unknown" && !r.Known {
			unknown = true
		}
	}
	if !unknown {
		t.Fatalf("expected unknown related sg, got %+v", d.Related)
	}
}

func TestScanLifecycle(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	if _, err := s.LastFinishedScan(ctx); err != ErrNotFound {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
	a, _ := s.CreateScan(ctx, "scheduled", now)
	errs := []inventory.CollectorError{{CollectorKey: inventory.CollectorKey{Collector: "s3", Region: "global"}, Error: "denied"}}
	if err := s.FinishScan(ctx, a.ID, ScanPartial, acct, 5, errs, "", now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	b, _ := s.CreateScan(ctx, "manual", now.Add(time.Hour))

	last, err := s.LastFinishedScan(ctx)
	if err != nil || last.ID != a.ID || last.ResourceCount != 5 || len(last.Errors) != 1 {
		t.Fatalf("last = %+v, err = %v", last, err)
	}

	if err := s.FailRunningScans(ctx, now.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	got, _ := s.GetScan(ctx, b.ID)
	if got.Status != ScanFailed || got.Error != "interrupted" {
		t.Fatalf("b = %+v", got)
	}
	list, _ := s.ListScans(ctx, 10)
	if len(list) != 2 || list[0].ID != b.ID {
		t.Fatalf("list = %+v", list)
	}
}
