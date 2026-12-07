package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/gofrs/flock"
	"github.com/gotd/td/telegram"
	"github.com/joho/godotenv"
	"gorm.io/gorm"
	"teletransfer/internal/api"
	"teletransfer/internal/telegrammanager"
	"teletransfer/internal/transfer"
	"teletransfer/internal/web"
)

func env(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}

func loadKey(path string) ([]byte, error) {
	key, err := os.ReadFile(path)
	if err == nil {
		if len(key) != 32 {
			return nil, errors.New("data key must be 32 bytes")
		}
		return key, nil
	}
	if !os.IsNotExist(err) {
		return nil, err
	}
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	key = make([]byte, 32)
	if _, err = rand.Read(key); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if os.IsExist(err) {
		return loadKey(path)
	}
	if err != nil {
		return nil, err
	}
	if _, err = f.Write(key); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return nil, err
	}
	if closeErr != nil {
		return nil, closeErr
	}
	return key, nil
}

// prepareTemp clears only this application's named temporary artifacts while
// the database lock ensures another server is not using them.
func prepareTemp(dbPath string) (string, error) {
	parent, err := filepath.Abs(filepath.Dir(dbPath))
	if err != nil {
		return "", err
	}
	parent, err = filepath.EvalSymlinks(parent)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(parent, filepath.Base(dbPath)+".tmp")
	if err = os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return "", errors.New("temporary directory must be a real directory")
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", err
	}
	if filepath.Clean(resolved) != filepath.Clean(dir) {
		return "", errors.New("unexpected temporary directory path")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), "teletransfer-") {
			continue
		}
		target := filepath.Join(dir, entry.Name())
		if filepath.Dir(target) != dir {
			return "", errors.New("invalid temporary artifact path")
		}
		if err = os.RemoveAll(target); err != nil {
			return "", err
		}
	}
	return dir, nil
}

func run(ctx context.Context) error {
	if err := godotenv.Load(); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("load .env: %w", err)
	}
	dbPath := env("DATABASE_PATH", "data/teletransfer.db")
	if err := os.MkdirAll(filepath.Dir(dbPath), 0700); err != nil {
		return err
	}
	lock := flock.New(dbPath + ".lock")
	acquired, err := lock.TryLock()
	if err != nil {
		return fmt.Errorf("database lock: %w", err)
	}
	if !acquired {
		return errors.New("another TeleTransfer instance is using this database")
	}
	defer lock.Unlock()
	tempDir, err := prepareTemp(dbPath)
	if err != nil {
		return fmt.Errorf("prepare temporary storage: %w", err)
	}
	keyPath := env("DATA_KEY_FILE", "data/key")
	if _, err := os.Stat(keyPath); os.IsNotExist(err) {
		if info, dbErr := os.Stat(dbPath); dbErr == nil && info.Size() > 0 {
			return errors.New("data key is missing for an existing database")
		}
	}
	key, err := loadKey(keyPath)
	if err != nil {
		return fmt.Errorf("load data key: %w", err)
	}
	if err = os.MkdirAll(filepath.Dir(dbPath), 0700); err != nil {
		return err
	}
	db, err := gorm.Open(sqlite.Open(dbPath+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)"), &gorm.Config{})
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		return err
	}
	sqlDB.SetMaxOpenConns(1)
	defer sqlDB.Close()
	store, err := transfer.NewSecureStore(db, key)
	if err != nil {
		return err
	}
	sessionPath := env("SESSION_FILE", "data/telegram.session")
	client, err := telegram.ClientFromEnvironment(telegram.Options{SessionStorage: &telegrammanager.EncryptedStorage{Path: sessionPath, Key: key}})
	if err != nil {
		return errors.New("invalid Telegram configuration; check APP_ID and APP_HASH")
	}
	manager := telegrammanager.New(client)
	worker := transfer.NewWorker(store, manager)
	worker.SetTempDir(tempDir)
	server, err := api.New(store, manager, worker, db, os.Getenv("WEB_PASSWORD"))
	if err != nil {
		return err
	}
	if err := server.SetWebOrigin(os.Getenv("WEB_ORIGIN")); err != nil {
		return err
	}
	static, err := web.Handler(os.Getenv("WEB_DIR"))
	if err != nil {
		return err
	}
	workCtx, cancelWork := context.WithCancel(ctx)
	var group sync.WaitGroup
	group.Add(3)
	go func() {
		defer group.Done()
		if err := manager.Run(workCtx); err != nil && workCtx.Err() == nil {
			slog.Error("Telegram client stopped", "error", err)
		}
	}()
	go func() { defer group.Done(); worker.Run(workCtx) }()
	go func() {
		defer group.Done()
		if err := server.RunMonitor(workCtx, filepath.Dir(dbPath)); err != nil {
			slog.Error("monitor stopped", "error", err)
		}
	}()
	defer func() { cancelWork(); group.Wait() }()
	httpServer := &http.Server{Addr: env("LISTEN_ADDR", "127.0.0.1:8080"), Handler: server.Router(static), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = httpServer.Shutdown(shutdown)
	}()
	slog.Info("TeleTransfer listening", "address", httpServer.Addr)
	err = httpServer.ListenAndServe()
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil {
		slog.Error("TeleTransfer stopped", "error", err)
		os.Exit(1)
	}
}
