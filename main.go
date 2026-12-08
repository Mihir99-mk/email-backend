package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/joho/godotenv"
	_ "modernc.org/sqlite"
)

const schema = `
CREATE TABLE IF NOT EXISTS inboxes (
	address TEXT PRIMARY KEY,
	token_hash BLOB NOT NULL UNIQUE,
	expires_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS inbox_expiry ON inboxes(expires_at);
CREATE TABLE IF NOT EXISTS messages (
	id INTEGER PRIMARY KEY,
	address TEXT NOT NULL REFERENCES inboxes(address) ON DELETE CASCADE,
	sender TEXT NOT NULL,
	subject TEXT NOT NULL,
	body TEXT NOT NULL,
	received_at INTEGER NOT NULL,
	digest BLOB NOT NULL,
	UNIQUE(address, digest)
);
CREATE INDEX IF NOT EXISTS inbox_messages ON messages(address, id DESC);
`

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	if err := godotenv.Load(); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("load .env: %w", err)
	}
	secret := os.Getenv("INBOUND_SECRET")
	if len(secret) < 32 {
		return errors.New("set INBOUND_SECRET to at least 32 bytes in .env or the process environment")
	}
	db, err := openDatabase(env("DB_PATH", "inboxflit.db"))
	if err != nil {
		return err
	}
	defer db.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	cleanup := func() {
		if _, err := db.ExecContext(ctx, "DELETE FROM inboxes WHERE expires_at <= ?", time.Now().Unix()); err != nil && ctx.Err() == nil {
			log.Printf("delete expired inboxes: %v", err)
		}
	}
	cleanup()
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				cleanup()
			}
		}
	}()

	app := &application{db: db, domain: env("MAIL_DOMAIN", "inboxflit.com"), secret: secret, frontendDir: os.Getenv("FRONTEND_DIR")}
	server := &http.Server{
		Addr: listenAddress(), Handler: app.routes(),
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second,
		WriteTimeout: 15 * time.Second, IdleTimeout: time.Minute,
	}
	serverDone := make(chan error, 1)
	go func() {
		log.Printf("listening on %s", server.Addr)
		serverDone <- server.ListenAndServe()
	}()
	select {
	case err := <-serverDone:
		stop()
		<-done
		return err
	case <-ctx.Done():
		<-done
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return server.Shutdown(shutdown)
	}
}

func env(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}

func listenAddress() string {
	if address := os.Getenv("LISTEN_ADDR"); address != "" {
		return address
	}
	if port := os.Getenv("PORT"); port != "" {
		return "0.0.0.0:" + port
	}
	return "127.0.0.1:8080"
}

func openDatabase(path string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}
