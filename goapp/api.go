package main

import (
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"errors"
	"net/http"
	"strconv"
	"strings"
)

func (s *Server) apiAccount(w http.ResponseWriter, r *http.Request) (int64, bool) {
	if user := currentUser(r); user != nil {
		return user.ID, true
	}
	unauthenticated := func() (int64, bool) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"message": "Unauthenticated."})
		return 0, false
	}
	scheme, signed, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	if !strings.EqualFold(scheme, "Bearer") || signed == "" || len(signed) > 256 {
		return unauthenticated()
	}
	tokenID, secret, hasID := strings.Cut(signed, "|")
	if !hasID {
		secret = signed
	}
	digest := sha256.Sum256([]byte(secret))
	hash := hex.EncodeToString(digest[:])
	query := `SELECT id, tokenable_id, tokenable_type, token, expires_at FROM personal_access_tokens WHERE token = ?`
	var selector any = hash
	if hasID {
		id, err := strconv.ParseInt(tokenID, 10, 64)
		if err != nil || id <= 0 || secret == "" {
			return unauthenticated()
		}
		query = `SELECT id, tokenable_id, tokenable_type, token, expires_at FROM personal_access_tokens WHERE id = ?`
		selector = id
	}
	var id, userID int64
	var kind, stored string
	var expiry sql.NullTime
	err := s.DB.QueryRowContext(r.Context(), query, selector).Scan(&id, &userID, &kind, &stored, &expiry)
	if errors.Is(err, sql.ErrNoRows) {
		return unauthenticated()
	}
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"message": "Service unavailable."})
		return 0, false
	}
	if kind != `App\Models\User` || subtle.ConstantTimeCompare([]byte(stored), []byte(hash)) != 1 ||
		(expiry.Valid && !expiry.Time.After(s.Now())) {
		return unauthenticated()
	}
	var found int
	if err := s.DB.QueryRowContext(r.Context(), "SELECT 1 FROM users WHERE id = ?", userID).Scan(&found); errors.Is(err, sql.ErrNoRows) {
		return unauthenticated()
	} else if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"message": "Service unavailable."})
		return 0, false
	}
	if _, err := s.DB.ExecContext(r.Context(), "UPDATE personal_access_tokens SET last_used_at = ? WHERE id = ?", s.Now().UTC(), id); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"message": "Service unavailable."})
		return 0, false
	}
	return userID, true
}

func (s *Server) apiUser(w http.ResponseWriter, r *http.Request) {
	id, ok := s.apiAccount(w, r)
	if !ok {
		return
	}
	var name, email, role string
	var verified, created, updated sql.NullTime
	err := s.DB.QueryRowContext(r.Context(), `SELECT name, email, role, email_verified_at, created_at, updated_at
		FROM users WHERE id = ?`, id).Scan(&name, &email, &role, &verified, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"message": "Unauthenticated."})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"message": "Service unavailable."})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id": id, "name": name, "email": email, "role": role,
		"email_verified_at": prismTimestamp(verified), "created_at": prismTimestamp(created), "updated_at": prismTimestamp(updated),
	})
}

func (s *Server) apiMigrationStats(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.apiAccount(w, r); !ok {
		return
	}
	data := make(map[string]any, len(prismEntities)+1)
	for _, entity := range prismEntities {
		var count int
		var updated sql.NullString
		err := s.DB.QueryRowContext(r.Context(), "SELECT COUNT(*), MAX(updated_at) FROM "+entity.table).Scan(&count, &updated)
		if err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"message": "Service unavailable."})
			return
		}
		data[entity.table] = map[string]any{"count": count, "max_updated_at": nullString(updated)}
	}
	var pending int
	if err := s.DB.QueryRowContext(r.Context(), "SELECT COUNT(*) FROM sync_outbox WHERE processed = FALSE").Scan(&pending); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"message": "Service unavailable."})
		return
	}
	data["outbox_pending"] = pending
	writeJSON(w, http.StatusOK, data)
}
