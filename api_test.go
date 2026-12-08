package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestInboxLifecycle(t *testing.T) {
	db, err := openDatabase(filepath.Join(t.TempDir(), "inboxflit.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	app := &application{db: db, domain: "inboxflit.test", secret: strings.Repeat("a", 32)}
	handler := app.routes()
	request := func(method, path, token, to, body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("X-Envelope-To", to)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s returned %d, want %d: %s", method, path, w.Code, status, w.Body)
		}
		return w
	}
	create := func() (address, token string) {
		t.Helper()
		result := request(http.MethodPost, "/api/inboxes", "", "", "", 201)
		var inbox struct{ Address, Token string }
		if err := json.Unmarshal(result.Body.Bytes(), &inbox); err != nil {
			t.Fatal(err)
		}
		if !strings.HasSuffix(inbox.Address, "@inboxflit.test") || inbox.Token == "" {
			t.Fatalf("invalid inbox response: %s", result.Body)
		}
		return inbox.Address, inbox.Token
	}

	address, token := create()
	_, otherToken := create()
	metadata := request(http.MethodGet, "/api/inbox", token, "", "", 200)
	var info struct{ Address, ExpiresAt string }
	if err := json.Unmarshal(metadata.Body.Bytes(), &info); err != nil || info.Address != address || info.ExpiresAt == "" {
		t.Fatalf("invalid inbox metadata: %s", metadata.Body)
	}
	request(http.MethodGet, "/api/inbox", address, "", "", 404)
	const list = "/api/inbox/messages"
	const item = list + "/1"
	const raw = "From: Sender <demo@example.com>\r\nSubject: =?UTF-8?Q?Hello_=E2=9C=93?=\r\n" +
		"Content-Type: text/html; charset=utf-8\r\n\r\n<head><style>hidden</style></head>" +
		"<body><p>Inbox &amp; test</p><script>hidden</script></body>"
	request(http.MethodPost, "/api/inbound", token, address, raw, 401)
	request(http.MethodPost, "/api/inbound", app.secret, "missing@inboxflit.test", raw, 404)
	request(http.MethodPost, "/api/inbound", app.secret, address, strings.Repeat("a", maxEmailBytes+1), 413)
	request(http.MethodGet, list, token, "", "", 200)
	for range 2 {
		request(http.MethodPost, "/api/inbound", app.secret, address, raw, 204)
	}
	result := request(http.MethodGet, list, token, "", "", 200)
	var messages []message
	if err := json.Unmarshal(result.Body.Bytes(), &messages); err != nil {
		t.Fatal(err)
	}
	if len(messages) != 1 || messages[0].Subject != "Hello ✓" {
		t.Fatalf("unexpected message list: %s", result.Body)
	}
	result = request(http.MethodGet, item, token, "", "", 200)
	var detail struct{ Body string }
	if err := json.Unmarshal(result.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.Body != "Inbox & test" {
		t.Fatalf("unexpected body: %q", detail.Body)
	}
	request(http.MethodGet, item, otherToken, "", "", 404)
	request(http.MethodGet, list, address, "", "", 404)
	if _, err := db.Exec("UPDATE inboxes SET expires_at = 0 WHERE address = ?", address); err != nil {
		t.Fatal(err)
	}
	request(http.MethodGet, "/api/inbox", token, "", "", 404)
	request(http.MethodGet, list, token, "", "", 404)
	request(http.MethodGet, item, token, "", "", 404)
	request(http.MethodPost, "/api/inbound", app.secret, address, raw, 404)
	if _, err := db.Exec("DELETE FROM inboxes WHERE expires_at = 0"); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM messages").Scan(&count); err != nil || count != 0 {
		t.Fatalf("expired inbox messages were not removed: count=%d, err=%v", count, err)
	}
}
