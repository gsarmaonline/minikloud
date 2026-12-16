package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"minikloud/internal/backend"
	"minikloud/internal/cloud"
	"minikloud/internal/config"
	"minikloud/internal/deploy"
	"minikloud/internal/gitsync"
	"minikloud/internal/nodes"
	"minikloud/internal/platform"
	"minikloud/internal/secrets"
	"minikloud/internal/secretstore"
	"minikloud/internal/server"
	"minikloud/internal/store"
	"minikloud/internal/tfstate"
	"minikloud/internal/tsdb"
	"minikloud/site"
	"minikloud/web"
)

// version is set at build time (-ldflags "-X main.version=v1.2.3").
var version = "dev"

func main() {
	if len(os.Args) > 1 && (os.Args[1] == "--version" || os.Args[1] == "version") {
		fmt.Println("minikloud", version)
		return
	}
	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))
	if err := run(logger); err != nil {
		logger.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run(logger *slog.Logger) error {
	cfg := config.Load()
	logger.Info("starting", "version", version)

	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return err
	}
	st, err := store.Open(cfg.DBPath())
	if err != nil {
		return err
	}
	defer st.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	generated, err := server.EnsureAdmin(ctx, st, cfg.AdminUsername, cfg.AdminPassword)
	if err != nil {
		return err
	}
	if generated != "" {
		logger.Warn("created admin user with a generated password; change it or set MINIKLOUD_ADMIN_PASSWORD before first start",
			"username", cfg.AdminUsername, "password", generated)
	}

	signer, err := nodes.LoadOrCreateKey(cfg.SSHKeyPath())
	if err != nil {
		return err
	}
	box, err := secrets.LoadOrCreate(cfg.SecretKeyPath())
	if err != nil {
		return err
	}
	nm := nodes.NewManager(st, signer, box, logger)
	// Every cluster is reached through the backend of its kind.
	runner := backend.NewRouter(st, nm, map[string]backend.Runner{
		store.KindK3s:        nm,
		store.KindKubeconfig: backend.NewKubeconfig(st, box),
	})
	logger.Info("ssh identity", "fingerprint", nm.Fingerprint(), "path", cfg.SSHKeyPath())

	if err := st.FailInterruptedJobs(ctx); err != nil {
		return err
	}
	if err := st.FailInterruptedApps(ctx); err != nil {
		return err
	}

	de := deploy.NewEngine(st, runner, box, logger)
	go purgeExpiredSessions(ctx, st, logger)
	go de.RunAlerts(ctx, 2*time.Minute)
	go de.RunVerifier(ctx, 10*time.Minute)
	vm := tsdb.New(nm, st.MetricsHome, logger)
	nm.SetMetrics(vm)
	de.SetMetrics(vm)
	go de.RunUsage(ctx, time.Minute)
	go nm.Run(ctx, time.Minute)

	// New clusters at a provider Terraform has code for are managed with it
	// when terraform or tofu is installed; MINIKLOUD_TERRAFORM=off keeps it off.
	tf := cloud.FindTerraform(os.Getenv("MINIKLOUD_TERRAFORM"), filepath.Join(cfg.DataDir, "terraform"), tfstate.New(st, box))
	if tf != nil {
		logger.Info("cloud servers are managed with terraform", "binary", tf.Bin)
	}
	provisioner := cloud.NewProvisioner(st, nm, box).WithTerraform(tf)
	// Cloud servers are kept as they were asked for: retried when making them
	// failed, and looked at now and then.
	de.WithResources(provisioner.Resources())
	ss := secretstore.New(st, box).WithCluster(nm)
	de.WithSecrets(ss)
	go ss.Run(ctx, time.Minute, logger)
	go de.RunResourceChecks(ctx, time.Hour)
	go provisioner.Run(ctx, time.Minute)
	go provisioner.RunImports(ctx, time.Hour, func(err error) { logger.Warn("refresh cloud imports", "err", err) })

	pe := platform.NewEngine(st, runner, logger)
	gs := gitsync.New(st, de, pe, box, filepath.Join(cfg.DataDir, "gitsync"), nil, logger)
	go gs.Run(ctx, 2*time.Minute)

	srv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           server.New(cfg, st, nm, pe, de, box, provisioner, web.Dist(), site.FS, logger, server.WithGitSync(gs), server.WithMetrics(vm)),
		ReadHeaderTimeout: 10 * time.Second,
	}
	ln, err := net.Listen("tcp", cfg.Addr)
	if err != nil {
		return err
	}
	logger.Info("minikloud listening", "addr", ln.Addr().String(), "data_dir", cfg.DataDir)

	errc := make(chan error, 1)
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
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

func purgeExpiredSessions(ctx context.Context, st *store.Store, logger *slog.Logger) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := st.DeleteExpiredSessions(ctx); err != nil {
				logger.Error("purge expired sessions", "err", err)
			}
		}
	}
}
