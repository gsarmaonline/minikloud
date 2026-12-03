// Package scan runs inventory scans on a schedule and on demand, one at a
// time, and persists their results.
package scan

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"minikloud/internal/inventory"
	"minikloud/internal/store"
)

const (
	TriggerScheduled = "scheduled"
	TriggerManual    = "manual"

	// scanTimeout bounds a single scan so a hung API call cannot block
	// every later scan.
	scanTimeout = 30 * time.Minute
)

// ErrRunning is returned by Trigger when a scan is already in progress.
var ErrRunning = errors.New("a scan is already running")

type Scanner interface {
	Scan(ctx context.Context) (inventory.ScanResult, error)
}

type Service struct {
	store    *store.Store
	scanner  Scanner
	logger   *slog.Logger
	interval time.Duration
	now      func() time.Time

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu      sync.Mutex
	running int64 // id of the running scan, 0 if none
}

// New creates a service. interval <= 0 disables scheduled scans.
func New(st *store.Store, scanner Scanner, logger *slog.Logger, interval time.Duration) *Service {
	ctx, cancel := context.WithCancel(context.Background())
	return &Service{
		store: st, scanner: scanner, logger: logger, interval: interval, now: time.Now,
		ctx: ctx, cancel: cancel,
	}
}

// Start cleans up scans interrupted by a previous run and starts the scheduler.
func (s *Service) Start(ctx context.Context) error {
	if err := s.store.FailRunningScans(ctx, s.now()); err != nil {
		return err
	}
	if s.interval > 0 {
		s.wg.Go(s.schedule)
	}
	return nil
}

// Stop cancels any running scan and waits for background work to finish.
func (s *Service) Stop() {
	s.cancel()
	s.wg.Wait()
}

// Running returns the id of the scan in progress, if any.
func (s *Service) Running() (int64, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running, s.running != 0
}

// Trigger starts a scan in the background and returns its record.
func (s *Service) Trigger(trigger string) (store.Scan, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.running != 0 {
		return store.Scan{}, ErrRunning
	}
	if s.ctx.Err() != nil {
		return store.Scan{}, s.ctx.Err()
	}
	sc, err := s.store.CreateScan(s.ctx, trigger, s.now())
	if err != nil {
		return store.Scan{}, err
	}
	s.running = sc.ID
	s.wg.Go(func() { s.run(sc.ID) })
	return sc, nil
}

func (s *Service) run(id int64) {
	defer func() {
		s.mu.Lock()
		s.running = 0
		s.mu.Unlock()
	}()

	ctx, cancel := context.WithTimeout(s.ctx, scanTimeout)
	defer cancel()
	log := s.logger.With("scan", id)
	log.Info("scan started")
	started := s.now()

	result, err := s.scanner.Scan(ctx)
	status := store.ScanSucceeded
	switch {
	case err != nil:
		status = store.ScanFailed
	case len(result.Succeeded) == 0 && len(result.Errors) > 0:
		status = store.ScanFailed
	case len(result.Errors) > 0:
		status = store.ScanPartial
	}

	// Use a fresh context so results are still recorded during shutdown.
	saveCtx, saveCancel := context.WithTimeout(context.Background(), time.Minute)
	defer saveCancel()

	if err == nil {
		if err = s.store.SaveResult(saveCtx, id, result, s.now()); err != nil {
			status = store.ScanFailed
		}
	}
	errMsg := ""
	if err != nil {
		errMsg = err.Error()
	}
	if ferr := s.store.FinishScan(saveCtx, id, status, result.AccountID, len(result.Resources),
		result.Errors, errMsg, s.now()); ferr != nil {
		log.Error("record scan result", "err", ferr)
	}
	log.Info("scan finished", "status", status, "resources", len(result.Resources),
		"collector_errors", len(result.Errors), "duration", s.now().Sub(started).Round(time.Millisecond), "err", errMsg)
}

// schedule triggers a scan every interval, starting from the last scan's
// start time so restarts do not cause an immediate rescan.
func (s *Service) schedule() {
	next := s.now()
	if last, err := s.lastStart(); err == nil {
		next = last.Add(s.interval)
	}
	for {
		timer := time.NewTimer(max(time.Until(next), 0))
		select {
		case <-s.ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		if _, err := s.Trigger(TriggerScheduled); err != nil && !errors.Is(err, ErrRunning) {
			s.logger.Error("scheduled scan", "err", err)
		}
		next = s.now().Add(s.interval)
	}
}

func (s *Service) lastStart() (time.Time, error) {
	scans, err := s.store.ListScans(s.ctx, 1)
	if err != nil || len(scans) == 0 {
		return time.Time{}, store.ErrNotFound
	}
	return scans[0].StartedAt, nil
}
