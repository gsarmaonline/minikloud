package scan

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"minikloud/internal/inventory"
	"minikloud/internal/store"
)

type fakeScanner struct {
	release chan struct{}
	result  inventory.ScanResult
	err     error
}

func (f *fakeScanner) Scan(ctx context.Context) (inventory.ScanResult, error) {
	if f.release != nil {
		select {
		case <-f.release:
		case <-ctx.Done():
			return inventory.ScanResult{}, ctx.Err()
		}
	}
	return f.result, f.err
}

func newService(t *testing.T, sc Scanner) (*Service, *store.Store) {
	t.Helper()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	svc := New(st, sc, slog.New(slog.NewTextHandler(io.Discard, nil)), 0)
	t.Cleanup(func() {
		svc.Stop()
		st.Close()
	})
	return svc, st
}

func waitIdle(t *testing.T, svc *Service) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, running := svc.Running(); !running {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("scan did not finish")
}

func TestTriggerPersistsResult(t *testing.T) {
	fake := &fakeScanner{release: make(chan struct{}), result: inventory.ScanResult{
		AccountID: "1",
		Resources: []inventory.Resource{{ARN: "a", AccountID: "1", Region: "us-east-1", Type: inventory.TypeVPC, Collector: "ec2", CollectorRegion: "us-east-1"}},
		Succeeded: []inventory.CollectorKey{{Collector: "ec2", Region: "us-east-1"}},
		Errors:    []inventory.CollectorError{{CollectorKey: inventory.CollectorKey{Collector: "rds", Region: "us-east-1"}, Error: "denied"}},
	}}
	svc, st := newService(t, fake)

	sc, err := svc.Trigger(TriggerManual)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Trigger(TriggerManual); !errors.Is(err, ErrRunning) {
		t.Fatalf("second trigger err = %v, want ErrRunning", err)
	}
	close(fake.release)
	waitIdle(t, svc)

	got, err := st.GetScan(context.Background(), sc.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != store.ScanPartial || got.ResourceCount != 1 || got.AccountID != "1" || len(got.Errors) != 1 {
		t.Fatalf("scan = %+v", got)
	}
	if _, total, _ := st.ListResources(context.Background(), store.ResourceFilter{}); total != 1 {
		t.Fatalf("resources = %d, want 1", total)
	}
}

func TestTriggerRecordsFailure(t *testing.T) {
	svc, st := newService(t, &fakeScanner{err: errors.New("no credentials")})
	sc, err := svc.Trigger(TriggerManual)
	if err != nil {
		t.Fatal(err)
	}
	waitIdle(t, svc)
	got, _ := st.GetScan(context.Background(), sc.ID)
	if got.Status != store.ScanFailed || got.Error != "no credentials" {
		t.Fatalf("scan = %+v", got)
	}
}
