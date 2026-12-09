package main

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/mail"
	"net/smtp"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"go.laravel.com/config"
	laravelmail "go.laravel.com/mail"
	"golang.org/x/crypto/bcrypt"
)

const (
	accountCookie        = "ebilling_go_session"
	rememberLifetime     = 400 * 24 * time.Hour
	accountTokenLifetime = time.Hour
)

var (
	errAccountConflict = errors.New("account changed")
	errResetInvalid    = errors.New("reset token invalid")
	errResetThrottled  = errors.New("reset token requested recently")
)

// AccountConfig configures browser sessions and delivery of account links.
type AccountConfig struct {
	BaseURL          string
	SigningKey       string
	SecureCookies    bool
	SessionLifetime  time.Duration
	SendReset        func(ctx context.Context, email, resetURL string) error
	SendVerification func(ctx context.Context, email, verifyURL string) error
	smtp             accountSMTP
}

// AccountUser contains the account fields shared with authenticated pages.
type AccountUser struct {
	ID                int64
	Name, Email, Role string
	EmailVerified     bool
}

type sessionContextKey struct{}

type accountSession struct {
	key, csrf, password string
	expires             int64
	remember            bool
	user                *AccountUser
}

func configAccount(env *config.Env) AccountConfig {
	base := strings.TrimRight(env.String("APP_URL", "http://127.0.0.1:8080"), "/")
	cfg := AccountConfig{
		BaseURL:         base,
		SigningKey:      env.String("APP_KEY", ""),
		SecureCookies:   env.Bool("SESSION_SECURE_COOKIE", strings.HasPrefix(base, "https://")),
		SessionLifetime: time.Duration(env.Int("SESSION_LIFETIME", 120)) * time.Minute,
	}
	cfg.smtp = accountSMTP{
		host:       env.String("MAIL_HOST", ""),
		port:       env.String("MAIL_PORT", "587"),
		encryption: strings.ToLower(env.String("MAIL_ENCRYPTION", "tls")),
		username:   env.String("MAIL_USERNAME", ""),
		password:   env.String("MAIL_PASSWORD", ""),
	}
	if !strings.EqualFold(env.String("MAIL_MAILER", "log"), "smtp") || cfg.smtp.host == "" {
		return cfg
	}
	send := func(ctx context.Context, email, subject, link string) error {
		message := laravelmail.Message{Subject: subject, Text: "Buka tautan ini dalam 60 menit:\n\n" + link}
		return laravelmail.Use("smtp").To(laravelmail.Address{Email: email}).Send(ctx, message)
	}
	cfg.SendReset = func(ctx context.Context, email, link string) error {
		return send(ctx, email, "Atur ulang password eBilling ISP", link)
	}
	cfg.SendVerification = func(ctx context.Context, email, link string) error {
		return send(ctx, email, "Verifikasi email eBilling ISP", link)
	}
	return cfg
}

type accountSMTP struct {
	host, port, encryption, username, password string
}

func (s *Server) accountMailers() map[string]laravelmail.Transport {
	return map[string]laravelmail.Transport{"smtp": s.Account.smtp}
}

func (transport accountSMTP) Send(ctx context.Context, email *laravelmail.Email) error {
	if transport.host == "" {
		return errors.New("SMTP host not configured")
	}
	message, err := email.MIME(ctx)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	address := net.JoinHostPort(transport.host, transport.port)
	dialer := new(net.Dialer)
	tlsConfig := &tls.Config{ServerName: transport.host, MinVersion: tls.VersionTLS12}
	var conn net.Conn
	if transport.encryption == "ssl" || transport.encryption == "smtps" || transport.port == "465" {
		conn, err = (&tls.Dialer{NetDialer: dialer, Config: tlsConfig}).DialContext(ctx, "tcp", address)
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", address)
	}
	if err != nil {
		return err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	deadline, _ := ctx.Deadline()
	if err := conn.SetDeadline(deadline); err != nil {
		return err
	}
	client, err := smtp.NewClient(conn, transport.host)
	if err != nil {
		return err
	}
	if _, secure := conn.(*tls.Conn); !secure {
		if supported, _ := client.Extension("STARTTLS"); supported {
			if err := client.StartTLS(tlsConfig); err != nil {
				return err
			}
		} else if transport.encryption == "tls" || transport.encryption == "starttls" || transport.username != "" {
			return errors.New("SMTP server does not offer STARTTLS")
		}
	}
	if transport.username != "" {
		if err := client.Auth(smtp.PlainAuth("", transport.username, transport.password, transport.host)); err != nil {
			return err
		}
	}
	if err := client.Mail(email.From.Email); err != nil {
		return err
	}
	for _, recipients := range [][]laravelmail.Address{email.To, email.CC, email.BCC} {
		for _, address := range recipients {
			if err := client.Rcpt(address.Email); err != nil {
				return err
			}
		}
	}
	body, err := client.Data()
	if err != nil {
		return err
	}
	if _, err := body.Write(message); err != nil {
		return err
	}
	if err := body.Close(); err != nil {
		return err
	}
	// The message is accepted after closing DATA. A failed QUIT must not revoke the link.
	_ = client.Quit()
	return nil
}

func (s *Server) setupAccountSchema(ctx context.Context) error {
	id, suffix := "INTEGER", ""
	if s.Dialect == "mysql" {
		id, suffix = "BIGINT UNSIGNED", " ENGINE=InnoDB DEFAULT CHARACTER SET ascii"
	}
	statements := []string{
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS ebilling_go_sessions (
			token_hash CHAR(64) PRIMARY KEY, csrf_token CHAR(64) NOT NULL,
			user_id %s NULL, auth_stamp CHAR(64) NULL, remember BOOLEAN NOT NULL,
			expires_at BIGINT NOT NULL, confirmed_at BIGINT NULL,
			FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
		)`+suffix, id),
		`CREATE TABLE IF NOT EXISTS ebilling_go_login_attempts (
			attempt_key CHAR(64) PRIMARY KEY, attempts INTEGER NOT NULL, expires_at BIGINT NOT NULL
		)` + suffix,
	}
	for _, query := range statements {
		if _, err := s.DB.ExecContext(ctx, query); err != nil {
			return fmt.Errorf("prepare account storage: %w", err)
		}
	}
	return nil
}

func requestSession(r *http.Request) *accountSession {
	session, _ := r.Context().Value(sessionContextKey{}).(*accountSession)
	return session
}

func currentUser(r *http.Request) *AccountUser {
	if session := requestSession(r); session != nil {
		return session.user
	}
	return nil
}

func csrfToken(r *http.Request) string {
	if session := requestSession(r); session != nil {
		return session.csrf
	}
	return ""
}

func randomAccountToken() string {
	var raw [32]byte
	_, _ = rand.Read(raw[:])
	return hex.EncodeToString(raw[:])
}

func accountDigest(value string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(value)))
}

func (s *Server) sessionLifetime(remember bool) time.Duration {
	if remember {
		return rememberLifetime
	}
	if s.Account.SessionLifetime > 0 {
		return s.Account.SessionLifetime
	}
	return 120 * time.Minute
}

func (s *Server) sessionCookie(w http.ResponseWriter, r *http.Request, token string, age int) {
	http.SetCookie(w, &http.Cookie{
		Name: accountCookie, Value: token, Path: "/", MaxAge: age,
		HttpOnly: true, Secure: r.TLS != nil || s.Account.SecureCookies, SameSite: http.SameSiteLaxMode,
	})
}

func (s *Server) loadSession(ctx context.Context, token string) (*accountSession, error) {
	if len(token) != 64 {
		return nil, nil
	}
	session := accountSession{key: accountDigest(token)}
	var id sql.NullInt64
	var name, email, role, password, stamp sql.NullString
	var verified bool
	err := s.DB.QueryRowContext(ctx, `
		SELECT sessions.csrf_token, sessions.remember, sessions.auth_stamp, sessions.expires_at,
		       users.id, users.name, users.email, users.role, users.password, users.email_verified_at IS NOT NULL
		FROM ebilling_go_sessions sessions
		LEFT JOIN users ON users.id = sessions.user_id
		WHERE sessions.token_hash = ? AND sessions.expires_at > ?`, session.key, s.Now().Unix()).Scan(
		&session.csrf, &session.remember, &stamp, &session.expires, &id, &name, &email, &role, &password, &verified)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if stamp.Valid {
		if !id.Valid || !validAccountRole(role.String) || !hmac.Equal([]byte(stamp.String), []byte(accountDigest(password.String))) {
			_, err := s.DB.ExecContext(ctx, `DELETE FROM ebilling_go_sessions WHERE token_hash = ?`, session.key)
			return nil, err
		}
		session.user = &AccountUser{ID: id.Int64, Name: name.String, Email: email.String, Role: role.String, EmailVerified: verified}
		session.password = password.String
	}
	return &session, nil
}

func (s *Server) newSession(w http.ResponseWriter, r *http.Request, previous *accountSession, userID int64, password string, remember bool) (*accountSession, error) {
	token := randomAccountToken()
	session := &accountSession{key: accountDigest(token), csrf: randomAccountToken(), remember: remember}
	now := s.Now()
	lifetime := s.sessionLifetime(remember)
	var id, stamp any
	if userID != 0 {
		id, stamp = userID, accountDigest(password)
	}
	ctx := r.Context()
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if previous != nil {
		if _, err := tx.ExecContext(ctx, `DELETE FROM ebilling_go_sessions WHERE token_hash = ?`, previous.key); err != nil {
			return nil, err
		}
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO ebilling_go_sessions (token_hash, csrf_token, user_id, auth_stamp, remember, expires_at)
		VALUES (?, ?, ?, ?, ?, ?)`, session.key, session.csrf, id, stamp, remember, now.Add(lifetime).Unix()); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.sessionCookie(w, r, token, int(lifetime.Seconds()))
	if strings.HasPrefix(token, "0") {
		if _, err := s.DB.ExecContext(ctx, `DELETE FROM ebilling_go_sessions WHERE expires_at <= ?`, now.Unix()); err != nil {
			s.Log.Warn("clean expired browser sessions")
		}
		if _, err := s.DB.ExecContext(ctx, `DELETE FROM ebilling_go_login_attempts WHERE expires_at <= ?`, now.Unix()); err != nil {
			s.Log.Warn("clean expired login attempts")
		}
	}
	return session, nil
}

func (s *Server) session(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/up" {
			next.ServeHTTP(w, r)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/reset-password/") || strings.HasPrefix(r.URL.Path, "/verify-email/") {
			w.Header().Set("Referrer-Policy", "no-referrer")
			w.Header().Set("Cache-Control", "no-store")
		}
		var browser *accountSession
		cookie, cookieErr := r.Cookie(accountCookie)
		if cookieErr == nil {
			loaded, err := s.loadSession(r.Context(), cookie.Value)
			if err != nil {
				s.accountError(w, r, "load session", err)
				return
			}
			browser = loaded
		}
		if strings.HasPrefix(r.URL.Path, "/api/") {
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), sessionContextKey{}, browser)))
			return
		}

		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			if browser == nil && r.Method == http.MethodGet && accountGuestForm(r.URL.Path) {
				created, err := s.newSession(w, r, nil, 0, "", false)
				if err != nil {
					s.accountError(w, r, "start browser session", err)
					return
				}
				browser = created
			}
		default:
			if err := parseAccountForm(w, r); err != nil {
				fail(w, r, http.StatusBadRequest, "Form tidak valid.")
				return
			}
			token := r.Header.Get("X-CSRF-TOKEN")
			if field := r.PostFormValue("_token"); field != "" {
				token = field
			}
			if browser == nil || subtle.ConstantTimeCompare([]byte(token), []byte(browser.csrf)) != 1 {
				fail(w, r, 419, "Sesi form berakhir. Muat ulang halaman dan coba lagi.")
				return
			}
		}
		if browser != nil && cookie != nil && !browser.remember && r.Method == http.MethodGet && !accountGuestForm(r.URL.Path) &&
			browser.expires <= s.Now().Add(s.sessionLifetime(false)/2).Unix() {
			lifetime := s.sessionLifetime(false)
			if _, err := s.DB.ExecContext(r.Context(), `
				UPDATE ebilling_go_sessions SET expires_at = ? WHERE token_hash = ? AND expires_at > ?`,
				s.Now().Add(lifetime).Unix(), browser.key, s.Now().Unix()); err != nil {
				s.accountError(w, r, "refresh session", err)
				return
			}
			s.sessionCookie(w, r, cookie.Value, int(lifetime.Seconds()))
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), sessionContextKey{}, browser)))
	})
}

func accountGuestForm(path string) bool {
	return path == "/login" || path == "/forgot-password" || strings.HasPrefix(path, "/reset-password/")
}

func parseAccountForm(w http.ResponseWriter, r *http.Request) error {
	if r.PostForm != nil {
		return nil
	}
	if r.Body != nil {
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	}
	method := r.Method
	if method == http.MethodDelete {
		r.Method = http.MethodPost
	}
	defer func() { r.Method = method }()
	return r.ParseForm()
}

func (s *Server) require(next http.HandlerFunc, roles ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user := currentUser(r)
		if user == nil {
			http.Redirect(w, r, "/login", http.StatusFound)
			return
		}
		for _, role := range roles {
			if user.Role == role {
				next(w, r)
				return
			}
		}
		if len(roles) != 0 {
			fail(w, r, http.StatusForbidden, "Akses ditolak.")
			return
		}
		next(w, r)
	}
}

func accountGuest(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if user := currentUser(r); user != nil {
			http.Redirect(w, r, accountHome(user.Role), http.StatusFound)
			return
		}
		next(w, r)
	}
}

func accountHome(role string) string {
	if role == "owner" {
		return "/owner/dashboard"
	}
	return "/dashboard"
}

func validAccountRole(role string) bool { return role == "admin" || role == "owner" }

func (s *Server) accountError(w http.ResponseWriter, r *http.Request, activity string, err error) {
	// Driver errors can contain account inputs. Record the operation and error type only.
	s.Log.Error("account request", "operation", activity, "error_type", fmt.Sprintf("%T", err))
	fail(w, r, http.StatusInternalServerError, "Permintaan akun gagal diproses.")
}

type accountForm struct {
	ID                                 int64
	Name, Email, Token, Error, Section string
	ErrorField                         string
	Remember                           bool
}

func (s *Server) registerAccount(mux routeRegistrar) {
	mux.HandleFunc("GET /login", accountGuest(s.showLogin))
	mux.HandleFunc("POST /login", accountGuest(s.login))
	mux.HandleFunc("POST /logout", s.require(s.logout))
	mux.HandleFunc("GET /forgot-password", accountGuest(s.showForgotPassword))
	mux.HandleFunc("POST /forgot-password", accountGuest(s.sendResetLink))
	mux.HandleFunc("GET /reset-password/{token}", accountGuest(s.showResetPassword))
	mux.HandleFunc("POST /reset-password", accountGuest(s.resetPassword))
	mux.HandleFunc("GET /confirm-password", s.require(s.showConfirmPassword))
	mux.HandleFunc("POST /confirm-password", s.require(s.confirmPassword))
	mux.HandleFunc("GET /verify-email", s.require(s.showVerifyEmail))
	mux.HandleFunc("GET /verify-email/{id}/{hash}", s.require(s.verifyEmail))
	mux.HandleFunc("POST /email/verification-notification", s.require(s.sendVerificationLink))
	mux.HandleFunc("GET /profile", s.require(s.showProfile))
	mux.HandleFunc("PATCH /profile", s.require(s.updateProfile))
	mux.HandleFunc("DELETE /profile", s.require(s.deleteProfile))
	mux.HandleFunc("PUT /password", s.require(s.updatePassword))
	mux.HandleFunc("GET /owner/admin", s.require(s.listAdmins, "owner"))
	mux.HandleFunc("GET /owner/admin/create", s.require(s.newAdmin, "owner"))
	mux.HandleFunc("POST /owner/admin", s.require(s.saveAdmin, "owner"))
	mux.HandleFunc("GET /owner/admin/{user}/edit", s.require(s.editAdmin, "owner"))
	mux.HandleFunc("PUT /owner/admin/{user}", s.require(s.saveAdmin, "owner"))
	mux.HandleFunc("DELETE /owner/admin/{user}", s.require(s.deleteAdmin, "owner"))
}

func (s *Server) loginPage(w http.ResponseWriter, r *http.Request, form accountForm, status int) {
	s.pageStatus(w, r, status, "Masuk ke eBilling", form, "account-login")
}

func (s *Server) showLogin(w http.ResponseWriter, r *http.Request) {
	s.loginPage(w, r, accountForm{}, http.StatusOK)
}

func validAccountEmail(email string) bool {
	address, err := mail.ParseAddress(email)
	return err == nil && len(email) <= 255 && address.Name == "" && address.Address == email &&
		!strings.ContainsAny(email, "\r\n<>")
}

func (s *Server) countAccountAttempt(ctx context.Context, key string) (int, error) {
	now := s.Now().Unix()
	query := `INSERT INTO ebilling_go_login_attempts (attempt_key, attempts, expires_at) VALUES (?, 1, ?)
		ON CONFLICT (attempt_key) DO UPDATE SET
		attempts = CASE WHEN ebilling_go_login_attempts.expires_at <= ? THEN 1 ELSE ebilling_go_login_attempts.attempts + 1 END,
		expires_at = CASE WHEN ebilling_go_login_attempts.expires_at <= ? THEN excluded.expires_at ELSE ebilling_go_login_attempts.expires_at END`
	if s.Dialect == "mysql" {
		query = `INSERT INTO ebilling_go_login_attempts (attempt_key, attempts, expires_at) VALUES (?, 1, ?)
			ON DUPLICATE KEY UPDATE
			attempts = CASE WHEN expires_at <= ? THEN 1 ELSE attempts + 1 END,
			expires_at = CASE WHEN expires_at <= ? THEN VALUES(expires_at) ELSE expires_at END`
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, query, key, now+60, now, now); err != nil {
		return 0, err
	}
	var attempts int
	if err := tx.QueryRowContext(ctx, `SELECT attempts FROM ebilling_go_login_attempts WHERE attempt_key = ?`, key).Scan(&attempts); err != nil {
		return 0, err
	}
	return attempts, tx.Commit()
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	email := strings.TrimSpace(r.PostFormValue("email"))
	password := r.PostFormValue("password")
	form := accountForm{Email: email, Remember: r.PostFormValue("remember") != ""}
	if !validAccountEmail(email) || password == "" {
		form.Error = "Isi email dan password yang valid."
		s.loginPage(w, r, form, http.StatusUnprocessableEntity)
		return
	}
	ip, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		ip = r.RemoteAddr
	}
	key := accountDigest("login|" + strings.ToLower(email) + "|" + ip)
	ctx := r.Context()
	attempts, err := s.countAccountAttempt(ctx, key)
	if err != nil {
		s.accountError(w, r, "count login attempts", err)
		return
	}
	if attempts > 5 {
		w.Header().Set("Retry-After", "60")
		form.Error = "Terlalu banyak percobaan masuk. Coba lagi dalam satu menit."
		s.loginPage(w, r, form, http.StatusTooManyRequests)
		return
	}
	var id int64
	var hash, role string
	err = s.DB.QueryRowContext(ctx, `SELECT id, password, role FROM users WHERE email = ?`, email).Scan(&id, &hash, &role)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		s.accountError(w, r, "look up login account", err)
		return
	}
	if hash == "" {
		hash = "$2a$12$PGyY96C/YtjRDJN3aXzk/.buHewyU24IIsdsqKa2o.H.1eOB3XxES"
	}
	match := accountPasswordMatches(hash, password)
	if id == 0 || !match {
		form.Error = "Email atau password salah."
		s.loginPage(w, r, form, http.StatusUnprocessableEntity)
		return
	}
	if _, err := s.DB.ExecContext(ctx, `DELETE FROM ebilling_go_login_attempts WHERE attempt_key = ?`, key); err != nil {
		s.accountError(w, r, "clear login attempts", err)
		return
	}
	if !validAccountRole(role) {
		form.Error = "Role akun tidak dikenali."
		s.loginPage(w, r, form, http.StatusUnprocessableEntity)
		return
	}
	if _, err := s.newSession(w, r, requestSession(r), id, hash, form.Remember); err != nil {
		s.accountError(w, r, "regenerate session", err)
		return
	}
	http.Redirect(w, r, accountHome(role), http.StatusFound)
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if _, err := s.DB.ExecContext(r.Context(), `DELETE FROM ebilling_go_sessions WHERE token_hash = ?`, requestSession(r).key); err != nil {
		s.accountError(w, r, "end session", err)
		return
	}
	s.sessionCookie(w, r, "", -1)
	http.Redirect(w, r, "/login", http.StatusFound)
}

func accountPasswordMatches(hash, password string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
}

func accountPasswordError(password, confirmed string) string {
	if utf8.RuneCountInString(password) < 8 || len(password) > 72 {
		return "Gunakan minimal 8 karakter dan maksimal 72 byte untuk password."
	}
	if strings.ContainsRune(password, '\x00') {
		return "Password mengandung karakter yang tidak didukung."
	}
	if password != confirmed {
		return "Konfirmasi password tidak sama."
	}
	return ""
}

func makeAccountPassword(password string) (string, error) {
	hash, err := bcrypt.GenerateFromPassword([]byte(password), 12)
	if err != nil {
		return "", err
	}
	return "$2y$" + string(hash[4:]), nil
}

func (s *Server) forgotPage(w http.ResponseWriter, r *http.Request, form accountForm, status int) {
	s.pageStatus(w, r, status, "Lupa Password", form, "account-forgot")
}

func (s *Server) showForgotPassword(w http.ResponseWriter, r *http.Request) {
	s.forgotPage(w, r, accountForm{}, http.StatusOK)
}

func (s *Server) accountURL(path string, query url.Values) string {
	link := s.Account.BaseURL + path
	if len(query) > 0 {
		link += "?" + query.Encode()
	}
	return link
}

func (s *Server) sendResetLink(w http.ResponseWriter, r *http.Request) {
	email := strings.TrimSpace(r.PostFormValue("email"))
	form := accountForm{Email: email}
	if !validAccountEmail(email) {
		form.Error = "Isi alamat email yang valid."
		s.forgotPage(w, r, form, http.StatusUnprocessableEntity)
		return
	}
	if s.Account.SendReset == nil {
		form.Error = "Pengiriman email belum tersedia. Hubungi pengelola sistem."
		s.forgotPage(w, r, form, http.StatusServiceUnavailable)
		return
	}
	ctx := r.Context()
	secret := randomAccountToken()
	hashed, err := makeAccountPassword(secret)
	if err != nil {
		s.accountError(w, r, "create reset token", err)
		return
	}
	address, err := s.storeResetToken(ctx, email, hashed)
	switch {
	case errors.Is(err, sql.ErrNoRows), errors.Is(err, errResetThrottled):
	case err != nil:
		s.accountError(w, r, "store reset token", err)
		return
	default:
		link := s.accountURL("/reset-password/"+secret, url.Values{"email": {address}})
		if err := s.Account.SendReset(ctx, address, link); err != nil {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
			defer cancel()
			if _, cleanupErr := s.DB.ExecContext(cleanup, `DELETE FROM password_reset_tokens WHERE email = ? AND token = ?`, address, hashed); cleanupErr != nil {
				s.Log.Warn("clean undelivered password reset")
			}
			s.Log.Warn("send password reset email", "error_type", fmt.Sprintf("%T", err))
			form.Error = "Tautan gagal dikirim. Coba lagi nanti."
			s.forgotPage(w, r, form, http.StatusServiceUnavailable)
			return
		}
	}
	setFlash(w, "Jika email terdaftar, tautan atur ulang password akan dikirim.")
	http.Redirect(w, r, "/forgot-password", http.StatusFound)
}

func (s *Server) lockUser() string {
	if s.Dialect == "mysql" {
		return " FOR UPDATE"
	}
	return ""
}

func (s *Server) storeResetToken(ctx context.Context, email, hashed string) (string, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var address string
	if err := tx.QueryRowContext(ctx, `SELECT email FROM users WHERE email = ?`+s.lockUser(), email).Scan(&address); err != nil {
		return "", err
	}
	var created sql.NullTime
	err = tx.QueryRowContext(ctx, `SELECT created_at FROM password_reset_tokens WHERE email = ?`+s.lockUser(), address).Scan(&created)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	now := s.Now().UTC()
	if created.Valid && created.Time.Add(time.Minute).After(now) {
		return "", errResetThrottled
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM password_reset_tokens WHERE email = ?`, address); err != nil {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO password_reset_tokens (email, token, created_at) VALUES (?, ?, ?)`, address, hashed, now); err != nil {
		return "", err
	}
	return address, tx.Commit()
}

func (s *Server) resetPage(w http.ResponseWriter, r *http.Request, form accountForm, status int) {
	s.pageStatus(w, r, status, "Atur Ulang Password", form, "account-reset")
}

func (s *Server) showResetPassword(w http.ResponseWriter, r *http.Request) {
	s.resetPage(w, r, accountForm{Email: r.URL.Query().Get("email"), Token: r.PathValue("token")}, http.StatusOK)
}

func (s *Server) resetPassword(w http.ResponseWriter, r *http.Request) {
	email := strings.TrimSpace(r.PostFormValue("email"))
	form := accountForm{Email: email, Token: r.PostFormValue("token")}
	password := r.PostFormValue("password")
	form.Error = accountPasswordError(password, r.PostFormValue("password_confirmation"))
	if !validAccountEmail(email) || form.Token == "" || len(form.Token) > 72 {
		form.Error = "Email atau tautan atur ulang password tidak valid."
	}
	if form.Error != "" {
		s.resetPage(w, r, form, http.StatusUnprocessableEntity)
		return
	}
	hashed, err := makeAccountPassword(password)
	if err == nil {
		err = s.consumeResetToken(r.Context(), email, form.Token, hashed)
	}
	if errors.Is(err, errResetInvalid) {
		form.Error = "Tautan atur ulang password tidak valid atau sudah kedaluwarsa."
		s.resetPage(w, r, form, http.StatusUnprocessableEntity)
		return
	}
	if err != nil {
		s.accountError(w, r, "reset password", err)
		return
	}
	setFlash(w, "Password berhasil diatur ulang.")
	http.Redirect(w, r, "/login", http.StatusFound)
}

func (s *Server) consumeResetToken(ctx context.Context, email, token, password string) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var id int64
	var address string
	err = tx.QueryRowContext(ctx, `SELECT id, email FROM users WHERE email = ?`+s.lockUser(), email).Scan(&id, &address)
	if errors.Is(err, sql.ErrNoRows) {
		return errResetInvalid
	}
	if err != nil {
		return err
	}
	var hash string
	var created sql.NullTime
	err = tx.QueryRowContext(ctx, `SELECT token, created_at FROM password_reset_tokens WHERE email = ?`+s.lockUser(), address).Scan(&hash, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return errResetInvalid
	}
	if err != nil {
		return err
	}
	now := s.Now().UTC()
	if !created.Valid || !created.Time.Add(accountTokenLifetime).After(now) || !accountPasswordMatches(hash, token) {
		return errResetInvalid
	}
	result, err := tx.ExecContext(ctx, `DELETE FROM password_reset_tokens WHERE email = ? AND token = ?`, address, hash)
	if err != nil {
		return err
	}
	if err := accountChanged(result); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE users SET password = ?, remember_token = ?, updated_at = ? WHERE id = ?`, password, randomAccountToken(), now, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM ebilling_go_sessions WHERE user_id = ?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Server) confirmedPage(w http.ResponseWriter, r *http.Request, form accountForm, status int) {
	s.pageStatus(w, r, status, "Konfirmasi Password", form, "account-confirm")
}

func (s *Server) showConfirmPassword(w http.ResponseWriter, r *http.Request) {
	s.confirmedPage(w, r, accountForm{}, http.StatusOK)
}

func (s *Server) confirmPassword(w http.ResponseWriter, r *http.Request) {
	session := requestSession(r)
	if !accountPasswordMatches(session.password, r.PostFormValue("password")) {
		s.confirmedPage(w, r, accountForm{Error: "Password saat ini salah."}, http.StatusUnprocessableEntity)
		return
	}
	if _, err := s.DB.ExecContext(r.Context(), `UPDATE ebilling_go_sessions SET confirmed_at = ? WHERE token_hash = ?`, s.Now().Unix(), session.key); err != nil {
		s.accountError(w, r, "confirm password", err)
		return
	}
	http.Redirect(w, r, accountHome(session.user.Role), http.StatusFound)
}

func (s *Server) showVerifyEmail(w http.ResponseWriter, r *http.Request) {
	user := currentUser(r)
	if user.EmailVerified {
		http.Redirect(w, r, accountHome(user.Role), http.StatusFound)
		return
	}
	s.page(w, r, "Verifikasi Email", accountForm{Email: user.Email}, "account-verify")
}

func (s *Server) accountSignature(link string) string {
	signer := hmac.New(sha256.New, []byte(s.Account.SigningKey))
	fmt.Fprint(signer, link)
	return hex.EncodeToString(signer.Sum(nil))
}

func emailHash(email string) string {
	return fmt.Sprintf("%x", sha1.Sum([]byte(email)))
}

func (s *Server) sendVerificationLink(w http.ResponseWriter, r *http.Request) {
	user := currentUser(r)
	if user.EmailVerified {
		http.Redirect(w, r, accountHome(user.Role), http.StatusFound)
		return
	}
	form := accountForm{Email: user.Email}
	if s.Account.SendVerification == nil || s.Account.SigningKey == "" {
		form.Error = "Pengiriman email verifikasi belum tersedia. Hubungi pengelola sistem."
		s.pageStatus(w, r, http.StatusServiceUnavailable, "Verifikasi Email", form, "account-verify")
		return
	}
	attempts, err := s.countAccountAttempt(r.Context(), accountDigest(fmt.Sprintf("verify-notification|%d", user.ID)))
	if err != nil {
		s.accountError(w, r, "count verification notifications", err)
		return
	}
	if attempts > 6 {
		w.Header().Set("Retry-After", "60")
		fail(w, r, http.StatusTooManyRequests, "Terlalu banyak percobaan. Coba lagi dalam satu menit.")
		return
	}
	link := s.accountURL(fmt.Sprintf("/verify-email/%d/%s", user.ID, emailHash(user.Email)),
		url.Values{"expires": {strconv.FormatInt(s.Now().Add(accountTokenLifetime).Unix(), 10)}})
	link += "&signature=" + s.accountSignature(link)
	if err := s.Account.SendVerification(r.Context(), user.Email, link); err != nil {
		s.Log.Warn("send verification email", "error_type", fmt.Sprintf("%T", err))
		form.Error = "Tautan gagal dikirim. Coba lagi nanti."
		s.pageStatus(w, r, http.StatusServiceUnavailable, "Verifikasi Email", form, "account-verify")
		return
	}
	setFlash(w, "Tautan verifikasi sudah dikirim.")
	http.Redirect(w, r, "/verify-email", http.StatusFound)
}

func (s *Server) verifyEmail(w http.ResponseWriter, r *http.Request) {
	user := currentUser(r)
	query := r.URL.Query()
	signature := query.Get("signature")
	query.Del("signature")
	expires, expiryErr := strconv.ParseInt(query.Get("expires"), 10, 64)
	link := s.accountURL(r.URL.EscapedPath(), query)
	if s.Account.SigningKey == "" || expiryErr != nil || expires < s.Now().Unix() ||
		!hmac.Equal([]byte(signature), []byte(s.accountSignature(link))) ||
		r.PathValue("id") != strconv.FormatInt(user.ID, 10) || r.PathValue("hash") != emailHash(user.Email) {
		fail(w, r, http.StatusForbidden, "Tautan verifikasi email tidak valid.")
		return
	}
	attempts, err := s.countAccountAttempt(r.Context(), accountDigest(fmt.Sprintf("verify-email|%d", user.ID)))
	if err != nil {
		s.accountError(w, r, "count email verifications", err)
		return
	}
	if attempts > 6 {
		w.Header().Set("Retry-After", "60")
		fail(w, r, http.StatusTooManyRequests, "Terlalu banyak percobaan. Coba lagi dalam satu menit.")
		return
	}
	if !user.EmailVerified {
		now := s.Now().UTC()
		if _, err := s.DB.ExecContext(r.Context(), `UPDATE users SET email_verified_at = ?, updated_at = ? WHERE id = ? AND email = ?`, now, now, user.ID, user.Email); err != nil {
			s.accountError(w, r, "verify email", err)
			return
		}
	}
	http.Redirect(w, r, accountHome(user.Role)+"?verified=1", http.StatusFound)
}

func (s *Server) showProfile(w http.ResponseWriter, r *http.Request) {
	user := currentUser(r)
	form := accountForm{Name: user.Name, Email: user.Email}
	title := "Profile Admin"
	if user.Role == "owner" {
		title = "Profile Owner"
	}
	s.page(w, r, title, form, "account-profile")
}

func (s *Server) profilePage(w http.ResponseWriter, r *http.Request, form accountForm, status int) {
	title := "Profile Admin"
	if currentUser(r).Role == "owner" {
		title = "Profile Owner"
	}
	s.pageStatus(w, r, status, title, form, "account-profile")
}

func accountDetails(r *http.Request) accountForm {
	return accountForm{Name: strings.TrimSpace(r.PostFormValue("name")), Email: strings.TrimSpace(r.PostFormValue("email"))}
}

func (f accountForm) validateDetails(lowercase bool) string {
	if f.Name == "" || utf8.RuneCountInString(f.Name) > 255 {
		return "Isi nama dengan maksimal 255 karakter."
	}
	if !validAccountEmail(f.Email) {
		return "Isi alamat email yang valid."
	}
	if lowercase && f.Email != strings.ToLower(f.Email) {
		return "Gunakan huruf kecil pada alamat email."
	}
	return ""
}

func (s *Server) accountEmailExists(ctx context.Context, id int64, email string) (bool, error) {
	var exists bool
	err := s.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE email = ? AND id <> ?)`, email, id).Scan(&exists)
	return exists, err
}

func accountDuplicate(err error) bool {
	if err == nil {
		return false
	}
	message := err.Error()
	return strings.Contains(message, "UNIQUE constraint failed: users.email") || strings.Contains(message, "Error 1062")
}

func accountChanged(result sql.Result) error {
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count == 0 {
		return errAccountConflict
	}
	return nil
}

func (s *Server) updateProfile(w http.ResponseWriter, r *http.Request) {
	user := currentUser(r)
	form := accountDetails(r)
	form.Section = "details"
	form.Error = form.validateDetails(true)
	if form.Error != "" {
		form.ErrorField = "email"
		if form.Name == "" || utf8.RuneCountInString(form.Name) > 255 {
			form.ErrorField = "name"
		}
	}
	ctx := r.Context()
	if form.Error == "" {
		duplicate, err := s.accountEmailExists(ctx, user.ID, form.Email)
		if err != nil {
			s.accountError(w, r, "check profile email", err)
			return
		}
		if duplicate {
			form.Error = "Email sudah digunakan."
		}
	}
	if form.Error != "" {
		s.profilePage(w, r, form, http.StatusUnprocessableEntity)
		return
	}
	err := s.saveAccountDetails(ctx, user.ID, form.Name, form.Email, "", false)
	if accountDuplicate(err) {
		form.Error = "Email sudah digunakan."
		s.profilePage(w, r, form, http.StatusUnprocessableEntity)
		return
	}
	if err != nil {
		s.accountError(w, r, "update profile", err)
		return
	}
	setFlash(w, "✓ Informasi profile berhasil diperbarui.")
	http.Redirect(w, r, "/profile", http.StatusFound)
}

func (s *Server) saveAccountDetails(ctx context.Context, id int64, name, email, password string, onlyAdmin bool) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	query := `SELECT email FROM users WHERE id = ?`
	if onlyAdmin {
		query += ` AND role = 'admin'`
	}
	var previousEmail string
	if err := tx.QueryRowContext(ctx, query+s.lockUser(), id).Scan(&previousEmail); err != nil {
		return err
	}
	update := `UPDATE users SET name = ?, email = ?, updated_at = ?`
	args := []any{name, email, s.Now().UTC()}
	if password != "" {
		update += `, password = ?, remember_token = ?`
		args = append(args, password, randomAccountToken())
	}
	if email != previousEmail && !onlyAdmin {
		update += `, email_verified_at = NULL`
	}
	if _, err := tx.ExecContext(ctx, update+` WHERE id = ?`, append(args, id)...); err != nil {
		return err
	}
	if email != previousEmail || password != "" {
		if _, err := tx.ExecContext(ctx, `DELETE FROM password_reset_tokens WHERE email = ?`, previousEmail); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Server) updatePassword(w http.ResponseWriter, r *http.Request) {
	session := requestSession(r)
	user := session.user
	form := accountForm{Name: user.Name, Email: user.Email, Section: "password"}
	password := r.PostFormValue("password")
	if !accountPasswordMatches(session.password, r.PostFormValue("current_password")) {
		form.Error = "Password saat ini salah."
		form.ErrorField = "current_password"
	} else {
		form.Error = accountPasswordError(password, r.PostFormValue("password_confirmation"))
		if form.Error != "" {
			form.ErrorField = "password"
		}
	}
	if form.Error != "" {
		s.profilePage(w, r, form, http.StatusUnprocessableEntity)
		return
	}
	hash, err := makeAccountPassword(password)
	if err != nil {
		s.accountError(w, r, "hash new password", err)
		return
	}
	if err := s.replaceAccountPassword(r.Context(), session, hash); err != nil {
		if errors.Is(err, errAccountConflict) {
			fail(w, r, http.StatusConflict, "Akun sudah berubah. Muat ulang halaman.")
			return
		}
		s.accountError(w, r, "update password", err)
		return
	}
	setFlash(w, "✓ Password berhasil diperbarui.")
	http.Redirect(w, r, "/profile", http.StatusFound)
}

func (s *Server) replaceAccountPassword(ctx context.Context, session *accountSession, hash string) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `UPDATE users SET password = ?, remember_token = ?, updated_at = ? WHERE id = ? AND password = ?`,
		hash, randomAccountToken(), s.Now().UTC(), session.user.ID, session.password)
	if err != nil {
		return err
	}
	if err := accountChanged(result); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM password_reset_tokens WHERE email IN (SELECT email FROM users WHERE id = ?)`, session.user.ID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM ebilling_go_sessions WHERE user_id = ? AND token_hash <> ?`, session.user.ID, session.key); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE ebilling_go_sessions SET auth_stamp = ?, confirmed_at = NULL WHERE token_hash = ?`, accountDigest(hash), session.key); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Server) deleteProfile(w http.ResponseWriter, r *http.Request) {
	session := requestSession(r)
	user := session.user
	if !accountPasswordMatches(session.password, r.PostFormValue("password")) {
		s.profilePage(w, r, accountForm{Name: user.Name, Email: user.Email, Section: "delete", Error: "Password saat ini salah.", ErrorField: "password"}, http.StatusUnprocessableEntity)
		return
	}
	if err := s.deleteAccount(r.Context(), user.ID, session.password); err != nil {
		if errors.Is(err, errAccountConflict) || errors.Is(err, sql.ErrNoRows) {
			fail(w, r, http.StatusConflict, "Akun sudah berubah. Muat ulang halaman.")
			return
		}
		s.accountError(w, r, "delete profile", err)
		return
	}
	s.sessionCookie(w, r, "", -1)
	http.Redirect(w, r, "/", http.StatusFound)
}

func (s *Server) deleteAccount(ctx context.Context, id int64, password string) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	query := `SELECT email FROM users WHERE id = ? AND role = 'admin'`
	args := []any{id}
	if password != "" {
		query = `SELECT email FROM users WHERE id = ? AND password = ?`
		args = append(args, password)
	}
	var email string
	if err := tx.QueryRowContext(ctx, query+s.lockUser(), args...).Scan(&email); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM password_reset_tokens WHERE email = ?`, email); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM personal_access_tokens WHERE tokenable_id = ? AND tokenable_type = ?`, id, `App\Models\User`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM ebilling_go_sessions WHERE user_id = ?`, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM users WHERE id = ?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

type adminList struct {
	Admins                     []AccountUser
	Page, Previous, Next, Last int64
	Offset                     int
	Total, FirstItem, LastItem int64
	PageNumbers                []adminPageNumber
}

type adminPageNumber struct {
	Number  int64
	Current bool
	Gap     bool
}

func (s *Server) listAdmins(w http.ResponseWriter, r *http.Request) {
	page, err := strconv.ParseInt(r.URL.Query().Get("page"), 10, 32)
	if err != nil || page < 1 {
		page = 1
	}
	const limit = 10
	data := adminList{Page: page}
	if err := s.DB.QueryRowContext(r.Context(), `SELECT COUNT(*) FROM users WHERE role = 'admin'`).Scan(&data.Total); err != nil {
		s.accountError(w, r, "count admins", err)
		return
	}
	data.Last = max(1, (data.Total+limit-1)/limit)
	if page > data.Last {
		page = data.Last
	}
	data.Page = page
	data.Offset = int((page-1)*limit) + 1
	if data.Total > 0 {
		data.FirstItem = int64(data.Offset)
		data.LastItem = min(int64(page*limit), data.Total)
	}
	rows, err := s.DB.QueryContext(r.Context(), `SELECT id, name, email FROM users WHERE role = 'admin' ORDER BY created_at DESC, id DESC LIMIT ? OFFSET ?`, limit, (page-1)*limit)
	if err != nil {
		s.accountError(w, r, "list admins", err)
		return
	}
	defer rows.Close()
	for rows.Next() {
		var user AccountUser
		if err := rows.Scan(&user.ID, &user.Name, &user.Email); err != nil {
			s.accountError(w, r, "read admin", err)
			return
		}
		data.Admins = append(data.Admins, user)
	}
	if err := rows.Err(); err != nil {
		s.accountError(w, r, "read admin list", err)
		return
	}
	if page > 1 {
		data.Previous = page - 1
	}
	if int64(page) < data.Last {
		data.Next = page + 1
	}
	if data.Last > 1 {
		previous := int64(0)
		for number := int64(1); number <= data.Last; number++ {
			if number > 3 && number < data.Last-2 && (number < page-3 || number > page+3) {
				continue
			}
			if previous > 0 && number-previous > 1 {
				data.PageNumbers = append(data.PageNumbers, adminPageNumber{Gap: true})
			}
			data.PageNumbers = append(data.PageNumbers, adminPageNumber{Number: number, Current: number == page})
			previous = number
		}
	}
	s.page(w, r, "Akses Admin", data, "account-admins")
}

func adminID(r *http.Request) int64 {
	id, _ := strconv.ParseInt(r.PathValue("user"), 10, 64)
	return id
}

func (s *Server) adminForm(w http.ResponseWriter, r *http.Request, form accountForm, status int) {
	title := "Tambah Admin"
	if form.ID > 0 {
		title = "Edit Admin"
	}
	s.pageStatus(w, r, status, title, form, "account-admin-form")
}

func (s *Server) newAdmin(w http.ResponseWriter, r *http.Request) {
	s.adminForm(w, r, accountForm{}, http.StatusOK)
}

func (s *Server) editAdmin(w http.ResponseWriter, r *http.Request) {
	form := accountForm{ID: adminID(r)}
	err := s.DB.QueryRowContext(r.Context(), `SELECT name, email FROM users WHERE id = ? AND role = 'admin'`, form.ID).Scan(&form.Name, &form.Email)
	if errors.Is(err, sql.ErrNoRows) {
		fail(w, r, http.StatusNotFound, "Admin tidak ditemukan.")
		return
	}
	if err != nil {
		s.accountError(w, r, "find admin", err)
		return
	}
	s.adminForm(w, r, form, http.StatusOK)
}

func (s *Server) saveAdmin(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	form := accountDetails(r)
	form.ID = adminID(r)
	if r.Method == http.MethodPut {
		var exists bool
		if err := s.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE id = ? AND role = 'admin')`, form.ID).Scan(&exists); err != nil {
			s.accountError(w, r, "find admin for update", err)
			return
		}
		if !exists {
			fail(w, r, http.StatusNotFound, "Admin tidak ditemukan.")
			return
		}
	}
	form.Error = form.validateDetails(false)
	if form.Error != "" {
		form.ErrorField = "email"
		if form.Name == "" || utf8.RuneCountInString(form.Name) > 255 {
			form.ErrorField = "name"
		}
	}
	password := r.PostFormValue("password")
	if form.Error == "" && (password != "" || form.ID == 0) {
		form.Error = accountPasswordError(password, r.PostFormValue("password_confirmation"))
	}
	if form.Error == "" {
		duplicate, err := s.accountEmailExists(ctx, form.ID, form.Email)
		if err != nil {
			s.accountError(w, r, "check admin email", err)
			return
		}
		if duplicate {
			form.Error = "Email sudah digunakan."
		}
	}
	if form.Error != "" {
		s.adminForm(w, r, form, http.StatusUnprocessableEntity)
		return
	}
	var hash string
	if password != "" {
		created, err := makeAccountPassword(password)
		if err != nil {
			s.accountError(w, r, "hash admin password", err)
			return
		}
		hash = created
	}
	message := "Data admin berhasil diperbarui."
	var err error
	if form.ID == 0 {
		now := s.Now().UTC()
		_, err = s.DB.ExecContext(ctx, `INSERT INTO users (name, email, password, role, created_at, updated_at) VALUES (?, ?, ?, 'admin', ?, ?)`, form.Name, form.Email, hash, now, now)
		message = "Admin berhasil ditambahkan."
	} else {
		err = s.saveAccountDetails(ctx, form.ID, form.Name, form.Email, hash, true)
	}
	if errors.Is(err, sql.ErrNoRows) {
		fail(w, r, http.StatusNotFound, "Admin tidak ditemukan.")
		return
	}
	if accountDuplicate(err) {
		form.Error = "Email sudah digunakan."
		s.adminForm(w, r, form, http.StatusUnprocessableEntity)
		return
	}
	if err != nil {
		s.accountError(w, r, "save admin", err)
		return
	}
	setFlash(w, message)
	http.Redirect(w, r, "/owner/admin", http.StatusFound)
}

func (s *Server) deleteAdmin(w http.ResponseWriter, r *http.Request) {
	id := adminID(r)
	if id == currentUser(r).ID {
		fail(w, r, http.StatusNotFound, "Admin tidak ditemukan.")
		return
	}
	if err := s.deleteAccount(r.Context(), id, ""); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			fail(w, r, http.StatusNotFound, "Admin tidak ditemukan.")
			return
		}
		s.accountError(w, r, "delete admin", err)
		return
	}
	setFlash(w, "Admin berhasil dihapus.")
	http.Redirect(w, r, "/owner/admin", http.StatusFound)
}
