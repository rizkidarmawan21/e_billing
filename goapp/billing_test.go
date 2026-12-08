package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestBillingMonthlyGenerationIsIdempotentAndPreservesAmounts(t *testing.T) {
	s, _ := integrationServer(t, prismConfig{Enabled: true})
	s.Now = func() time.Time { return time.Date(2026, 11, 30, 17, 0, 0, 0, time.UTC) }
	db := s.DB
	fixtureExec(t, db, `INSERT INTO packages (id,nama_paket,kecepatan,harga)
		VALUES (1,'Paket A','25 Mbps',123456.78), (2,'Paket B','50 Mbps',99001.23)`)
	fixtureExec(t, db, `INSERT INTO customers (id,kode_pelanggan,nama,no_hp,alamat,package_id)
		VALUES (1,'C1','Already billed','','',2), (2,'C2','Generate','','',1), (3,'C3','No package','','',NULL)`)
	fixtureExec(t, db, `INSERT INTO payments (customer_id,package_id,periode,tahun,jumlah_tagihan,status,tanggal_bayar)
		VALUES (1,1,'Desember',2026,44444.42,'lunas','2026-12-01')`)

	type result struct {
		created int
		err     error
	}
	results := make(chan result, 3)
	var workers sync.WaitGroup
	for range cap(results) {
		workers.Go(func() {
			created, err := s.generateMonthly(t.Context())
			results <- result{created: created, err: err}
		})
	}
	workers.Wait()
	close(results)
	created := 0
	for r := range results {
		if r.err != nil {
			t.Fatal(r.err)
		}
		created += r.created
	}
	if created != 1 {
		t.Fatalf("concurrent runs created %d bills, want one", created)
	}
	var events int
	err := db.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM sync_outbox WHERE entity = 'payment' AND event = 'created'").Scan(&events)
	if err != nil || events != 1 {
		t.Fatalf("create outbox event count %d, error %v", events, err)
	}
	stats, err := s.billingStats(t.Context(), " WHERE p.periode = ? AND p.tahun = ?", "owner", "Desember", 2026)
	if err != nil || stats.Total != 16_790_120 || stats.Revenue != 4_444_442 || stats.Outstanding != 12_345_678 {
		t.Fatalf("unexpected December totals: %+v, error %v", stats, err)
	}
	var historicalPackage int64
	err = db.QueryRowContext(t.Context(), "SELECT package_id FROM payments WHERE customer_id = 1").Scan(&historicalPackage)
	if err != nil || historicalPackage != 1 {
		t.Fatalf("historical package = %d, error %v", historicalPackage, err)
	}
	duplicate := bill{CustomerID: 2, PackageID: 1, Year: 2026, Period: "Desember", Amount: "150000.01", Status: billUnpaid}
	if err := s.saveBill(t.Context(), duplicate); !errors.Is(err, errBillDuplicate) {
		t.Fatalf("manual duplicate error = %v", err)
	}
}

func TestBillingOldestArrearsAndOwnerReport(t *testing.T) {
	s, _ := integrationServer(t, prismConfig{})
	db := s.DB
	fixtureExec(t, db, "INSERT INTO packages (id,nama_paket,kecepatan,harga) VALUES (1,'Fiber','25 Mbps',100.01)")
	fixtureExec(t, db, `INSERT INTO customers (id,kode_pelanggan,nama,no_hp,alamat,package_id)
		VALUES (1,'C1','Alpha','','',1), (2,'C2','Beta','','',1), (3,'C3','Gamma','','',1)`)
	fixtureExec(t, db, `INSERT INTO payments (customer_id,package_id,periode,tahun,jumlah_tagihan,status)
		VALUES (1,1,'Februari',2025,150.26,'belum_bayar'), (1,1,'Januari',2025,150.25,'belum_bayar'),
		(1,1,'Desember',2026,150.28,'lunas'), (2,1,'Desember',2026,150.29,'lunas'),
		(2,1,'Januari',2027,150.30,'belum_bayar')`)
	render := func(handler http.HandlerFunc, path string, status int) string {
		t.Helper()
		w := httptest.NewRecorder()
		handler(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != status {
			t.Fatalf("%s rendered HTTP %d, want %d", path, w.Code, status)
		}
		return w.Body.String()
	}
	index := render(s.billingIndex, "/payments?search=Alpha", 200)
	if !strings.Contains(index, "Januari 2025") || !strings.Contains(index, "Rp 150,25") || strings.Contains(index, "Februari 2025") {
		t.Fatal("all payments missed Alpha's oldest overdue bill")
	}
	index = render(s.billingIndex, "/payments?search=Beta", 200)
	if !strings.Contains(index, "Desember 2026") || strings.Contains(index, "Januari 2027") {
		t.Fatal("all payments chose a future bill")
	}
	unpaid := render(s.billingUnpaid, "/payments/unpaid?filter_active=1&months[]=Desember", 200)
	if strings.Contains(unpaid, "Januari 2025") || !strings.Contains(unpaid, "Tidak ada tagihan") {
		t.Fatal("unpaid month filter included a bill outside the current year/selected month")
	}
	report := render(s.billingReport, "/owner/laporan?search=C1&tahun=2025&months[]=Februari", 200)
	if !strings.Contains(report, "Rp 150,26") || !strings.Contains(report, "Februari 2025") || strings.Contains(report, "Januari 2025") {
		t.Fatal("owner report failed customer code, year or month filter")
	}
	dashboard := render(s.billingOwnerDashboard, "/owner/dashboard?filter_active=1&months[]=Februari", 200)
	if !strings.Contains(dashboard, "Periode berjalan: Desember 2026") || !strings.Contains(dashboard, "1 pelanggan") || !strings.Contains(dashboard, "Gamma") {
		t.Fatal("owner coverage must use the current month independently of the filter")
	}
}

func TestBillingRecordPaymentRetainsReturnContext(t *testing.T) {
	s, _ := integrationServer(t, prismConfig{Enabled: true})
	db := s.DB
	fixtureExec(t, db, "INSERT INTO packages (id,nama_paket,kecepatan,harga) VALUES (1,'Fiber','25 Mbps',100.01)")
	fixtureExec(t, db, "INSERT INTO customers (id,kode_pelanggan,nama,no_hp,alamat,package_id) VALUES (1,'C1','Alpha','','',1)")
	fixtureExec(t, db, `INSERT INTO payments (id,customer_id,package_id,periode,tahun,jumlah_tagihan,status)
		VALUES (1,1,1,'Desember',2026,100.01,'belum_bayar')`)
	q := "?filter_active=1&from_unpaid=1&months%5B0%5D=Desember&page=2&search=Alpha"
	r := httptest.NewRequest(http.MethodGet, "/payments/1"+q, nil)
	r.SetPathValue("payment", "1")
	w := httptest.NewRecorder()
	s.billingShow(w, r)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Catat Pembayaran") ||
		!strings.Contains(w.Body.String(), "catat=1&amp;filter_active=1") {
		t.Fatalf("payment detail did not render record action: HTTP %d", w.Code)
	}

	form := url.Values{
		"customer_id": {"1"}, "package_id": {"1"}, "periode": {"Desember"}, "tahun": {"2026"},
		"jumlah_tagihan": {"100.015"}, "status": {billPaid},
	}
	r = httptest.NewRequest(http.MethodPut, "/payments/1"+q, strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.SetPathValue("payment", "1")
	w = httptest.NewRecorder()
	s.billingSave(w, r)
	if w.Code != 303 || w.Header().Get("Location") != "/payments/unpaid?filter_active=1&months%5B0%5D=Desember&page=2&search=Alpha" {
		t.Fatalf("record payment got HTTP %d with location %q", w.Code, w.Header().Get("Location"))
	}
	row, err := s.loadBill(t.Context(), 1)
	if err != nil || row.Status != billPaid || row.PaidOn != "2026-12-08" || row.Amount != "100.02" {
		t.Fatalf("updated bill = %+v, error %v", row, err)
	}
	var count int
	err = db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM sync_outbox WHERE entity='payment'
		AND event='updated' AND payload LIKE '%"tanggal_bayar":"2026-12-08"%'`).Scan(&count)
	if err != nil || count != 1 {
		t.Fatalf("updated payment DATE sync event count %d, error %v", count, err)
	}

	r = httptest.NewRequest(http.MethodDelete, "/payments/1?from_customer=1&history_page=3", nil)
	r.SetPathValue("payment", "1")
	w = httptest.NewRecorder()
	s.billingDelete(w, r)
	if w.Code != 303 || w.Header().Get("Location") != "/customers/1?history_page=3#riwayat-tagihan" {
		t.Fatalf("delete payment got HTTP %d with location %q", w.Code, w.Header().Get("Location"))
	}
	err = db.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM payments").Scan(&count)
	if err != nil || count != 0 {
		t.Fatalf("payment count after delete %d, error %v", count, err)
	}
}
