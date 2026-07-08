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

	"plane/work-item-query/internal/config"
	"plane/work-item-query/internal/server"
	"plane/work-item-query/internal/store"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	}))

	cfg, err := config.Load()
	if err != nil {
		logger.Error("invalid configuration", "error", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	db, err := store.New(ctx, cfg.DatabaseURL)
	if err != nil {
		logger.Error("database connection failed", "error", err)
		os.Exit(1)
	}
	defer db.Close()

	if cfg.Mode == "dispatcher" {
		runDispatcher(ctx, db, logger, cfg.DispatcherBatchSize, cfg.DispatcherInterval)
		return
	}

	handler := server.New(server.Config{
		Store:             db,
		Logger:            logger,
		QueryTimeout:      cfg.QueryTimeout,
		MaxPageSize:       cfg.MaxPageSize,
		DefaultPageSize:   cfg.DefaultPageSize,
		DjangoInternalURL: cfg.DjangoInternalURL,
		HTTPClient:        &http.Client{Timeout: cfg.AuthTimeout},
		Storage: server.StorageConfig{
			AccessKeyID:   cfg.Storage.AccessKeyID,
			SecretKey:     cfg.Storage.SecretAccessKey,
			Bucket:        cfg.Storage.Bucket,
			Region:        cfg.Storage.Region,
			EndpointURL:   cfg.Storage.EndpointURL,
			UseMinio:      cfg.Storage.UseMinio,
			MinioSSL:      cfg.Storage.MinioEndpointSSL,
			SignedURLTTL:  cfg.Storage.SignedURLTTL,
			FileSizeLimit: cfg.Storage.FileSizeLimit,
		},
	})

	httpServer := &http.Server{
		Addr:              cfg.Addr,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
	}

	go func() {
		logger.Info("work item query service listening", "addr", cfg.Addr)
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("http server failed", "error", err)
			stop()
		}
	}()

	<-ctx.Done()

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		logger.Error("http server shutdown failed", "error", err)
		os.Exit(1)
	}
}

func runDispatcher(ctx context.Context, db *store.Store, logger *slog.Logger, batchSize int, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	logger.Info("work item dispatcher started", "batch_size", batchSize, "interval", interval.String())
	for {
		processed, err := db.DispatchMutationEvents(ctx, batchSize)
		if err != nil && !errors.Is(err, context.Canceled) {
			logger.Error("mutation dispatch failed", "error", err)
		}
		if processed > 0 {
			logger.Info("mutation events dispatched", "count", processed)
			continue
		}

		select {
		case <-ctx.Done():
			logger.Info("work item dispatcher stopping")
			return
		case <-ticker.C:
		}
	}
}
