package main

import (
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func catalogRequest(handler http.HandlerFunc, method, path, id string, form url.Values) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if id != "" {
		req.SetPathValue("id", id)
	}
	rec := httptest.NewRecorder()
	handler(rec, req)
	return rec
}

func TestCatalogCustomerInvoiceAndPackageDeleteProtection(t *testing.T) {
	s, _ := integrationServer(t, prismConfig{Enabled: true})
	s.Now = func() time.Time { return time.Date(2026, 12, 31, 18, 0, 0, 0, time.UTC) }
	ctx := t.Context()
	initial := url.Values{
		"nama_paket": {"Paket Awal"},
		"kecepatan":  {"10 Mbps"},
		"harga":      {"149000.25"},
	}
	rec := catalogRequest(s.catalogPackageSave, http.MethodPost, "/packages", "", initial)
	if rec.Code != http.StatusFound {
		t.Fatalf("package create status = %d, want 302", rec.Code)
	}
	rec = catalogRequest(s.catalogPackageSave, http.MethodPost, "/packages", "", initial)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "Nama paket sudah digunakan.") ||
		!strings.Contains(rec.Body.String(), `value="149000.25"`) {
		t.Fatalf("duplicate package form = %d, want validation with retained price", rec.Code)
	}
	fixtureExec(t, s.DB, `INSERT INTO packages (nama_paket, kecepatan, harga) VALUES ('Paket Baru','50 Mbps',250000)`)
	customer := url.Values{"kode_pelanggan": {"C1"}, "nama": {"Pelanggan Satu"}, "package_id": {"99"}}
	rec = catalogRequest(s.catalogCustomerSave, http.MethodPost, "/customers", "", customer)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "Pilih paket yang tersedia.") ||
		!strings.Contains(rec.Body.String(), `value="Pelanggan Satu"`) {
		t.Fatalf("invalid package form = %d, want validation with retained name", rec.Code)
	}
	customer.Set("package_id", "1")
	rec = catalogRequest(s.catalogCustomerSave, http.MethodPost, "/customers", "", customer)
	if rec.Code != http.StatusFound {
		t.Fatalf("customer create status = %d, want 302", rec.Code)
	}

	var month, status string
	var year int
	var packageID int64
	var amount float64
	err := s.DB.QueryRowContext(ctx, `SELECT periode, tahun, status, package_id, jumlah_tagihan
		FROM payments WHERE customer_id = 1`).Scan(&month, &year, &status, &packageID, &amount)
	if err != nil || month != "Januari" || year != 2027 || status != "belum_bayar" || packageID != 1 || amount != 149000.25 {
		t.Fatalf("first invoice = %s %d, %s, package %d, amount %.2f, err %v", month, year, status, packageID, amount, err)
	}
	var timestamp time.Time
	if err := s.DB.QueryRowContext(ctx, "SELECT created_at FROM payments WHERE customer_id = 1").Scan(&timestamp); err != nil ||
		!timestamp.Equal(s.Now()) {
		t.Fatalf("stored first invoice timestamp = %s, error %v", timestamp, err)
	}

	deletePackage := func(expectedError string) {
		t.Helper()
		rec := catalogRequest(s.catalogPackageDelete, http.MethodDelete, "/packages/1", "1", nil)
		flashReq := httptest.NewRequest(http.MethodGet, "/packages", nil)
		for _, cookie := range rec.Result().Cookies() {
			flashReq.AddCookie(cookie)
		}
		errorFlash := takeFlash(httptest.NewRecorder(), flashReq, "ebilling_error")
		if rec.Code != http.StatusFound || errorFlash != expectedError {
			t.Fatalf("package delete returned status %d and error %q; want 302 and %q", rec.Code, errorFlash, expectedError)
		}
	}
	deletePackage("Paket tidak dapat dihapus karena masih digunakan oleh customer.")

	customer.Set("package_id", "2")
	rec = catalogRequest(s.catalogCustomerSave, http.MethodPut, "/customers/1", "1", customer)
	if rec.Code != http.StatusFound {
		t.Fatalf("customer edit status = %d, want 302", rec.Code)
	}
	var count int
	if err := s.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM payments WHERE customer_id = 1").Scan(&count); err != nil || count != 1 {
		t.Fatalf("invoice count after customer edit = %d, err %v, want 1", count, err)
	}
	deletePackage("Paket tidak dapat dihapus karena memiliki riwayat pembayaran.")

	rec = catalogRequest(s.catalogCustomerDelete, http.MethodDelete, "/customers/1", "1", nil)
	if rec.Code != http.StatusFound {
		t.Fatalf("customer delete status = %d, want 302", rec.Code)
	}
	if err := s.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM payments WHERE customer_id = 1").Scan(&count); err != nil || count != 0 {
		t.Fatalf("cascade left %d payments, err %v", count, err)
	}
	deletePackage("")
	if _, err := s.catalogPackageByID(ctx, 1); err != sql.ErrNoRows {
		t.Fatalf("package lookup after delete returned %v, want sql.ErrNoRows", err)
	}

	var events string
	if err := s.DB.QueryRowContext(ctx, `SELECT GROUP_CONCAT(item, ',') FROM (
	    SELECT entity || ':' || event AS item FROM sync_outbox ORDER BY id
	)`).Scan(&events); err != nil || events != "package:created,customer:created,payment:created,customer:updated,customer:deleted,package:deleted" {
		t.Fatalf("catalog outbox events = %q, err %v", events, err)
	}
}

func TestCatalogHistoryPreservesCustomerScopeAndPageContext(t *testing.T) {
	s, _ := integrationServer(t, prismConfig{})
	fixtureExec(t, s.DB, "INSERT INTO packages (id, nama_paket, kecepatan, harga) VALUES (1,'Fiber','10 Mbps',100)")
	fixtureExec(t, s.DB, `INSERT INTO customers (id,kode_pelanggan,nama,no_hp,alamat,package_id)
		VALUES (1,'C1','Pelanggan Uji','','',1),(2,'C2','Pelanggan Lain','','',1)`)
	fixtureExec(t, s.DB, `INSERT INTO payments (id,customer_id,package_id,periode,tahun,jumlah_tagihan,status,tanggal_bayar)
		VALUES (1,1,1,'Februari',2025,100,'lunas','2025-02-08'),(2,2,1,'November',2026,100,'belum_bayar',NULL)`)
	for _, month := range []string{"Desember", "Maret", "Januari", "Juni", "April", "Mei", "Juli", "Agustus", "September", "Oktober"} {
		fixtureExec(t, s.DB, `INSERT INTO payments (customer_id,package_id,periode,tahun,jumlah_tagihan) VALUES (1,1,?,2026,100)`, month)
	}

	page := func(number int) string {
		t.Helper()
		rec := catalogRequest(s.catalogCustomerShow, http.MethodGet, fmt.Sprintf("/customers/1?history_page=%d", number), "1", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("customer history page %d status = %d, want 200", number, rec.Code)
		}
		return rec.Body.String()
	}
	first := page(1)
	december, october, january := strings.Index(first, "Desember 2026"), strings.Index(first, "Oktober 2026"), strings.Index(first, "Januari 2026")
	if december < 0 || october <= december || january <= october ||
		strings.Contains(first, "November 2026") || strings.Contains(first, "Februari 2025") ||
		!strings.Contains(first, "/customers/1?history_page=2#riwayat-tagihan") {
		t.Fatal("first history page has incorrect ordering, scope, or pagination link")
	}
	second := page(2)
	if !strings.Contains(second, "Februari 2025") || strings.Contains(second, "Desember 2026") ||
		!strings.Contains(second, "/payments/1/edit?from_customer=1&amp;history_page=2") ||
		!strings.Contains(second, "08-02-2025") {
		t.Fatal("second history page has incorrect billing details or payment edit context")
	}
	fixtureExec(t, s.DB, "DELETE FROM payments WHERE id = 1")
	if !strings.Contains(page(2), "Ke halaman pertama") {
		t.Fatal("empty history page has no first-page recovery link")
	}
}
