package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/textproto"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"golang.org/x/crypto/bcrypt"
)

func accountBrowser(t *testing.T, service *httptest.Server) func(method, path string, fields url.Values, status int) (string, string) {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Transport: service.Client().Transport, Jar: jar,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return func(method, path string, fields url.Values, status int) (string, string) {
		t.Helper()
		var body io.Reader
		if fields != nil {
			body = strings.NewReader(fields.Encode())
		}
		request, err := http.NewRequestWithContext(t.Context(), method, service.URL+path, body)
		if err != nil {
			t.Fatal(err)
		}
		if fields != nil {
			request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		response, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		content, err := io.ReadAll(response.Body)
		if err != nil {
			t.Fatal(err)
		}
		if response.StatusCode != status && !(status == http.StatusFound && response.StatusCode == http.StatusSeeOther) {
			if strings.HasPrefix(path, "/reset-password/") || strings.HasPrefix(path, "/verify-email/") {
				path = "/[redacted]"
			}
			t.Fatalf("%s %s status %d, want %d", method, path, response.StatusCode, status)
		}
		return string(content), response.Header.Get("Location")
	}
}

var accountTestToken = regexp.MustCompile(`name="_token" value="([a-f0-9]{64})"`)

func accountBrowserCSRF(t *testing.T, page string) string {
	t.Helper()
	match := accountTestToken.FindStringSubmatch(page)
	if len(match) != 2 {
		t.Fatal("account form did not render CSRF token")
	}
	return match[1]
}

func accountFixturePassword(t *testing.T) (string, string) {
	t.Helper()
	password := randomKey()
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	return password, "$2y$" + string(hash[4:])
}

func accountTestLink(t *testing.T, links <-chan string) *url.URL {
	t.Helper()
	select {
	case link := <-links:
		parsed, err := url.Parse(link)
		if err != nil {
			t.Fatal("mail hook received invalid link")
		}
		return parsed
	default:
		t.Fatal("mail hook did not receive link")
		return nil
	}
}

func TestAccountResetVerificationAndProfile(t *testing.T) {
	s, store := integrationServer(t, prismConfig{})
	password, hash := accountFixturePassword(t)
	const email = "member@example.test"
	fixtureExec(t, s.DB, "INSERT INTO users (id, name, email, password, role) VALUES (1, 'Member', ?, ?, 'admin')", email, hash)
	resetLinks := make(chan string, 2)
	verificationLinks := make(chan string, 1)
	s.Account = AccountConfig{BaseURL: "http://127.0.0.1:8080", SigningKey: randomKey(),
		SendReset:        func(_ context.Context, _, link string) error { resetLinks <- link; return nil },
		SendVerification: func(_ context.Context, _, link string) error { verificationLinks <- link; return nil },
	}
	service := testLaravelHTTP(t, s, store)
	guest := accountBrowser(t, service)
	other := accountBrowser(t, service)
	login, _ := other("GET", "/login", nil, 200)
	other("POST", "/login", url.Values{"_token": {accountBrowserCSRF(t, login)}, "email": {email}, "password": {password}}, 302)
	forgot, _ := guest("GET", "/forgot-password", nil, 200)
	forgotForm := url.Values{"_token": {accountBrowserCSRF(t, forgot)}, "email": {email}}
	guest("POST", "/forgot-password", forgotForm, 302)
	guest("POST", "/forgot-password", forgotForm, 302)
	resetLink := accountTestLink(t, resetLinks)
	if len(resetLinks) != 0 {
		t.Fatal("reset request bypassed throttle")
	}
	resetPage, _ := guest("GET", resetLink.RequestURI(), nil, 200)
	newPassword := randomKey()
	resetForm := url.Values{"_token": {accountBrowserCSRF(t, resetPage)}, "email": {email},
		"token": {strings.TrimPrefix(resetLink.Path, "/reset-password/")}, "password": {newPassword}, "password_confirmation": {newPassword}}
	if _, redirect := guest("POST", "/reset-password", resetForm, 302); redirect != "/login" {
		t.Fatal("reset did not return to login")
	}
	guest("POST", "/reset-password", resetForm, 422)
	other("GET", "/profile", nil, 302)
	login, _ = guest("GET", "/login", nil, 200)
	if _, redirect := guest("POST", "/login", url.Values{"_token": {accountBrowserCSRF(t, login)}, "email": {email}, "password": {newPassword}}, 302); redirect != "/dashboard" {
		t.Fatal("admin login did not return to dashboard")
	}
	verify, _ := guest("GET", "/verify-email", nil, 200)
	csrf := accountBrowserCSRF(t, verify)
	guest("POST", "/email/verification-notification", url.Values{"_token": {csrf}}, 302)
	verification := accountTestLink(t, verificationLinks)
	guest("GET", verification.RequestURI(), nil, 302)
	guest("GET", "/verify-email", nil, 302)
	guest("POST", "/profile", url.Values{"_token": {csrf}, "_method": {"PATCH"}, "name": {"Updated"}, "email": {email}}, 302)
	guest("GET", "/verify-email", nil, 302)
	guest("POST", "/profile", url.Values{"_token": {csrf}, "_method": {"PATCH"}, "name": {"Updated"}, "email": {"updated@example.test"}}, 302)
	guest("GET", "/verify-email", nil, 200)
	guest("GET", "/confirm-password", nil, 200)
	guest("POST", "/confirm-password", url.Values{"_token": {csrf}, "password": {newPassword}}, 302)
	changedPassword := randomKey()
	guest("POST", "/password", url.Values{"_token": {csrf}, "_method": {"PUT"}, "current_password": {newPassword},
		"password": {changedPassword}, "password_confirmation": {changedPassword}}, 302)
	guest("GET", "/profile", nil, 200)
	guest("POST", "/profile", url.Values{"_token": {csrf}, "_method": {"DELETE"}, "password": {newPassword}}, 422)
	guest("POST", "/profile", url.Values{"_token": {csrf}, "_method": {"DELETE"}, "password": {changedPassword}}, 302)
	guest("GET", "/profile", nil, 302)
}

func TestAccountAdminCRUDAndLoginThrottle(t *testing.T) {
	s, store := integrationServer(t, prismConfig{})
	password, hash := accountFixturePassword(t)
	fixtureExec(t, s.DB, "INSERT INTO users (id, name, email, password, role) VALUES (1, 'Owner', 'owner@example.test', ?, 'owner')", hash)
	service := testLaravelHTTP(t, s, store)
	owner := accountBrowser(t, service)
	login, _ := owner("GET", "/login", nil, 200)
	owner("POST", "/login", url.Values{"_token": {accountBrowserCSRF(t, login)}, "email": {"owner@example.test"}, "password": {password}}, 302)
	create, _ := owner("GET", "/owner/admin/create", nil, 200)
	csrf := accountBrowserCSRF(t, create)
	const email = "team@example.test"
	adminPassword := randomKey()
	owner("POST", "/owner/admin", url.Values{"_token": {csrf}, "name": {"Test Admin"}, "email": {email}, "password": {adminPassword}, "password_confirmation": {adminPassword}}, 302)
	var id int64
	if err := s.DB.QueryRowContext(t.Context(), "SELECT id FROM users WHERE email = ? AND role = 'admin'", email).Scan(&id); err != nil {
		t.Fatal(err)
	}
	adminPath := "/owner/admin/" + strconv.FormatInt(id, 10)
	owner("GET", adminPath+"/edit", nil, 200)
	owner("POST", adminPath, url.Values{"_token": {csrf}, "_method": {"PUT"}, "name": {"Updated Admin"}, "email": {email}}, 302)
	admins, _ := owner("GET", "/owner/admin", nil, 200)
	if !strings.Contains(admins, "Updated Admin") {
		t.Fatal("admin edit did not update list")
	}
	owner("POST", "/owner/admin/1", url.Values{"_token": {csrf}, "_method": {"DELETE"}}, 404)
	owner("POST", adminPath, url.Values{"_token": {csrf}, "_method": {"DELETE"}}, 302)
	owner("GET", adminPath+"/edit", nil, 404)

	guest := accountBrowser(t, service)
	login, _ = guest("GET", "/login", nil, 200)
	wrongPassword := randomKey()
	guest("POST", "/login", url.Values{"email": {"owner@example.test"}, "password": {wrongPassword}}, 419)
	attempt := url.Values{"_token": {accountBrowserCSRF(t, login)}, "email": {"owner@example.test"}, "password": {wrongPassword}}
	for range 5 {
		guest("POST", "/login", attempt, 422)
	}
	attempt.Set("password", password)
	guest("POST", "/login", attempt, 429)
}

func TestAccountSMTPThroughLaravel(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	messages := make(chan string, 1)
	smtpResult := make(chan error, 1)
	go func() { smtpResult <- receiveAccountTestMail(listener, messages) }()

	s, store := integrationServer(t, prismConfig{})
	_, hash := accountFixturePassword(t)
	const email = "member@example.test"
	fixtureExec(t, s.DB, "INSERT INTO users (id, name, email, password, role) VALUES (1, 'Member', ?, ?, 'admin')", email, hash)
	env := config.NewEnv(map[string]string{
		"MAIL_MAILER": "smtp", "MAIL_HOST": "127.0.0.1",
		"MAIL_PORT": strconv.Itoa(listener.Addr().(*net.TCPAddr).Port), "MAIL_ENCRYPTION": "none",
		"MAIL_FROM_ADDRESS": "billing@example.test",
	})
	s.Account = configAccount(env)
	app, err := laravel.New(s.options(env, store))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	service := httptest.NewServer(app)
	defer service.Close()
	browser := accountBrowser(t, service)
	forgot, _ := browser("GET", "/forgot-password", nil, 200)
	browser("POST", "/forgot-password", url.Values{"_token": {accountBrowserCSRF(t, forgot)}, "email": {email}}, 302)
	select {
	case message := <-messages:
		if !strings.Contains(message, "Atur ulang password eBilling ISP") || !strings.Contains(message, "/reset-password/") {
			t.Fatal("unexpected SMTP message")
		}
	default:
		t.Fatal("no SMTP message received")
	}
	select {
	case err := <-smtpResult:
		if err != nil {
			t.Fatal("SMTP fixture failed")
		}
	case <-time.After(time.Second):
		t.Fatal("SMTP connection stayed open")
	}
}

func receiveAccountTestMail(listener net.Listener, messages chan<- string) error {
	conn, err := listener.Accept()
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return err
	}
	smtp := textproto.NewConn(conn)
	if err := smtp.PrintfLine("220 test SMTP ready"); err != nil {
		return err
	}
	for {
		line, err := smtp.ReadLine()
		if err != nil {
			return err
		}
		switch command, _, _ := strings.Cut(line, " "); command {
		case "EHLO", "MAIL", "RCPT":
			if err := smtp.PrintfLine("250 accepted"); err != nil {
				return err
			}
		case "DATA":
			if err := smtp.PrintfLine("354 send message"); err != nil {
				return err
			}
			body, err := smtp.ReadDotBytes()
			if err != nil {
				return err
			}
			messages <- string(body)
			if err := smtp.PrintfLine("250 accepted"); err != nil {
				return err
			}
		case "QUIT":
			return smtp.PrintfLine("221 closing")
		}
	}
}
