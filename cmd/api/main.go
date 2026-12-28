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
	"strconv"
	"syscall"
	"time"

	"github.com/yeremi777/fund-storage/docs"
	"github.com/yeremi777/fund-storage/internal/audit"
	"github.com/yeremi777/fund-storage/internal/auth"
	"github.com/yeremi777/fund-storage/internal/config"
	"github.com/yeremi777/fund-storage/internal/database"
	"github.com/yeremi777/fund-storage/internal/deposits"
	"github.com/yeremi777/fund-storage/internal/httpx"
	"github.com/yeremi777/fund-storage/internal/ledger"
	"github.com/yeremi777/fund-storage/internal/outflows"
	"github.com/yeremi777/fund-storage/internal/rates"
	"github.com/yeremi777/fund-storage/internal/settings"
	"github.com/yeremi777/fund-storage/internal/status"
)

func main() {
	if err := run(); err != nil {
		slog.Error("api failed", "reason", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load(os.LookupEnv)
	if err != nil {
		return err
	}
	ctx := context.Background()
	pool, err := database.Open(ctx, cfg.Database.DSN())
	if err != nil {
		return err
	}
	defer pool.Close()
	checkCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	err = database.CheckPoolMigrations(checkCtx, pool)
	cancel()
	if err != nil {
		return err
	}
	accounts := auth.NewRepository(pool)
	adminCtx, adminCancel := context.WithTimeout(ctx, 10*time.Second)
	adminExists, err := accounts.AdminExists(adminCtx)
	adminCancel()
	if err != nil {
		return fmt.Errorf("check admin: %w", err)
	}
	if !adminExists {
		slog.Warn("no admin exists, run: make seed name=admin")
	}
	authHandler := auth.NewHandler(accounts, cfg.JWTSecret)
	depositHandler := deposits.NewHandler(deposits.NewRepository(pool), authHandler.Require, authHandler.RequireAdmin)
	outflowHandler := outflows.NewHandler(outflows.NewRepository(pool), authHandler.Require, authHandler.RequireAdmin)
	ratesHandler := rates.NewHandler(rates.NewRepository(pool), authHandler.Require, authHandler.RequireAdmin)
	settingsHandler := settings.NewHandler(settings.NewRepository(pool), authHandler.Require, authHandler.RequireAdmin)
	statusHandler := status.NewHandler(status.NewRepository(pool), authHandler.Require)
	auditHandler := audit.NewHandler(audit.NewRepository(pool), authHandler.RequireAdmin)
	ledgerHandler := ledger.NewHandler(ledger.NewRepository(pool), authHandler.Require)
	register := func(mux httpx.Mux) {
		authHandler.Register(mux)
		depositHandler.Register(mux)
		outflowHandler.Register(mux)
		ratesHandler.Register(mux)
		settingsHandler.Register(mux)
		statusHandler.Register(mux)
		auditHandler.Register(mux)
		ledgerHandler.Register(mux)
	}
	addr := net.JoinHostPort(cfg.BindHost, strconv.Itoa(cfg.Port))
	srv := &http.Server{Addr: addr, Handler: httpx.Handler(pool, docs.Spec(), register), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second}
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("bind API: %w", err)
	}
	stop, stopCancel := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stopCancel()
	served := make(chan error, 1)
	go func() { served <- srv.Serve(listener) }()
	slog.Info("api listening", "url", "http://"+addr)
	select {
	case err = <-served:
		return err
	case <-stop.Done():
	}
	drain, drainCancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer drainCancel()
	if err = srv.Shutdown(drain); err != nil {
		return fmt.Errorf("shutdown: %w", err)
	}
	if err = <-served; !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	slog.Info("api stopped")
	return nil
}
