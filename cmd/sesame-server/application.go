package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"usesesame.app/backend/internal/selfhost"
	"usesesame.app/backend/internal/selfhost/config"
	"usesesame.app/backend/internal/selfhost/console"
	"usesesame.app/backend/internal/selfhost/ops"
	"usesesame.app/backend/internal/selfhost/secrets"
	"usesesame.app/backend/internal/selfhost/server"
	"usesesame.app/backend/internal/selfhost/sqlitestore"
	"usesesame.app/backend/internal/selfhost/updates"
	"usesesame.app/backend/internal/syncsvc"
)

const maintenanceInterval = time.Hour

func databasePath(cfg config.Config) string {
	return filepath.Join(cfg.DataDir, ops.DatabaseName)
}

type storeMode int

const (
	storeServing storeMode = iota
	storeMutation
	storeReadOnly
	storeRecovery
)

func openStore(ctx context.Context, cfg config.Config, loaded *secrets.Secrets, mode storeMode) (*sqlitestore.Store, error) {
	options := sqlitestore.Options{
		Path:     databasePath(cfg),
		AdminKey: loaded.AdminEncryptionKey,
		Flags:    server.FlagDefinitions(),
	}
	switch mode {
	case storeServing, storeMutation:
		options.RequireRecovered = true
	case storeReadOnly:
		options.ReadOnly = true
	case storeRecovery:
		options.Preserve = true
	default:
		return nil, fmt.Errorf("unsupported database access mode %d", mode)
	}
	store, err := sqlitestore.Open(ctx, options)
	if errors.Is(err, selfhost.ErrSchemaTooNew) {
		return nil, fmt.Errorf("%s was written by a newer Sesame server and this one refuses to open it: %w", databasePath(cfg), err)
	}
	if errors.Is(err, selfhost.ErrRecoveryPending) {
		return nil, fmt.Errorf("%s holds a restored database that is waiting for local recovery approval; run sesame-server recover --status and then approve it with sesame-server recover --confirm <generation> [--retain-owner <id>] [--retain-device <id>]: %w", databasePath(cfg), err)
	}
	if errors.Is(err, selfhost.ErrRecoveryStateInvalid) {
		return nil, fmt.Errorf("%s has invalid recovery state and will not be opened: %w", databasePath(cfg), err)
	}
	if err != nil {
		return nil, fmt.Errorf("the database %s cannot be opened: %w", databasePath(cfg), err)
	}
	return store, nil
}

func buildApplication(ctx context.Context, input BuildInput) (*Application, error) {
	cfg, logger := input.Config, input.Logger
	options := []ops.Option{ops.WithVersion(input.Version), ops.WithLogger(logger)}
	if path, err := ops.PreMigration(ctx, cfg.DataDir, options...); err != nil {
		return nil, err
	} else if path != "" {
		logger.Info("Sesame wrote a backup before upgrading the database", "path", path)
	}
	store, err := openStore(ctx, cfg, input.Secrets, storeServing)
	if err != nil {
		return nil, err
	}
	if err := announceFirstSetup(ctx, store, cfg, logger); err != nil {
		store.Close()
		return nil, err
	}
	updateService, err := updates.New(updates.Options{
		Store:       store,
		Version:     input.Version,
		Keys:        cfg.Updates.Keys,
		FeedURL:     cfg.Updates.FeedURL,
		InstallKind: updates.DetectInstallKind(cfg.Updates.InstallKind, pathExists),
		Logger:      logger,
	})
	if err != nil {
		store.Close()
		return nil, fmt.Errorf("update checks cannot be set up: %w", err)
	}
	syncService, err := syncsvc.New(store.SyncStorage(), syncsvc.Config{ReceiptKey: input.Secrets.SigningKey})
	if err != nil {
		store.Close()
		return nil, fmt.Errorf("sync cannot be set up: %w", err)
	}
	handler := server.New(server.Config{
		Sync:           syncService,
		Store:          store,
		Version:        input.Version,
		Commit:         input.Commit,
		PublicURL:      cfg.PublicURL,
		TrustedProxies: cfg.TrustedProxies,
		SigningKey:     input.Secrets.SigningKey,
		IPPepper:       input.Secrets.IPPepper,
		Console:        console.FS(),
		Metrics:        cfg.Metrics,
		BackupInterval: cfg.BackupInterval,
		Warnings:       cfg.Warnings,
		Updates:        updateService,
	})
	backups := &ops.Runner{DataDir: cfg.DataDir, Interval: cfg.BackupInterval, Options: options, Recorder: store.RecordBackup, Failure: store.RecordBackupFailure, Logger: logger}
	return &Application{
		Handler: handler,
		Jobs: []func(context.Context){
			func(jobCtx context.Context) { _ = backups.Run(jobCtx) },
			func(jobCtx context.Context) { maintain(jobCtx, store, logger) },
			func(jobCtx context.Context) {
				syncsvc.RunMaintenance(jobCtx, syncService, syncsvc.DefaultMaintenanceInterval, nil)
			},
			updateService.Run,
		},
		Close: store.Close,
	}, nil
}

func pathExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func announceFirstSetup(ctx context.Context, store selfhost.Store, cfg config.Config, logger *slog.Logger) error {
	required, err := store.SetupRequired(ctx)
	if err != nil {
		return fmt.Errorf("the database could not tell whether setup is needed: %w", err)
	}
	if !required {
		return nil
	}
	issue, err := store.StartFirstSetup(ctx)
	if err != nil {
		return fmt.Errorf("the first setup link could not be created: %w", err)
	}
	logger.Info(fmt.Sprintf("Open %s/setup#token=%s to create the first owner", cfg.PublicURL.Origin, issue.Token), "expires", issue.ExpiresAt.UTC().Format(time.RFC3339))
	return nil
}

func maintain(ctx context.Context, store selfhost.Store, logger *slog.Logger) {
	run := func(runCtx context.Context) {
		if _, err := store.Maintain(runCtx); err != nil && runCtx.Err() == nil {
			logger.Warn("Sesame maintenance failed", "error", err)
		}
	}
	run(ctx)
	runEvery(ctx, maintenanceInterval, run)
}
