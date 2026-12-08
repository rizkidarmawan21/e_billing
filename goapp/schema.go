package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"
)

func (s *Server) setupSchema(ctx context.Context) error {
	if s.Dialect != "sqlite" && s.Dialect != "mysql" {
		return fmt.Errorf("unsupported database dialect %q", s.Dialect)
	}
	id, foreignID, dateTime, text, enum, jsonColumn, collate, suffix :=
		"INTEGER PRIMARY KEY", "INTEGER", "DATETIME", "TEXT", "TEXT", "TEXT", " COLLATE NOCASE", ""
	if s.Dialect == "mysql" {
		id, foreignID, dateTime, text, enum, jsonColumn, collate, suffix =
			"BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY", "BIGINT UNSIGNED", "DATETIME", "TEXT",
			"ENUM('belum_bayar','lunas')", "JSON", "",
			" ENGINE=InnoDB DEFAULT CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci"
	}
	times := fmt.Sprintf("created_at %s NULL, updated_at %s NULL", dateTime, dateTime)
	tables := []struct {
		name string
		body string
	}{
		{"users", fmt.Sprintf(`
			id %s, name VARCHAR(255) NOT NULL, email VARCHAR(255)%s NOT NULL UNIQUE,
			email_verified_at %s NULL, password VARCHAR(255) NOT NULL,
			role VARCHAR(255) NOT NULL DEFAULT 'admin', remember_token VARCHAR(100) NULL, %s`,
			id, collate, dateTime, times)},
		{"password_reset_tokens", fmt.Sprintf(`
			email VARCHAR(255)%s PRIMARY KEY, token VARCHAR(255) NOT NULL, created_at %s NULL`, collate, dateTime)},
		{"personal_access_tokens", fmt.Sprintf(`
			id %s, tokenable_type VARCHAR(255) NOT NULL, tokenable_id %s NOT NULL,
			name VARCHAR(255) NOT NULL, token VARCHAR(64) NOT NULL UNIQUE, abilities %s NULL,
			last_used_at %s NULL, expires_at %s NULL, %s`, id, foreignID, text, dateTime, dateTime, times)},
		{"packages", fmt.Sprintf(`
			id %s, nama_paket VARCHAR(255)%s NOT NULL UNIQUE, kecepatan VARCHAR(255) NOT NULL,
			harga DECIMAL(12,2) NOT NULL, deskripsi %s NULL, %s`, id, collate, text, times)},
		{"customers", fmt.Sprintf(`
			id %s, kode_pelanggan VARCHAR(255)%s NOT NULL UNIQUE, nama VARCHAR(255) NOT NULL,
			no_hp VARCHAR(255) NOT NULL, alamat %s NOT NULL, package_id %s NULL, %s,
			FOREIGN KEY (package_id) REFERENCES packages(id) ON DELETE SET NULL`, id, collate, text, foreignID, times)},
		{"payments", fmt.Sprintf(`
			id %s, customer_id %s NOT NULL, package_id %s NOT NULL, periode VARCHAR(255)%s NOT NULL,
			tahun INTEGER NOT NULL, jumlah_tagihan DECIMAL(12,2) NOT NULL,
			status %s NOT NULL DEFAULT 'belum_bayar' CHECK (status IN ('belum_bayar','lunas')),
			tanggal_bayar DATE NULL, %s, UNIQUE (customer_id, periode, tahun),
			FOREIGN KEY (customer_id) REFERENCES customers(id) ON DELETE CASCADE,
			FOREIGN KEY (package_id) REFERENCES packages(id) ON DELETE RESTRICT`,
			id, foreignID, foreignID, collate, enum, times)},
		{"go_cache", "`key` VARCHAR(255) PRIMARY KEY, value TEXT NOT NULL, expiration DATETIME NOT NULL"},
		{"go_cache_locks", "`key` VARCHAR(255) PRIMARY KEY, owner VARCHAR(255) NOT NULL, expiration DATETIME NOT NULL"},
		{"go_prism_lease", "id INTEGER PRIMARY KEY, holder VARCHAR(64) NOT NULL, expires BIGINT NOT NULL"},
		{"sync_outbox", fmt.Sprintf(`
			id %s, entity VARCHAR(20) NOT NULL, event VARCHAR(20) NOT NULL, old_id %s NOT NULL,
			event_id VARCHAR(64) NOT NULL UNIQUE, payload %s NOT NULL,
			processed BOOLEAN NOT NULL DEFAULT FALSE, attempts INTEGER NOT NULL DEFAULT 0,
			last_error %s NULL, %s`, id, foreignID, jsonColumn, text, times)},
	}
	for _, table := range tables {
		if _, err := s.DB.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS "+table.name+" ("+table.body+")"+suffix); err != nil {
			return fmt.Errorf("setup table %s: %w", table.name, err)
		}
	}
	if s.Dialect == "sqlite" {
		if _, err := s.DB.ExecContext(ctx, "CREATE INDEX IF NOT EXISTS sync_outbox_processed_id_index ON sync_outbox (processed, id)"); err != nil {
			return fmt.Errorf("index sync outbox: %w", err)
		}
	}
	insertLease := "INSERT OR IGNORE INTO go_prism_lease (id, holder, expires) VALUES (1, '', 0)"
	if s.Dialect == "mysql" {
		insertLease = "INSERT INTO go_prism_lease (id, holder, expires) VALUES (1, '', 0) ON DUPLICATE KEY UPDATE id = id"
	}
	if _, err := s.DB.ExecContext(ctx, insertLease); err != nil {
		return fmt.Errorf("setup Prism lease: %w", err)
	}
	return s.setupAccountSchema(ctx)
}

func (s *Server) seedDemo(ctx context.Context) error {
	if s.Dialect != "sqlite" || s.Prism.Enabled {
		return errors.New("data demo hanya untuk SQLite lokal dengan sync nonaktif")
	}
	password := os.Getenv("BILLING_DEMO_PASSWORD")
	if utf8.RuneCountInString(password) < 12 || len(password) > 72 {
		return errors.New("atur BILLING_DEMO_PASSWORD dengan minimal 12 karakter dan maksimal 72 byte")
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, table := range []string{"users", "customers", "packages", "payments"} {
		var count int
		if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+table).Scan(&count); err != nil {
			return err
		}
		if count != 0 {
			return errors.New("database demo harus kosong")
		}
	}
	now := s.Now().UTC()
	for _, member := range []struct{ name, email, role string }{
		{"Owner Demo", "owner@example.test", "owner"},
		{"Admin Demo", "admin@example.test", "admin"},
	} {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO users (name, email, email_verified_at, password, role, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?)`, member.name, member.email, now, hash, member.role, now, now); err != nil {
			return err
		}
	}
	for i, pack := range []struct{ name, speed, price string }{
		{"Internet 20 Mbps", "20 Mbps", "150000.00"},
		{"Internet 50 Mbps", "50 Mbps", "250000.00"},
	} {
		result, err := tx.ExecContext(ctx, `
			INSERT INTO packages (nama_paket, kecepatan, harga, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?)`, pack.name, pack.speed, pack.price, now, now)
		if err != nil {
			return err
		}
		id, err := result.LastInsertId()
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO customers (kode_pelanggan, nama, no_hp, alamat, package_id, created_at, updated_at)
			VALUES (?, ?, '', '', ?, ?, ?)`, fmt.Sprintf("DEMO-%02d", i+1), "Pelanggan "+strings.TrimSuffix(pack.speed, " Mbps"), id, now, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}
