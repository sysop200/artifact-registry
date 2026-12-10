package database

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"log/slog"
	"sync/atomic"

	"artifact-registry/internal/config"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// ErrReadOnlyFrozen возвращается при попытке записи, когда система переведена в режим Read-Only (Freeze).
var ErrReadOnlyFrozen = errors.New("system is in read-only (frozen) mode")

// FreezeGuard управляет флагом глобальной блокировки записи (Read-Only Freeze).
type FreezeGuard struct {
	frozen atomic.Bool
}

func (f *FreezeGuard) IsFrozen() bool {
	if f == nil {
		return false
	}
	return f.frozen.Load()
}

func (f *FreezeGuard) SetFrozen(v bool) {
	if f == nil {
		return
	}
	f.frozen.Store(v)
}

func (f *FreezeGuard) CheckWritable() error {
	if f != nil && f.frozen.Load() {
		return ErrReadOnlyFrozen
	}
	return nil
}

// DB оборачивает пул соединений PostgreSQL (pgx/v5) и FreezeGuard.
type DB struct {
	Pool   *pgxpool.Pool
	Freeze *FreezeGuard
	logger *slog.Logger
}

// Connect устанавливает пул соединений с PostgreSQL и проверяет доступность БД.
func Connect(ctx context.Context, cfg config.DatabaseConfig, logger *slog.Logger) (*DB, error) {
	poolCfg, err := pgxpool.ParseConfig(cfg.DSN)
	if err != nil {
		return nil, fmt.Errorf("parse database dsn: %w", err)
	}
	if cfg.MaxConns > 0 {
		poolCfg.MaxConns = cfg.MaxConns
	}
	if cfg.MinConns > 0 {
		poolCfg.MinConns = cfg.MinConns
	}
	if cfg.MaxConnLifetime > 0 {
		poolCfg.MaxConnLifetime = cfg.MaxConnLifetime
	}
	if cfg.MaxConnIdleTime > 0 {
		poolCfg.MaxConnIdleTime = cfg.MaxConnIdleTime
	}

	pool, err := pgxpool.NewWithConfig(ctx, poolCfg)
	if err != nil {
		return nil, fmt.Errorf("create pgx pool: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping postgresql: %w", err)
	}

	return &DB{
		Pool:   pool,
		Freeze: &FreezeGuard{},
		logger: logger,
	}, nil
}

// Migrate применяет все встроенные SQL-миграции через goose.
func (d *DB) Migrate(ctx context.Context) error {
	sqlDB := stdlib.OpenDBFromPool(d.Pool)
	defer func() { _ = sqlDB.Close() }()

	goose.SetBaseFS(migrationsFS)
	if err := goose.SetDialect("postgres"); err != nil {
		return fmt.Errorf("set goose dialect: %w", err)
	}
	if err := goose.UpContext(ctx, sqlDB, "migrations"); err != nil {
		return fmt.Errorf("run goose migrations: %w", err)
	}
	d.logger.Info("postgresql migrations applied successfully")
	return nil
}

// WithTx выполняет функцию внутри транзакции PostgreSQL с автоматическим откатом при ошибке.
func (d *DB) WithTx(ctx context.Context, fn func(tx pgx.Tx) error) error {
	tx, err := d.Pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if err := fn(tx); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit tx: %w", err)
	}
	return nil
}

// Ping проверяет соединение с PostgreSQL.
func (d *DB) Ping(ctx context.Context) error {
	return d.Pool.Ping(ctx)
}

// Close закрывает пул соединений.
func (d *DB) Close() {
	if d.Pool != nil {
		d.Pool.Close()
	}
}
