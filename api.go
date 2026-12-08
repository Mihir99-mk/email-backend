package main

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const maxEmailBytes = 1 << 20

type application struct {
	db          *sql.DB
	domain      string
	secret      string
	frontendDir string
}

type message struct {
	ID         int64     `json:"id"`
	Sender     string    `json:"sender"`
	Subject    string    `json:"subject"`
	ReceivedAt time.Time `json:"receivedAt"`
}

func (a *application) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/inboxes", a.createInbox)
	mux.HandleFunc("GET /api/inbox", a.inboxDetails)
	mux.HandleFunc("GET /api/inbox/messages", a.messages)
	mux.HandleFunc("GET /api/inbox/messages/{id}", a.readMessage)
	mux.HandleFunc("POST /api/inbound", a.receive)
	if a.frontendDir != "" {
		mux.Handle("GET /assets/", http.FileServer(http.Dir(a.frontendDir)))
		mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
			http.ServeFile(w, r, filepath.Join(a.frontendDir, "index.html"))
		})
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		mux.ServeHTTP(w, r)
	})
}

func respond(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func problem(w http.ResponseWriter, status int) {
	respond(w, status, map[string]string{"error": http.StatusText(status)})
}

func internal(w http.ResponseWriter, err error) {
	log.Printf("request failed: %v", err)
	problem(w, http.StatusInternalServerError)
}

func (a *application) createInbox(w http.ResponseWriter, r *http.Request) {
	address := "flit-" + hex.EncodeToString(randomBytes(12)) + "@" + strings.ToLower(a.domain)
	token := base64.RawURLEncoding.EncodeToString(randomBytes(32))
	hash := sha256.Sum256([]byte(token))
	expires := time.Now().UTC().Truncate(time.Second).Add(24 * time.Hour)
	_, err := a.db.ExecContext(r.Context(), "INSERT INTO inboxes VALUES (?, ?, ?)", address, hash[:], expires.Unix())
	if err != nil {
		internal(w, err)
		return
	}
	respond(w, http.StatusCreated, map[string]any{"address": address, "token": token, "expiresAt": expires})
}

func (a *application) inboxDetails(w http.ResponseWriter, r *http.Request) {
	hash := sha256.Sum256([]byte(bearer(r)))
	var address string
	var expires int64
	err := a.db.QueryRowContext(r.Context(), "SELECT address, expires_at FROM inboxes WHERE token_hash = ? AND expires_at > ?",
		hash[:], time.Now().Unix()).Scan(&address, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		problem(w, http.StatusNotFound)
		return
	}
	if err != nil {
		internal(w, err)
		return
	}
	respond(w, http.StatusOK, map[string]any{"address": address, "expiresAt": time.Unix(expires, 0).UTC()})
}

func randomBytes(size int) []byte {
	value := make([]byte, size)
	rand.Read(value)
	return value
}

func bearer(r *http.Request) string {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		return ""
	}
	return token
}

func (a *application) messages(w http.ResponseWriter, r *http.Request) {
	before := int64(1<<63 - 1)
	if value := r.URL.Query().Get("before"); value != "" {
		var err error
		before, err = strconv.ParseInt(value, 10, 64)
		if err != nil || before <= 0 {
			problem(w, http.StatusBadRequest)
			return
		}
	}
	hash := sha256.Sum256([]byte(bearer(r)))
	rows, err := a.db.QueryContext(r.Context(), `
		SELECT m.id, m.sender, m.subject, m.received_at
		FROM inboxes i LEFT JOIN messages m ON i.address = m.address AND m.id < ?
		WHERE i.token_hash = ? AND i.expires_at > ?
		ORDER BY m.id DESC LIMIT 50`, before, hash[:], time.Now().Unix())
	if err != nil {
		internal(w, err)
		return
	}
	defer rows.Close()
	items := []message{}
	found := false
	for rows.Next() {
		found = true
		var id, timestamp sql.NullInt64
		var sender, subject sql.NullString
		if err := rows.Scan(&id, &sender, &subject, &timestamp); err != nil {
			internal(w, err)
			return
		}
		if id.Valid {
			items = append(items, message{id.Int64, sender.String, subject.String, time.Unix(timestamp.Int64, 0).UTC()})
		}
	}
	if err := rows.Err(); err != nil {
		internal(w, err)
		return
	}
	if !found {
		problem(w, http.StatusNotFound)
		return
	}
	respond(w, http.StatusOK, items)
}

func (a *application) readMessage(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		problem(w, http.StatusNotFound)
		return
	}
	hash := sha256.Sum256([]byte(bearer(r)))
	var result struct {
		message
		Body string `json:"body"`
	}
	var timestamp int64
	err = a.db.QueryRowContext(r.Context(), `
		SELECT m.id, m.sender, m.subject, m.received_at, m.body FROM messages m
		JOIN inboxes i ON m.address = i.address
		WHERE m.id = ? AND i.token_hash = ? AND i.expires_at > ?`, id, hash[:], time.Now().Unix()).
		Scan(&result.ID, &result.Sender, &result.Subject, &timestamp, &result.Body)
	if errors.Is(err, sql.ErrNoRows) {
		problem(w, http.StatusNotFound)
		return
	}
	if err != nil {
		internal(w, err)
		return
	}
	result.ReceivedAt = time.Unix(timestamp, 0).UTC()
	respond(w, http.StatusOK, result)
}

func (a *application) receive(w http.ResponseWriter, r *http.Request) {
	actual := sha256.Sum256([]byte(bearer(r)))
	expected := sha256.Sum256([]byte(a.secret))
	if subtle.ConstantTimeCompare(actual[:], expected[:]) != 1 {
		problem(w, http.StatusUnauthorized)
		return
	}
	address := strings.ToLower(r.Header.Get("X-Envelope-To"))
	var active bool
	err := a.db.QueryRowContext(r.Context(), "SELECT EXISTS(SELECT 1 FROM inboxes WHERE address = ? AND expires_at > ?)",
		address, time.Now().Unix()).Scan(&active)
	if err != nil {
		internal(w, err)
		return
	}
	if !active {
		problem(w, http.StatusNotFound)
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxEmailBytes))
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		problem(w, http.StatusRequestEntityTooLarge)
		return
	}
	if err != nil {
		problem(w, http.StatusBadRequest)
		return
	}
	sender, subject, body, err := parseEmail(raw)
	if err != nil {
		problem(w, http.StatusBadRequest)
		return
	}

	digest := sha256.Sum256(raw)
	now := time.Now().Unix()
	result, err := a.db.ExecContext(r.Context(), `
		INSERT INTO messages(address, sender, subject, body, received_at, digest)
		SELECT address, ?, ?, ?, ?, ? FROM inboxes WHERE address = ? AND expires_at > ?
		ON CONFLICT(address, digest) DO NOTHING`, sender, subject, body, now, digest[:], address, now)
	if err != nil {
		internal(w, err)
		return
	}
	if count, _ := result.RowsAffected(); count == 0 {
		// A duplicate delivery is successful, but an inbox may have expired during parsing.
		err = a.db.QueryRowContext(r.Context(), "SELECT EXISTS(SELECT 1 FROM inboxes WHERE address = ? AND expires_at > ?)",
			address, time.Now().Unix()).Scan(&active)
		if err != nil {
			internal(w, err)
			return
		}
		if !active {
			problem(w, http.StatusNotFound)
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}
