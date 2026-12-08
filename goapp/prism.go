package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"go.laravel.com/console"
)

type prismConfig struct {
	Enabled             bool
	URL, APIKey, Secret string
}

type prismEvent struct {
	ID     string          `json:"event_id"`
	Entity string          `json:"entity"`
	Action string          `json:"action"`
	Data   json.RawMessage `json:"data"`
}

type prismResponse struct {
	Results []struct {
		OK bool `json:"ok"`
	} `json:"results"`
	Counts map[string]int `json:"counts"`
}

const prismMaxAttempts = 3

var prismEntities = []struct {
	name, table string
}{{"package", "packages"}, {"customer", "customers"}, {"payment", "payments"}}

type prismQuerier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func packageCode(id int64, name string) string {
	var code strings.Builder
	for _, ch := range name {
		if ch >= 'a' && ch <= 'z' {
			ch -= 'a' - 'A'
		}
		if ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' {
			code.WriteRune(ch)
			if code.Len() == 12 {
				break
			}
		}
	}
	if code.Len() == 0 {
		code.WriteString("PKG")
	}
	return fmt.Sprintf("%s%03d", code.String(), id%1000)
}

func prismPayload(ctx context.Context, db prismQuerier, entity string, id int64, baseline bool) (json.RawMessage, error) {
	data := make(map[string]any)
	if baseline {
		data["id"] = id
	} else {
		data["id"] = strconv.FormatInt(id, 10)
	}
	var created, updated, paid sql.NullTime
	var relatedID sql.NullInt64
	var relatedName, customerCode, description sql.NullString
	var name, speed, code, price, phone, address, month, status string
	var year int
	switch entity {
	case "package":
		err := db.QueryRowContext(ctx, `SELECT nama_paket, kecepatan, harga, deskripsi, updated_at
			FROM packages WHERE id = ?`, id).Scan(&name, &speed, &price, &description, &updated)
		if err != nil {
			return nil, err
		}
		data["code"] = packageCode(id, name)
		data["nama_paket"], data["kecepatan"], data["harga"] = name, speed, prismMoney(price)
		data["deskripsi"] = nullString(description)
	case "customer":
		err := db.QueryRowContext(ctx, `SELECT c.kode_pelanggan, c.nama, c.no_hp, c.alamat, c.created_at, c.updated_at, p.id, p.nama_paket
			FROM customers c LEFT JOIN packages p ON p.id = c.package_id WHERE c.id = ?`, id).
			Scan(&code, &name, &phone, &address, &created, &updated, &relatedID, &relatedName)
		if err != nil {
			return nil, err
		}
		data["kode_pelanggan"], data["nama"], data["no_hp"], data["alamat"] = code, name, phone, address
		data["package_code"], data["created_at"] = nullPackageCode(relatedID, relatedName), prismTimestamp(created)
	case "payment":
		err := db.QueryRowContext(ctx, `SELECT c.kode_pelanggan, p.id, p.nama_paket, t.periode, t.tahun,
			t.jumlah_tagihan, t.status, t.tanggal_bayar, t.updated_at
			FROM payments t LEFT JOIN customers c ON c.id = t.customer_id
			LEFT JOIN packages p ON p.id = t.package_id WHERE t.id = ?`, id).
			Scan(&customerCode, &relatedID, &relatedName, &month, &year, &price, &status, &paid, &updated)
		if err != nil {
			return nil, err
		}
		data["customer_code"], data["package_code"] = nullString(customerCode), nullPackageCode(relatedID, relatedName)
		data["periode"], data["tahun"], data["jumlah_tagihan"], data["status"] = month, year, prismMoney(price), status
		data["tanggal_bayar"] = nil
		if paid.Valid {
			data["tanggal_bayar"] = paid.Time.Format(time.DateOnly)
		}
	default:
		return nil, fmt.Errorf("unknown sync entity %q", entity)
	}
	if !baseline || entity == "payment" {
		data["updated_at"] = prismTimestamp(updated)
	}
	return json.Marshal(data)
}

func prismTimestamp(t sql.NullTime) any {
	if t.Valid {
		return t.Time.UTC().Format("2006-01-02T15:04:05.000000Z")
	}
	return nil
}

func prismMoney(value string) string {
	n, err := strconv.ParseFloat(value, 64)
	if err != nil {
		return value
	}
	return strconv.FormatFloat(n, 'f', 2, 64)
}

func nullString(s sql.NullString) any {
	if s.Valid {
		return s.String
	}
	return nil
}

func nullPackageCode(id sql.NullInt64, name sql.NullString) any {
	if id.Valid && name.Valid {
		return packageCode(id.Int64, name.String)
	}
	return nil
}

func (s *Server) syncChange(ctx context.Context, tx *sql.Tx, entity, action string, id int64) error {
	if !s.Prism.Enabled {
		return nil
	}
	switch entity {
	case "packages":
		entity = "package"
	case "customers":
		entity = "customer"
	case "payments":
		entity = "payment"
	}
	switch action {
	case "create", "update", "delete":
		action += "d"
	case "created", "updated", "deleted":
	default:
		return fmt.Errorf("unknown sync action %q", action)
	}
	payload, err := prismPayload(ctx, tx, entity, id, false)
	if err != nil {
		return fmt.Errorf("prepare %s outbox: %w", entity, err)
	}
	now := s.Now().UTC()
	_, err = tx.ExecContext(ctx, `INSERT INTO sync_outbox
		(entity, event, old_id, event_id, payload, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		entity, action, id, randomKey(), string(payload), now, now)
	return err
}

func randomKey() string {
	var bytes [24]byte
	rand.Read(bytes[:])
	return hex.EncodeToString(bytes[:])
}

func (p prismConfig) request(ctx context.Context, endpoint string, events []prismEvent) (prismResponse, error) {
	var result prismResponse
	base, err := url.Parse(p.URL)
	if err != nil || base.Host == "" || base.User != nil || base.RawQuery != "" || base.Fragment != "" ||
		(base.Scheme != "http" && base.Scheme != "https") {
		return result, errors.New("URL Prism tidak valid")
	}
	target := strings.TrimRight(base.String(), "/") + endpoint
	method, body := http.MethodGet, []byte(nil)
	if events != nil {
		method = http.MethodPost
		body, err = json.Marshal(struct {
			Events []prismEvent `json:"events"`
		}{events})
		if err != nil {
			return result, err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(body))
	if err != nil {
		return result, errors.New("buat request Prism")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-API-Key", p.APIKey)
	if events != nil {
		mac := hmac.New(sha256.New, []byte(p.Secret))
		mac.Write(body)
		req.Header.Set("X-Signature", hex.EncodeToString(mac.Sum(nil)))
		req.Header.Set("Content-Type", "application/json")
	}
	client := http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	res, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
		return result, errors.New("koneksi Prism gagal")
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return result, fmt.Errorf("Prism HTTP %d", res.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&result); err != nil {
		return result, errors.New("respons Prism bukan JSON yang valid")
	}
	return result, nil
}

func (s *Server) workPrism(ctx context.Context) error {
	if err := requirePrism(s.Prism); err != nil {
		return err
	}
	holder := randomKey()
	for ctx.Err() == nil {
		worked, err := s.drainPrism(ctx, holder)
		if err != nil && ctx.Err() == nil {
			s.Log.Warn("sync Prism tertunda", "error", err)
		}
		delay := 2 * time.Second
		if worked {
			delay = 100 * time.Millisecond
		}
		select {
		case <-ctx.Done():
		case <-time.After(delay):
		}
	}
	return nil
}

func (s *Server) drainPrism(ctx context.Context, holder string) (bool, error) {
	now := s.Now().UTC()
	claim, err := s.DB.ExecContext(ctx, `UPDATE go_prism_lease SET holder = ?, expires = ?
		WHERE id = 1 AND (expires <= ? OR holder = ?)`, holder, now.Add(2*time.Minute).Unix(), now.Unix(), holder)
	if err != nil {
		return false, err
	}
	acquired, err := claim.RowsAffected()
	if err != nil || acquired == 0 {
		return false, err
	}
	defer func() {
		release, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		if _, err := s.DB.ExecContext(release, "UPDATE go_prism_lease SET expires = 0 WHERE id = 1 AND holder = ?", holder); err != nil {
			s.Log.Warn("release Prism lease", "error", err)
		}
	}()
	var rowID, oldID int64
	var attempts int
	var updated sql.NullTime
	var event prismEvent
	var payload string
	err = s.DB.QueryRowContext(ctx, `SELECT pending.id, pending.entity, pending.event, pending.old_id, pending.payload, pending.attempts, pending.updated_at
		FROM sync_outbox AS pending
		WHERE pending.processed = FALSE AND pending.attempts < ?
		AND NOT EXISTS (
			SELECT 1 FROM sync_outbox AS older
			WHERE older.processed = FALSE AND older.attempts >= ? AND older.id < pending.id
			AND older.entity = pending.entity AND older.old_id = pending.old_id
		)
		ORDER BY pending.id LIMIT 1`, prismMaxAttempts, prismMaxAttempts).
		Scan(&rowID, &event.Entity, &event.Action, &oldID, &payload, &attempts, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	retryDelays := []time.Duration{10 * time.Second, time.Minute, 5 * time.Minute}
	if attempts > 0 && updated.Valid && now.Sub(updated.Time) < retryDelays[min(attempts-1, len(retryDelays)-1)] {
		return false, nil
	}
	event.ID = fmt.Sprintf("%s:%d", event.Entity, oldID)
	event.Data = json.RawMessage(payload)
	result, err := s.Prism.request(ctx, "/api/sync/events", []prismEvent{event})
	if err == nil && (len(result.Results) != 1 || !result.Results[0].OK) {
		err = errors.New("event ditolak Prism")
	}
	if err != nil {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		_, saveErr := s.DB.ExecContext(ctx, `UPDATE sync_outbox SET attempts = attempts+1, last_error = ?, updated_at = ? WHERE id = ?`,
			err.Error(), s.Now().UTC(), rowID)
		return false, errors.Join(err, saveErr)
	}
	_, err = s.DB.ExecContext(ctx, "UPDATE sync_outbox SET processed = TRUE, last_error = NULL, updated_at = ? WHERE id = ?", s.Now().UTC(), rowID)
	return true, err
}

func (s *Server) retryFailedPrism(ctx context.Context) (int64, error) {
	result, err := s.DB.ExecContext(ctx, `UPDATE sync_outbox SET attempts = 0, last_error = NULL
		WHERE processed = FALSE AND attempts >= ?`, prismMaxAttempts)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

func (s *Server) syncBaseline(ctx context.Context) error {
	if err := requirePrism(s.Prism); err != nil {
		return err
	}
	for _, entity := range prismEntities {
		var after int64
		for {
			ids, err := s.syncIDs(ctx, entity.table, after)
			if err != nil {
				return err
			}
			if len(ids) == 0 {
				break
			}
			events := make([]prismEvent, 0, len(ids))
			for _, id := range ids {
				payload, err := prismPayload(ctx, s.DB, entity.name, id, true)
				if err != nil {
					return fmt.Errorf("prepare baseline %s:%d: %w", entity.name, id, err)
				}
				events = append(events, prismEvent{fmt.Sprintf("%s:%d", entity.name, id), entity.name, "created", payload})
			}
			result, err := s.Prism.request(ctx, "/api/sync/events", events)
			if err != nil {
				return err
			}
			if len(result.Results) != len(events) {
				return errors.New("jumlah respons Prism tidak cocok dengan batch")
			}
			for i, row := range result.Results {
				if !row.OK {
					return fmt.Errorf("baseline %s ditolak Prism", events[i].ID)
				}
			}
			after = ids[len(ids)-1]
		}
	}
	return nil
}

func (s *Server) syncIDs(ctx context.Context, table string, after int64) ([]int64, error) {
	rows, err := s.DB.QueryContext(ctx, "SELECT id FROM "+table+" WHERE id > ? ORDER BY id LIMIT 100", after)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (s *Server) syncReconcile(ctx context.Context, c *console.Console) error {
	if err := requirePrism(s.Prism); err != nil {
		return err
	}
	response, err := s.Prism.request(ctx, "/api/sync/stats", nil)
	if err != nil {
		return err
	}
	if response.Counts == nil {
		return errors.New("respons statistik Prism tidak lengkap")
	}
	var drift int
	for _, entity := range prismEntities {
		var count int
		if err := s.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+entity.table).Scan(&count); err != nil {
			return err
		}
		status := "OK"
		if count != response.Counts[entity.name] {
			drift++
			status = "DRIFT"
		}
		c.Infof("%s  e_billing %d  Prism %d  %s", entity.table, count, response.Counts[entity.name], status)
	}
	if drift > 0 {
		return fmt.Errorf("%d tabel berbeda", drift)
	}
	return nil
}
