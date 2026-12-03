package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"minikloud/internal/awsscan"
	"minikloud/internal/config"
	"minikloud/internal/scan"
	"minikloud/internal/server"
	"minikloud/internal/store"
	"minikloud/web"
)

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))
	if err := run(logger); err != nil {
		logger.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run(logger *slog.Logger) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	st, err := store.Open(cfg.DBPath)
	if err != nil {
		return err
	}
	defer st.Close()

	scanner := awsscan.New(awsscan.Options{
		Profile: cfg.AWSProfile,
		RoleARN: cfg.AWSRoleARN,
		Regions: cfg.AWSRegions,
	})
	scans := scan.New(st, scanner, logger, cfg.ScanInterval)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := scans.Start(ctx); err != nil {
		return err
	}
	defer scans.Stop()

	srv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           server.New(cfg, server.Deps{Store: st, Scans: scans}, web.Dist(), logger),
		ReadHeaderTimeout: 10 * time.Second,
	}

	errc := make(chan error, 1)
	go func() {
		logger.Info("minikloud listening", "addr", cfg.Addr, "mode", cfg.Mode,
			"db", cfg.DBPath, "scan_interval", cfg.ScanInterval)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errc <- err
		}
	}()

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
}
