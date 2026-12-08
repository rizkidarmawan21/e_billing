package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
)

func integrationServer(t *testing.T, prism prismConfig) (*Server, *db.DB) {
	t.Helper()
	store, err := db.Open(db.Config{URL: "sqlite::memory:"}, sqlite.Driver)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	s, err := newServer(store, AccountConfig{}, prism)
	if err != nil {
		t.Fatal(err)
	}
	s.Now = func() time.Time { return time.Date(2026, 12, 8, 8, 0, 0, 0, time.UTC) }
	if err := s.setupSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	return s, store
}

func testLaravelHTTP(t *testing.T, s *Server, store *db.DB) *httptest.Server {
	t.Helper()
	app, err := laravel.New(s.options(config.ReadEnv(t.TempDir()), store))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { app.Close() })
	httpServer := httptest.NewServer(app)
	t.Cleanup(httpServer.Close)
	return httpServer
}

func fixtureExec(t *testing.T, database *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := database.ExecContext(t.Context(), query, args...); err != nil {
		t.Fatal(err)
	}
}

func TestPortBrowserWorkflowThroughLaravel(t *testing.T) {
	s, store := integrationServer(t, prismConfig{})
	db := s.DB
	password := randomKey()
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	legacyHash := "$2y$" + string(hash[4:])
	fixtureExec(t, db, "INSERT INTO users (name,email,password,role) VALUES ('Owner','owner@example.test',?,'owner'),('Admin','admin@example.test',?,'admin')", legacyHash, hash)
	fixtureExec(t, db, "INSERT INTO packages (nama_paket,kecepatan,harga) VALUES ('Paket Uji','30 Mbps',150000)")
	fixtureExec(t, db, "INSERT INTO customers (kode_pelanggan,nama,no_hp,alamat,package_id) VALUES ('TEST-01','Pelanggan Uji','','',1)")
	service := testLaravelHTTP(t, s, store)
	client := service.Client()
	client.Jar, err = cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	request := func(method, path string, form url.Values, status int) (string, string) {
		t.Helper()
		var body io.Reader
		if form != nil {
			body = strings.NewReader(form.Encode())
		}
		req, err := http.NewRequestWithContext(t.Context(), method, service.URL+path, body)
		if err != nil {
			t.Fatal(err)
		}
		if form != nil {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		data, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != status && !(status == http.StatusFound && method != http.MethodGet && resp.StatusCode == http.StatusSeeOther) {
			t.Fatalf("%s %s = %d, want %d (body length %d)", method, path, resp.StatusCode, status, len(data))
		}
		return string(data), resp.Header.Get("Location")
	}
	token := regexp.MustCompile(`name="_token" value="([^"]+)"`)
	getToken := func(page string) string {
		t.Helper()
		match := token.FindStringSubmatch(page)
		if len(match) < 2 {
			t.Fatal("CSRF field missing from page")
		}
		return match[1]
	}

	request("GET", "/up", nil, 200)
	request("GET", "/assets/bootstrap.min.css", nil, 200)
	request("GET", "/this-page-does-not-exist", nil, 404)
	_, redirect := request("GET", "/", nil, 302)
	if redirect != "/login" {
		t.Fatalf("root redirect = %q", redirect)
	}
	request("GET", "/api/migration/stats", nil, 401)
	apiSecret := randomKey()
	digest := sha256.Sum256([]byte(apiSecret))
	fixtureExec(t, db, `INSERT INTO personal_access_tokens (id, tokenable_type, tokenable_id, name, token)
		VALUES (1, ?, 1, 'Prism test', ?)`, `App\Models\User`, hex.EncodeToString(digest[:]))
	api, err := http.NewRequestWithContext(t.Context(), "GET", service.URL+"/api/migration/stats", nil)
	if err != nil {
		t.Fatal(err)
	}
	api.Header.Set("Authorization", "Bearer 1|"+apiSecret)
	apiResponse, err := client.Do(api)
	if err != nil {
		t.Fatal(err)
	}
	var stats map[string]json.RawMessage
	decodeErr := json.NewDecoder(apiResponse.Body).Decode(&stats)
	apiResponse.Body.Close()
	if apiResponse.StatusCode != 200 || decodeErr != nil || stats["customers"] == nil || stats["outbox_pending"] == nil {
		t.Fatalf("Sanctum-compatible stats = %d, decode error %v", apiResponse.StatusCode, decodeErr)
	}
	login, _ := request("GET", "/login", nil, 200)
	_, redirect = request("POST", "/login", url.Values{
		"_token": {getToken(login)}, "email": {"owner@example.test"}, "password": {password},
	}, 302)
	if redirect != "/owner/dashboard" {
		t.Fatalf("owner login redirect = %q", redirect)
	}
	page, _ := request("GET", "/packages", nil, 200)
	if !strings.Contains(page, "Paket Uji") {
		t.Fatal("seeded package missing from rendered list")
	}
	csrf := getToken(page)
	if _, redirect := request("POST", "/packages/1", url.Values{
		"_method": {"PUT"}, "_token": {csrf}, "nama_paket": {"Paket Baru"}, "kecepatan": {"30 Mbps"}, "harga": {"150000"},
	}, 302); redirect != "/packages" {
		t.Fatalf("package update redirect = %q", redirect)
	}
	request("POST", "/payments/generate-monthly", url.Values{"_token": {csrf}}, 302)
	request("POST", "/payments/generate-monthly", url.Values{"_token": {csrf}}, 302)
	var count int
	if err := db.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM payments").Scan(&count); err != nil || count != 1 {
		t.Fatalf("monthly generated %d invoices, error %v", count, err)
	}
	for _, path := range []string{"/owner/dashboard", "/owner/laporan", "/owner/monitoring", "/owner/admin", "/customers", "/customers/1", "/payments", "/payments/unpaid", "/payments/paid", "/profile"} {
		request("GET", path, nil, 200)
	}
	request("POST", "/logout", url.Values{"_token": {csrf}}, 302)
	login, _ = request("GET", "/login", nil, 200)
	request("POST", "/login", url.Values{
		"_token": {getToken(login)}, "email": {"admin@example.test"}, "password": {password},
	}, 302)
	request("GET", "/owner/admin", nil, 403)
	request("GET", "/payments/unpaid", nil, 200)
}

func TestPrismTransactionSignatureBaselineAndRetry(t *testing.T) {
	key, secret := randomKey(), randomKey()
	var mu sync.Mutex
	var received []prismEvent
	reject := true
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-API-Key") != key {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.Method == "GET" && r.URL.Path == "/api/sync/stats" {
			writeJSON(w, 200, map[string]any{"counts": map[string]int{"package": 1, "customer": 0, "payment": 0}})
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write(body)
		if r.Method != "POST" || r.URL.Path != "/api/sync/events" ||
			r.Header.Get("X-Signature") != hex.EncodeToString(mac.Sum(nil)) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var input struct{ Events []prismEvent }
		if err := json.NewDecoder(bytes.NewReader(body)).Decode(&input); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		received = append(received, input.Events...)
		results := make([]map[string]bool, len(input.Events))
		for i := range results {
			results[i] = map[string]bool{"ok": !reject}
		}
		reject = false
		writeJSON(w, 200, map[string]any{"results": results})
	}))
	defer target.Close()

	s, _ := integrationServer(t, prismConfig{Enabled: true, URL: target.URL, APIKey: key, Secret: secret})
	ctx := t.Context()
	insert := func(ctx context.Context, db *sql.DB, commit bool) {
		t.Helper()
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		if _, err := tx.ExecContext(ctx, "INSERT INTO packages (id,nama_paket,kecepatan,harga) VALUES (12,'Wi-Fi ø速 20','20 Mbps',150000)"); err != nil {
			t.Fatal(err)
		}
		if err := s.syncChange(ctx, tx, "package", "created", 12); err != nil {
			t.Fatal(err)
		}
		if commit {
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
		}
	}
	insert(ctx, s.DB, false)
	var count int
	if err := s.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM sync_outbox").Scan(&count); err != nil || count != 0 {
		t.Fatalf("rollback left %d outbox events, error %v", count, err)
	}
	insert(ctx, s.DB, true)
	if result, err := s.drainPrism(ctx, "worker-a"); result || err == nil {
		t.Fatalf("rejected event result %t, error %v", result, err)
	}
	if result, err := s.drainPrism(ctx, "worker-b"); result || err != nil {
		t.Fatalf("retry backoff result %t, error %v", result, err)
	}
	initial := s.Now()
	s.Now = func() time.Time { return initial.Add(time.Minute) }
	if result, err := s.drainPrism(ctx, "worker-b"); !result || err != nil {
		t.Fatalf("retry result %t, error %v", result, err)
	}
	if err := s.syncBaseline(ctx); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(received) != 3 {
		t.Fatalf("received %d events, want 3", len(received))
	}
	for _, event := range received {
		var data struct{ Code, Harga string }
		if err := json.Unmarshal(event.Data, &data); err != nil {
			t.Fatal(err)
		}
		if event.ID != "package:12" || data.Code != "WIFI20012" || data.Harga != "150000.00" {
			t.Fatal("invalid Prism event compatibility")
		}
	}
}

func TestPrismExhaustedEventKeepsEntityOrder(t *testing.T) {
	events := make(chan string, 3)
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input struct{ Events []prismEvent }
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil || len(input.Events) != 1 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		events <- input.Events[0].ID
		writeJSON(w, 200, map[string]any{"results": []map[string]bool{{"ok": true}}})
	}))
	defer target.Close()
	s, _ := integrationServer(t, prismConfig{Enabled: true, URL: target.URL, APIKey: randomKey(), Secret: randomKey()})
	for i, row := range []struct{ oldID, attempts int }{{1, 3}, {1, 0}, {2, 0}} {
		fixtureExec(t, s.DB, `INSERT INTO sync_outbox (entity, event, old_id, event_id, payload, attempts)
			VALUES ('package', 'updated', ?, ?, '{}', ?)`, row.oldID, i+1, row.attempts)
	}
	ctx := t.Context()
	if worked, err := s.drainPrism(ctx, "worker"); !worked || err != nil {
		t.Fatalf("unrelated event worked %t, error %v", worked, err)
	}
	if got := <-events; got != "package:2" {
		t.Fatalf("unrelated event = %s", got)
	}
	if count, err := s.retryFailedPrism(ctx); count != 1 || err != nil {
		t.Fatalf("reset count %d, error %v", count, err)
	}
	for range 2 {
		if worked, err := s.drainPrism(ctx, "worker"); !worked || err != nil {
			t.Fatalf("retry worked %t, error %v", worked, err)
		}
		if got := <-events; got != "package:1" {
			t.Fatalf("retry saw event %s", got)
		}
	}
}
