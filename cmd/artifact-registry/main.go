package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"artifact-registry/internal/api"
	"artifact-registry/internal/app"
	"artifact-registry/internal/config"
	"artifact-registry/internal/database"
	"artifact-registry/internal/security"
	"artifact-registry/web"
)

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(1)
	}

	cmd := os.Args[1]
	fs := flag.NewFlagSet(cmd, flag.ExitOnError)
	cfgPath := fs.String("c", "", "путь к YAML-файлу конфигурации")
	_ = fs.Parse(os.Args[2:])

	switch cmd {
	case "version":
		fmt.Printf("artifact-registry %s\n", api.AppVersion)
	case "serve":
		runServe(*cfgPath)
	case "migrate":
		runMigrate(*cfgPath)
	case "reset-password":
		runResetPassword(*cfgPath)
	default:
		printUsage()
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Println("Artifact Registry — универсальный менеджер артефактов на Go")
	fmt.Println("Использование:")
	fmt.Println("  artifact-registry serve [-c config.yaml]           Запуск сервера и Web UI")
	fmt.Println("  artifact-registry migrate [-c config.yaml]         Применение миграций PostgreSQL")
	fmt.Println("  artifact-registry reset-password [-c config.yaml]  Сброс пароля admin (запись в admin.password)")
	fmt.Println("  artifact-registry version                          Вывод версии")
}

func runServe(cfgPath string) {
	cfg, err := config.Load(cfgPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "ошибка загрузки конфигурации: %v\n", err)
		os.Exit(1)
	}
	spaFS, err := web.DistFS()
	if err != nil {
		fmt.Fprintf(os.Stderr, "предупреждение: встроенный UI недоступен: %v\n", err)
	}

	application := app.New(cfg, spaFS)
	ctx := context.Background()
	if err := application.Lifecycle.StartAll(ctx); err != nil {
		application.Logger.Error("startup failed", "error", err)
		os.Exit(1)
	}

	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	sig := <-sigCh
	application.Logger.Info("shutdown signal received", "signal", sig.String())

	// Повторный сигнал завершает процесс немедленно, не дожидаясь ShutdownTimeout.
	go func() {
		sig2 := <-sigCh
		application.Logger.Warn("second shutdown signal received, forcing immediate exit", "signal", sig2.String())
		os.Exit(130)
	}()

	stopCtx, cancel := context.WithTimeout(context.Background(), cfg.Server.ShutdownTimeout)
	defer cancel()
	if err := application.Lifecycle.StopAll(stopCtx); err != nil {
		application.Logger.Error("graceful shutdown completed with errors", "error", err)
		os.Exit(1)
	}
	application.Logger.Info("artifact-registry stopped cleanly")
}

func runMigrate(cfgPath string) {
	cfg, err := config.Load(cfgPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "ошибка конфигурации: %v\n", err)
		os.Exit(1)
	}
	logger := app.NewLogger(cfg.Logging)
	ctx := context.Background()
	db, err := database.Connect(ctx, cfg.Database, logger)
	if err != nil {
		fmt.Fprintf(os.Stderr, "ошибка подключения к PostgreSQL: %v\n", err)
		os.Exit(1)
	}
	defer db.Close()
	if err := db.Migrate(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "ошибка миграции: %v\n", err)
		os.Exit(1)
	}
	fmt.Println("Миграции PostgreSQL успешно применены.")
}

func runResetPassword(cfgPath string) {
	cfg, err := config.Load(cfgPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "ошибка конфигурации: %v\n", err)
		os.Exit(1)
	}
	logger := app.NewLogger(cfg.Logging)
	ctx := context.Background()
	db, err := database.Connect(ctx, cfg.Database, logger)
	if err != nil {
		fmt.Fprintf(os.Stderr, "ошибка подключения к PostgreSQL: %v\n", err)
		os.Exit(1)
	}
	defer db.Close()

	newPass, err := security.GenerateRandomPassword(18)
	if err != nil {
		fmt.Fprintf(os.Stderr, "ошибка генерации пароля: %v\n", err)
		os.Exit(1)
	}
	hash, err := security.HashPassword(newPass)
	if err != nil {
		fmt.Fprintf(os.Stderr, "ошибка хэширования пароля: %v\n", err)
		os.Exit(1)
	}
	_, err = db.Pool.Exec(ctx, `UPDATE users SET password_hash = $1, must_change_password = TRUE, updated_at = NOW() WHERE username = 'admin'`, hash)
	if err != nil {
		fmt.Fprintf(os.Stderr, "ошибка сброса пароля admin: %v\n", err)
		os.Exit(1)
	}
	box, err := security.LoadOrCreateMasterKey(cfg.Security.MasterKey, cfg.Storage.DataDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "ошибка загрузки/создания master.key: %v\n", err)
		os.Exit(1)
	}
	sec := security.NewService(db, cfg.Security, cfg.Storage.DataDir, box, logger)
	if err := os.WriteFile(sec.AdminPasswordFilePath(), []byte(newPass+"\n"), 0o600); err != nil {
		fmt.Fprintf(os.Stderr, "ошибка сохранения нового пароля в %s: %v\n", sec.AdminPasswordFilePath(), err)
		os.Exit(1)
	}
	fmt.Printf("Пароль пользователя 'admin' сброшен и сохранён в %s\n", sec.AdminPasswordFilePath())
}
