package main

import (
	"bytes"
	"context"
	"database/sql"
	"embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"math"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata"

	laravel "go.laravel.com"
	"go.laravel.com/cache"
	"go.laravel.com/config"
	"go.laravel.com/console"
	"go.laravel.com/db"
	"go.laravel.com/db/mysql"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/routing"
	"go.laravel.com/schedule"
)

//go:embed views/*.html assets/*
var appFiles embed.FS

type Server struct {
	DB       *sql.DB
	Location *time.Location
	Dialect  string
	Now      func() time.Time
	Log      *slog.Logger
	Account  AccountConfig
	Prism    prismConfig
	views    *template.Template
}

func main() {
	if err := run(); err != nil {
		slog.Error("e_billing", "error", err)
		os.Exit(1)
	}
}

func run() error {
	root, err := os.Getwd()
	if err != nil {
		return err
	}
	env := config.ReadEnv(root)
	store, err := db.Open(db.Config{
		URL: env.String("DATABASE_URL", "sqlite:ebilling.sqlite"), BasePath: root,
	}, mysql.Driver, sqlite.Driver)
	if err != nil {
		return fmt.Errorf("open billing database: %w", err)
	}
	defer store.Close()
	s, err := newServer(store, configAccount(env), prismConfig{
		Enabled: env.Bool("SYNC_ENABLED", false),
		URL:     env.String("SYNC_PRISM_URL", ""),
		APIKey:  env.String("SYNC_PRISM_API_KEY", ""),
		Secret:  env.String("SYNC_PRISM_SECRET", ""),
	})
	if err != nil {
		return err
	}
	app, err := laravel.New(s.options(env, store))
	if err != nil {
		return err
	}
	defer app.Close()
	return app.Run(context.Background())
}

func newServer(store *db.DB, account AccountConfig, prism prismConfig) (*Server, error) {
	loc, err := time.LoadLocation("Asia/Jakarta")
	if err != nil {
		return nil, err
	}
	views, err := template.New("").Funcs(template.FuncMap{
		"money":        money,
		"moneyCompact": func(v any) string { return strings.Replace(money(v), "Rp ", "Rp", 1) },
		"date":         date,
		"dateSlash":    dateSlash,
		"chartData":    chartData,
		"chartLabels": func(chart billingChart) string {
			labels := make([]string, 0, len(chart.Rows))
			for _, row := range chart.Rows {
				labels = append(labels, row.Label)
			}
			encoded, _ := json.Marshal(labels)
			return string(encoded)
		},
		"add":       func(a, b int) int { return a + b },
		"year":      func() int { return time.Now().Year() },
		"hasPrefix": strings.HasPrefix,
		"initial": func(value string) string {
			for _, r := range value {
				return strings.ToUpper(string(r))
			}
			return ""
		},
	}).ParseFS(appFiles, "views/*.html")
	if err != nil {
		return nil, fmt.Errorf("parse billing views: %w", err)
	}
	dialect := store.Dialect().String()
	switch dialect {
	case "mariadb":
		dialect = "mysql"
	case "sqlite":
		store.Pool().SetMaxOpenConns(1)
	}
	return &Server{
		DB: store.Pool(), Dialect: dialect, Location: loc, Now: time.Now, Log: appLogger(),
		Account: account, Prism: prism, views: views,
	}, nil
}

func (s *Server) options(env *config.Env, store *db.DB) laravel.Options {
	assets, err := fs.Sub(appFiles, "assets")
	if err != nil {
		panic(err)
	}
	buildAssets, err := fs.Sub(appFiles, "assets/build/assets")
	if err != nil {
		panic(err)
	}
	return laravel.Options{
		Env:     env,
		DB:      store,
		Logger:  s.Log,
		Mailers: s.accountMailers(),
		Configure: func(cfg *config.Config, env *config.Env) {
			cfg.App.Name = "eBilling ISP"
			cfg.App.URL = strings.TrimRight(env.String("APP_URL", "http://127.0.0.1:8080"), "/")
			for name, disk := range cfg.Filesystems.Disks {
				if local, ok := disk.(config.LocalDisk); ok {
					local.Mount = ""
					cfg.Filesystems.Disks[name] = local
				}
			}
		},
		Routes: laravel.Routes{
			Bare: func(route *routing.Router, _ *config.Config) {
				route.Handle("GET /assets/{file...}", http.StripPrefix("/assets/", http.FileServerFS(assets)))
				route.Handle("GET /build/assets/{file...}", http.StripPrefix("/build/assets/", http.FileServerFS(buildAssets)))
				route.Handle("GET /up", http.HandlerFunc(s.health))
				s.registerRoutes(laravelRoutes{router: route, session: s.session})
			},
		},
		Commands: s.commands(),
		Schedule: func(_ context.Context, plan *schedule.Schedule) {
			plan.UseCache(cache.New(cache.NewDatabaseStore(store, "go_cache", store, "go_cache_locks"), "ebilling:"))
			// Laravel evaluates cron in UTC. Jakarta is UTC+7 year-round.
			// The final day at 17:05 UTC is the first day at 00:05 in Jakarta.
			plan.Call("generate-monthly-payments", func(ctx context.Context) error {
				_, err := s.generateMonthly(ctx)
				return err
			}).LastDayOfMonth("17:05").WithoutOverlapping()
		},
	}
}

type routeRegistrar interface {
	HandleFunc(string, http.HandlerFunc)
}

type laravelRoutes struct {
	router  *routing.Router
	session func(http.Handler) http.Handler
}

func (r laravelRoutes) HandleFunc(pattern string, handler http.HandlerFunc) {
	r.router.Handle(pattern, r.session(handler))
}

func (s *Server) registerRoutes(routes routeRegistrar) {
	routes.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/login", http.StatusFound)
	})
	routes.HandleFunc("GET /api/user", s.apiUser)
	routes.HandleFunc("GET /api/migration/stats", s.apiMigrationStats)
	s.registerAccount(routes)
	s.registerCatalog(routes)
	s.registerBilling(routes)
}

func appLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{
		ReplaceAttr: func(_ []string, attr slog.Attr) slog.Attr {
			if attr.Key == slog.MessageKey {
				message := attr.Value.String()
				for _, endpoint := range []string{"/reset-password/", "/verify-email/"} {
					before, after, found := strings.Cut(message, endpoint)
					if found {
						_, status, _ := strings.Cut(after, " ")
						return slog.String(slog.MessageKey, strings.TrimSpace(before+endpoint+"[redacted] "+status))
					}
				}
			}
			return attr
		},
	}))
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := s.DB.PingContext(ctx); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"status": "down", "down": []string{"database"}})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(value); err != nil {
		slog.Debug("write response", "error", err)
	}
}

func fail(w http.ResponseWriter, _ *http.Request, status int, message string) {
	http.Error(w, message, status)
}

type pageView struct {
	Title, Path, CSRF, Flash, ErrorFlash string
	FromUnpaid, FromPaid                 bool
	GuestShell                           bool
	User                                 *AccountUser
	Data                                 any
	Body                                 template.HTML
}

func (s *Server) page(w http.ResponseWriter, r *http.Request, title string, data any, bodyTemplate string) {
	s.pageStatus(w, r, http.StatusOK, title, data, bodyTemplate)
}

func (s *Server) pageStatus(w http.ResponseWriter, r *http.Request, status int, title string, data any, bodyTemplate string) {
	view := pageView{
		Title: title, Path: r.URL.Path, User: currentUser(r), CSRF: csrfToken(r), Data: data,
		FromUnpaid: r.URL.Query().Get("from_unpaid") == "1", FromPaid: r.URL.Query().Get("from_paid") == "1",
		GuestShell: bodyTemplate == "account-reset" || bodyTemplate == "account-confirm" || bodyTemplate == "account-verify",
	}
	view.Flash = takeFlash(w, r, "ebilling_flash")
	view.ErrorFlash = takeFlash(w, r, "ebilling_error")
	var body, page bytes.Buffer
	if err := s.views.ExecuteTemplate(&body, bodyTemplate, view); err != nil {
		s.Log.Error("render page body", "view", bodyTemplate, "error", err)
		fail(w, r, http.StatusInternalServerError, "Halaman gagal dimuat.")
		return
	}
	view.Body = template.HTML(body.String())
	if err := s.views.ExecuteTemplate(&page, "layout", view); err != nil {
		s.Log.Error("render page layout", "error", err)
		fail(w, r, http.StatusInternalServerError, "Halaman gagal dimuat.")
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if _, err := page.WriteTo(w); err != nil {
		s.Log.Debug("write page response", "error", err)
	}
}

func setFlash(w http.ResponseWriter, message string) {
	writeFlash(w, "ebilling_flash", message)
}

func setErrorFlash(w http.ResponseWriter, message string) {
	writeFlash(w, "ebilling_error", message)
}

func writeFlash(w http.ResponseWriter, name, message string) {
	http.SetCookie(w, &http.Cookie{
		Name: name, Value: base64.RawURLEncoding.EncodeToString([]byte(message)), Path: "/",
		HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: 120,
	})
}

func takeFlash(w http.ResponseWriter, r *http.Request, name string) string {
	cookie, err := r.Cookie(name)
	if err != nil {
		return ""
	}
	http.SetCookie(w, &http.Cookie{Name: name, Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	message, err := base64.RawURLEncoding.DecodeString(cookie.Value)
	if err != nil || len(message) > 512 {
		return ""
	}
	return string(message)
}

func money(v any) string {
	amount, err := strconv.ParseFloat(fmt.Sprint(v), 64)
	if err != nil {
		return "Rp 0"
	}
	whole := strconv.FormatInt(int64(math.Round(amount)), 10)
	sign := ""
	if strings.HasPrefix(whole, "-") {
		sign, whole = "-", whole[1:]
	}
	var display strings.Builder
	for i, part := range whole {
		if i > 0 && (len(whole)-i)%3 == 0 {
			display.WriteByte('.')
		}
		display.WriteRune(part)
	}
	return "Rp " + sign + display.String()
}

func date(v any) string {
	switch value := v.(type) {
	case nil:
		return "-"
	case string:
		if value == "" {
			return "-"
		}
		if parsed, err := time.Parse("2006-01-02", value); err == nil {
			return date(parsed)
		}
		return value
	case time.Time:
		if !value.IsZero() {
			return value.Format("02-01-2006")
		}
	case *time.Time:
		if value != nil {
			return date(*value)
		}
	case sql.NullTime:
		if value.Valid {
			return date(value.Time)
		}
	}
	return "-"
}

func dateSlash(v any) string {
	value := date(v)
	if value == "-" {
		return value
	}
	return strings.ReplaceAll(value, "-", "/")
}

type appCommand struct {
	name, description string
	run               func(context.Context, *console.Console) error
}

func (c appCommand) Name() string        { return c.name }
func (c appCommand) Description() string { return c.description }
func (c appCommand) Run(ctx context.Context, terminal *console.Console) error {
	return c.run(ctx, terminal)
}

func (s *Server) commands() []laravel.Command {
	return []laravel.Command{
		appCommand{"billing:setup", "Siapkan tabel e_billing dan sesi Go", func(ctx context.Context, c *console.Console) error {
			if err := s.setupSchema(ctx); err != nil {
				return err
			}
			c.Info("Skema e_billing siap.")
			return nil
		}},
		appCommand{"billing:seed-demo", "Isi database SQLite baru dengan data demo", func(ctx context.Context, c *console.Console) error {
			if err := s.seedDemo(ctx); err != nil {
				return err
			}
			c.Info("Data demo siap.")
			return nil
		}},
		appCommand{"app:generate-monthly-payments", "Generate tagihan bulanan", func(ctx context.Context, c *console.Console) error {
			count, err := s.generateMonthly(ctx)
			if err != nil {
				return err
			}
			c.Infof("%d tagihan baru.", count)
			return nil
		}},
		appCommand{"sync:work", "Kirim antrian outbox ke Prism", func(ctx context.Context, _ *console.Console) error {
			return s.workPrism(ctx)
		}},
		appCommand{"sync:baseline", "Impor data e_billing ke Prism", func(ctx context.Context, c *console.Console) error {
			if err := s.syncBaseline(ctx); err != nil {
				return err
			}
			c.Info("Baseline selesai.")
			return nil
		}},
		appCommand{"sync:reconcile", "Bandingkan jumlah data e_billing dan Prism", s.syncReconcile},
		appCommand{"sync:retry-failed", "Aktifkan lagi pengiriman event Prism yang gagal", func(ctx context.Context, c *console.Console) error {
			count, err := s.retryFailedPrism(ctx)
			if err != nil {
				return err
			}
			c.Infof("%d event siap dikirim ulang.", count)
			return nil
		}},
	}
}

func requirePrism(prism prismConfig) error {
	if !prism.Enabled {
		return errors.New("sync Prism belum diaktifkan")
	}
	if prism.URL == "" || prism.APIKey == "" || prism.Secret == "" {
		return errors.New("lengkapi konfigurasi URL, API key, dan signing secret Prism")
	}
	return nil
}
