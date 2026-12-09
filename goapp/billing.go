package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	billPaid     = "lunas"
	billUnpaid   = "belum_bayar"
	billPageSize = 10
)

var billingMonths = [...]string{
	"Januari", "Februari", "Maret", "April", "Mei", "Juni",
	"Juli", "Agustus", "September", "Oktober", "November", "Desember",
}

var billAmountPattern = regexp.MustCompile(`^\+?(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)(?:[eE][+-]?[0-9]{1,3})?$`)

var errBillDuplicate = errors.New("tagihan pelanggan sudah ada untuk periode tersebut")
var errBillReference = errors.New("pelanggan atau paket tidak ditemukan")

type bill struct {
	ID, CustomerID, PackageID, Number      int64
	Customer, CustomerCode, Package, Speed string
	Period, Amount, Status, PaidOn         string
	Year                                   int
}

type billOption struct {
	ID, PackageID      int64
	Name, Code, Amount string
	Package, Speed     string
}

type billMonthOption struct {
	Name     string
	Selected bool
}

type billPagination struct {
	Prev, Next                 string
	Page, Last                 int64
	FirstItem, LastItem, Total int64
	HasPages                   bool
	Links                      []billPageLink
}

type billPageLink struct {
	Number  int64
	URL     string
	Current bool
	Gap     bool
}

type billPage struct {
	bill
	Rows                                                       []bill
	Customers, Packages                                        []billOption
	Months                                                     []billMonthOption
	Pages                                                      billPagination
	Total                                                      int64
	TotalAmount, Search, Mode, ActionQuery, BackURL, RecordURL string
	Errors                                                     []string
	FilterActive                                               bool
	SelectedMonthCount                                         int
}

func (s *Server) registerBilling(mux routeRegistrar) {
	handleBill := func(pattern string, h http.HandlerFunc) {
		mux.HandleFunc(pattern, s.require(h, "owner", "admin"))
	}
	handleBill("GET /payments", s.billingIndex)
	handleBill("GET /payments/unpaid", s.billingUnpaid)
	handleBill("GET /payments/paid", s.billingPaid)
	handleBill("GET /payments/create", s.billingCreate)
	handleBill("POST /payments", s.billingSave)
	handleBill("GET /payments/{payment}", s.billingShow)
	handleBill("GET /payments/{payment}/edit", s.billingEdit)
	handleBill("PUT /payments/{payment}", s.billingSave)
	handleBill("PATCH /payments/{payment}", s.billingSave)
	handleBill("DELETE /payments/{payment}", s.billingDelete)
	mux.HandleFunc("POST /payments/generate-monthly", s.require(s.billingGenerate))
	mux.HandleFunc("GET /dashboard", s.require(s.billingAdminDashboard))
	mux.HandleFunc("GET /owner/dashboard", s.require(s.billingOwnerDashboard, "owner"))
	mux.HandleFunc("GET /owner/laporan", s.require(s.billingReport, "owner"))
	mux.HandleFunc("GET /owner/monitoring", s.require(s.billingMonitoring, "owner"))
}

func (s *Server) billingNow() time.Time {
	return s.Now().In(s.Location)
}

const billRecordFields = `p.id, p.customer_id, p.package_id,
	COALESCE(c.nama,''), COALESCE(c.kode_pelanggan,''),
	COALESCE(k.nama_paket,''), COALESCE(k.kecepatan,''),
	p.periode, p.tahun, CAST(p.jumlah_tagihan AS CHAR),
	p.status, COALESCE(SUBSTR(CAST(p.tanggal_bayar AS CHAR), 1, 10),'')`
const billRecordFrom = ` FROM payments p
	LEFT JOIN customers c ON c.id = p.customer_id
	LEFT JOIN packages k ON k.id = p.package_id`

func scanBill(row interface{ Scan(...any) error }, b *bill) error {
	return row.Scan(&b.ID, &b.CustomerID, &b.PackageID, &b.Customer, &b.CustomerCode,
		&b.Package, &b.Speed, &b.Period, &b.Year, &b.Amount, &b.Status, &b.PaidOn)
}

func (s *Server) loadBill(ctx context.Context, id int64) (bill, error) {
	var b bill
	err := scanBill(s.DB.QueryRowContext(ctx, "SELECT "+billRecordFields+billRecordFrom+" WHERE p.id = ?", id), &b)
	return b, err
}

func (s *Server) findBills(ctx context.Context, where, order string, limit, offset int64, args ...any) ([]bill, error) {
	rows, err := s.DB.QueryContext(ctx,
		"SELECT "+billRecordFields+billRecordFrom+where+" ORDER BY "+order+" LIMIT ? OFFSET ?",
		append(args, limit, offset)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var bills []bill
	for rows.Next() {
		var b bill
		if err := scanBill(rows, &b); err != nil {
			return nil, err
		}
		b.Number = offset + int64(len(bills)) + 1
		bills = append(bills, b)
	}
	return bills, rows.Err()
}

func billMonthSQL(alias string) string {
	var b strings.Builder
	b.WriteString("CASE " + alias + ".periode")
	for i, name := range billingMonths {
		fmt.Fprintf(&b, " WHEN '%s' THEN %d", name, i+1)
	}
	b.WriteString(" ELSE 0 END")
	return b.String()
}

func billingMonthValues(q url.Values, strict bool) ([]string, bool) {
	var months []string
	valid := true
	for key, values := range q {
		if key == "months" && strict {
			valid = false
			continue
		}
		if key != "months" && !(strings.HasPrefix(key, "months[") && strings.HasSuffix(key, "]")) {
			continue
		}
		for _, month := range values {
			if !slices.Contains(billingMonths[:], month) {
				valid = false
				continue
			}
			if !slices.Contains(months, month) {
				months = append(months, month)
			}
		}
	}
	sort.Slice(months, func(i, j int) bool {
		return slices.Index(billingMonths[:], months[i]) < slices.Index(billingMonths[:], months[j])
	})
	return months, valid
}

func billingMonthOptions(selected []string) []billMonthOption {
	months := make([]billMonthOption, 0, len(billingMonths))
	for _, month := range billingMonths {
		months = append(months, billMonthOption{Name: month, Selected: slices.Contains(selected, month)})
	}
	return months
}

func billingMonthFilter(months []string) (string, []any) {
	if len(months) == 0 {
		return "", nil
	}
	args := make([]any, 0, len(months))
	for _, month := range months {
		args = append(args, month)
	}
	return " AND p.periode IN (?" + strings.Repeat(",?", len(months)-1) + ")", args
}

func billingBool(value string) bool {
	switch strings.ToLower(value) {
	case "1", "true", "on", "yes":
		return true
	default:
		return false
	}
}

func billPageNumber(value string) int64 {
	n, err := strconv.ParseInt(value, 10, 32)
	if err != nil || n < 1 {
		return 1
	}
	return n
}

func billingURL(path string, q url.Values) string {
	if len(q) == 0 {
		return path
	}
	return path + "?" + q.Encode()
}

func billingPages(path string, q url.Values, key, fragment string, page, total, limit int64) billPagination {
	last := max(1, (total+limit-1)/limit)
	pages := billPagination{Page: page, Last: last, Total: total, HasPages: last > 1}
	if total > 0 {
		pages.FirstItem = (page-1)*limit + 1
		pages.LastItem = min(page*limit, total)
	}
	if page > 1 {
		pages.Prev = billingPageURL(path, q, key, page-1, fragment)
	}
	if page < last {
		pages.Next = billingPageURL(path, q, key, page+1, fragment)
	}
	var numbers []int64
	for _, number := range []int64{1, page - 1, page, page + 1, last} {
		if number >= 1 && number <= last && !slices.Contains(numbers, number) {
			numbers = append(numbers, number)
		}
	}
	sort.Slice(numbers, func(i, j int) bool { return numbers[i] < numbers[j] })
	previous := int64(0)
	for _, number := range numbers {
		if previous > 0 && number-previous > 1 {
			pages.Links = append(pages.Links, billPageLink{Gap: true})
		}
		pages.Links = append(pages.Links, billPageLink{
			Number: number, URL: billingPageURL(path, q, key, number, fragment), Current: number == page,
		})
		previous = number
	}
	return pages
}

func billingPageURL(path string, q url.Values, key string, page int64, fragment string) string {
	values := q.Clone()
	values.Set(key, strconv.FormatInt(page, 10))
	return billingURL(path, values) + fragment
}

func billingFilterValid(q url.Values) bool {
	_, validMonths := billingMonthValues(q, true)
	if !validMonths || utf8.RuneCountInString(strings.TrimSpace(q.Get("search"))) > 255 {
		return false
	}
	if active := q.Get("filter_active"); active != "" && active != "0" && active != "1" {
		return false
	}
	rawPage := q.Get("page")
	return rawPage == "" || rawPage == "1" || billPageNumber(rawPage) > 1
}

func billingCanonicalFilters(q url.Values, withMonths bool) url.Values {
	filter := make(url.Values)
	for _, name := range []string{"search", "page"} {
		if value := q.Get(name); value != "" {
			filter.Set(name, value)
		}
	}
	if withMonths {
		if value := q.Get("filter_active"); value != "" {
			filter.Set("filter_active", value)
		}
		months, _ := billingMonthValues(q, true)
		for i, month := range months {
			filter.Set(fmt.Sprintf("months[%d]", i), month)
		}
	}
	return filter
}

func billingContext(q url.Values) url.Values {
	filters := billingCanonicalFilters(q, q.Get("from_unpaid") == "1")
	for _, key := range []string{"from_customer", "from_unpaid", "from_paid", "history_page"} {
		if value := q.Get(key); value != "" {
			filters.Set(key, value)
		}
	}
	return filters
}

func billingReturn(q url.Values, customerID int64) string {
	switch {
	case q.Get("from_customer") == "1":
		path := fmt.Sprintf("/customers/%d", customerID)
		page := billPageNumber(q.Get("history_page"))
		if page > 1 {
			path += "?history_page=" + strconv.FormatInt(page, 10)
		}
		return path + "#riwayat-tagihan"
	case q.Get("from_unpaid") == "1":
		return billingURL("/payments/unpaid", billingCanonicalFilters(q, true))
	case q.Get("from_paid") == "1":
		return billingURL("/payments/paid", billingCanonicalFilters(q, false))
	default:
		return "/payments"
	}
}

func billingQuerySuffix(q url.Values) string {
	if len(q) == 0 {
		return ""
	}
	return "?" + q.Encode()
}

func (s *Server) billingIndex(w http.ResponseWriter, r *http.Request) {
	now := s.billingNow()
	ctx := r.Context()
	q := r.URL.Query()
	page := billPageNumber(q.Get("page"))
	b := billPage{Mode: "all", Search: strings.TrimSpace(q.Get("search"))}
	b.Period, b.Year = billingMonths[now.Month()-1], now.Year()
	where := " WHERE c.package_id IS NOT NULL"
	var args []any
	if b.Search != "" {
		where += " AND c.nama LIKE ?"
		args = append(args, "%"+b.Search+"%")
	}
	if err := s.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM customers c"+where, args...).Scan(&b.Total); err != nil {
		s.billingFailure(w, r, err)
		return
	}

	monthSQL := billMonthSQL("candidate")
	rows, err := s.DB.QueryContext(ctx, `
		SELECT COALESCE(p.id,0), c.id, c.package_id, c.nama, c.kode_pelanggan,
		       COALESCE(k.nama_paket,''), COALESCE(k.kecepatan,''),
		       COALESCE(p.periode,''), COALESCE(p.tahun,0),
		       COALESCE(CAST(p.jumlah_tagihan AS CHAR), CAST(k.harga AS CHAR), '0'),
		       COALESCE(p.status,''), COALESCE(SUBSTR(CAST(p.tanggal_bayar AS CHAR),1,10),'')
		FROM customers c
		LEFT JOIN packages k ON k.id = c.package_id
		LEFT JOIN payments p ON p.id = (
			SELECT candidate.id FROM payments candidate
			WHERE candidate.customer_id = c.id
			  AND ((candidate.status = 'belum_bayar' AND (`+monthSQL+`) > 0
			        AND (candidate.tahun < ? OR (candidate.tahun = ? AND (`+monthSQL+`) <= ?)))
			       OR (candidate.tahun = ? AND candidate.periode = ?))
			ORDER BY CASE candidate.status WHEN 'belum_bayar' THEN 0 ELSE 1 END,
			         candidate.tahun, (`+monthSQL+`), candidate.id
			LIMIT 1
		)`+where+" ORDER BY c.created_at DESC LIMIT ? OFFSET ?",
		append([]any{now.Year(), now.Year(), int(now.Month()), now.Year(), b.Period}, append(args, billPageSize, (page-1)*billPageSize)...)...)
	if err != nil {
		s.billingFailure(w, r, err)
		return
	}
	defer rows.Close()
	for rows.Next() {
		var row bill
		if err := scanBill(rows, &row); err != nil {
			s.billingFailure(w, r, err)
			return
		}
		row.Number = (page-1)*billPageSize + int64(len(b.Rows)) + 1
		b.Rows = append(b.Rows, row)
	}
	if err := rows.Err(); err != nil {
		s.billingFailure(w, r, err)
		return
	}
	b.Pages = billingPages("/payments", billingCanonicalFilters(q, false), "page", "", page, b.Total, billPageSize)
	s.page(w, r, "Data Payment", b, "billing-list")
}

func (s *Server) billingUnpaid(w http.ResponseWriter, r *http.Request) {
	s.billingStatusList(w, r, billUnpaid)
}

func (s *Server) billingPaid(w http.ResponseWriter, r *http.Request) {
	s.billingStatusList(w, r, billPaid)
}

func (s *Server) billingStatusList(w http.ResponseWriter, r *http.Request, status string) {
	ctx := r.Context()
	q := r.URL.Query()
	page := billPageNumber(q.Get("page"))
	b := billPage{Mode: status, Search: strings.TrimSpace(q.Get("search"))}
	if utf8.RuneCountInString(b.Search) > 255 {
		fail(w, r, http.StatusUnprocessableEntity, "Pencarian maksimal 255 karakter.")
		return
	}
	path, title, order := "/payments/paid", "Tagihan Lunas", "p.tanggal_bayar DESC, p.id DESC"
	where := " WHERE p.status = ?"
	args := []any{status}
	if status == billUnpaid {
		months, _ := billingMonthValues(q, true)
		if !billingFilterValid(q) {
			fail(w, r, http.StatusUnprocessableEntity, "Filter tagihan tidak valid.")
			return
		}
		b.FilterActive = billingBool(q.Get("filter_active"))
		b.Months = billingMonthOptions(months)
		b.SelectedMonthCount = len(months)
		path, title = "/payments/unpaid", "Tagihan Belum Dibayar"
		order = "p.tahun, (" + billMonthSQL("p") + "), c.nama, p.id"
		where += " AND c.id IS NOT NULL"
		if b.FilterActive && len(months) > 0 {
			filter, values := billingMonthFilter(months)
			where += " AND p.tahun = ?" + filter
			args = append(append(args, s.billingNow().Year()), values...)
		}
	}
	if b.Search != "" {
		where += " AND c.nama LIKE ?"
		args = append(args, "%"+b.Search+"%")
	}
	var totalCents int64
	if err := s.DB.QueryRowContext(ctx, "SELECT COUNT(*), "+s.billingSum("p.jumlah_tagihan")+billRecordFrom+where, args...).Scan(&b.Total, &totalCents); err != nil {
		s.billingFailure(w, r, err)
		return
	}
	b.TotalAmount = billMoney(totalCents)
	var err error
	b.Rows, err = s.findBills(ctx, where, order, billPageSize, (page-1)*billPageSize, args...)
	if err != nil {
		s.billingFailure(w, r, err)
		return
	}
	filters := billingCanonicalFilters(q, status == billUnpaid)
	b.Pages = billingPages(path, billingCanonicalFilters(q, status == billUnpaid), "page", "", page, b.Total, billPageSize)
	filters.Set("page", strconv.FormatInt(page, 10))
	if status == billUnpaid {
		filters.Set("from_unpaid", "1")
	} else {
		filters.Set("from_paid", "1")
	}
	b.ActionQuery = billingQuerySuffix(filters)
	s.page(w, r, title, b, "billing-list")
}

func (s *Server) billingFailure(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, sql.ErrNoRows) {
		fail(w, r, http.StatusNotFound, "Tagihan tidak ditemukan.")
		return
	}
	s.Log.Error("billing request failed", "error_type", fmt.Sprintf("%T", err))
	fail(w, r, http.StatusInternalServerError, "Data tagihan gagal diproses.")
}

func (s *Server) billingShow(w http.ResponseWriter, r *http.Request) {
	b, err := s.loadBill(r.Context(), billingPathID(r))
	if err != nil {
		s.billingFailure(w, r, err)
		return
	}
	q := r.URL.Query()
	filters := billingContext(q)
	actionQuery := billingQuerySuffix(filters)
	filters.Set("catat", "1")
	s.page(w, r, "Detail Payment", billPage{
		bill: b, BackURL: billingReturn(q, b.CustomerID), ActionQuery: actionQuery,
		RecordURL: billingURL(fmt.Sprintf("/payments/%d/edit", b.ID), filters),
	}, "billing-detail")
}

func (s *Server) billingCreate(w http.ResponseWriter, r *http.Request) {
	now := s.billingNow()
	b := bill{Period: billingMonths[now.Month()-1], Year: now.Year(), Status: billUnpaid}
	s.renderBillForm(w, r, b, "/payments")
}

func (s *Server) billingEdit(w http.ResponseWriter, r *http.Request) {
	b, err := s.loadBill(r.Context(), billingPathID(r))
	if err != nil {
		s.billingFailure(w, r, err)
		return
	}
	back := billingReturn(r.URL.Query(), b.CustomerID)
	if r.URL.Query().Get("catat") == "1" && b.Status == billUnpaid {
		b.Status = billPaid
		b.PaidOn = s.billingNow().Format(time.DateOnly)
	}
	s.renderBillForm(w, r, b, back)
}

func (s *Server) renderBillForm(w http.ResponseWriter, r *http.Request, b bill, back string, messages ...string) {
	data := billPage{
		bill: b, BackURL: back, Errors: messages,
		Months: billingMonthOptions([]string{b.Period}), ActionQuery: billingQuerySuffix(billingContext(r.URL.Query())),
	}
	if b.Period != "" && !slices.Contains(billingMonths[:], b.Period) {
		data.Months = append(data.Months, billMonthOption{Name: b.Period, Selected: true})
	}
	var err error
	data.Customers, err = s.billingOptions(r.Context(), `
		SELECT c.id, c.nama, c.kode_pelanggan, COALESCE(k.id,0), COALESCE(CAST(k.harga AS CHAR),''), COALESCE(k.nama_paket,''), COALESCE(k.kecepatan,'')
		FROM customers c LEFT JOIN packages k ON k.id = c.package_id ORDER BY c.nama, c.id`)
	if err == nil {
		data.Packages, err = s.billingOptions(r.Context(), `
			SELECT id, nama_paket, '', id, CAST(harga AS CHAR), '', '' FROM packages ORDER BY harga, id`)
	}
	if err != nil {
		s.billingFailure(w, r, err)
		return
	}
	title := "Tambah Payment"
	if b.ID != 0 {
		title = "Edit Payment"
	}
	status := http.StatusOK
	if len(messages) > 0 {
		status = http.StatusUnprocessableEntity
	}
	s.pageStatus(w, r, status, title, data, "billing-form")
}

func (s *Server) billingOptions(ctx context.Context, query string) ([]billOption, error) {
	rows, err := s.DB.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var options []billOption
	for rows.Next() {
		var o billOption
		if err := rows.Scan(&o.ID, &o.Name, &o.Code, &o.PackageID, &o.Amount, &o.Package, &o.Speed); err != nil {
			return nil, err
		}
		options = append(options, o)
	}
	return options, rows.Err()
}

func billingPathID(r *http.Request) int64 {
	id, _ := strconv.ParseInt(r.PathValue("payment"), 10, 64)
	return id
}

func billingFormID(r *http.Request, name string) int64 {
	id, _ := strconv.ParseInt(r.PostForm.Get(name), 10, 64)
	return id
}

func (s *Server) billingSave(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		fail(w, r, http.StatusBadRequest, "Form tagihan tidak valid.")
		return
	}
	id := billingPathID(r)
	back := "/payments"
	if r.Method != http.MethodPost {
		if !billingFilterValid(r.URL.Query()) {
			fail(w, r, http.StatusUnprocessableEntity, "Filter tagihan tidak valid.")
			return
		}
		old, err := s.loadBill(r.Context(), id)
		if err != nil {
			s.billingFailure(w, r, err)
			return
		}
		back = billingReturn(r.URL.Query(), old.CustomerID)
	}
	year, _ := strconv.Atoi(r.PostForm.Get("tahun"))
	b := bill{
		ID: id, CustomerID: billingFormID(r, "customer_id"), PackageID: billingFormID(r, "package_id"),
		Period: strings.TrimSpace(r.PostForm.Get("periode")), Year: year,
		Amount: strings.TrimSpace(r.PostForm.Get("jumlah_tagihan")), Status: r.PostForm.Get("status"),
		PaidOn: r.PostForm.Get("tanggal_bayar"),
	}
	if b.Status == billPaid && b.PaidOn == "" {
		b.PaidOn = s.billingNow().Format(time.DateOnly)
	}
	if b.Status == billUnpaid {
		b.PaidOn = ""
	}
	if messages := validateBill(b); len(messages) > 0 {
		s.renderBillForm(w, r, b, back, messages...)
		return
	}
	amount, _ := billCents(b.Amount)
	b.Amount = billDecimal(amount)
	err := s.saveBill(r.Context(), b)
	switch {
	case errors.Is(err, errBillDuplicate), errors.Is(err, errBillReference):
		s.renderBillForm(w, r, b, back, err.Error())
	case err != nil:
		s.billingFailure(w, r, err)
	default:
		if b.ID == 0 {
			setFlash(w, "Tagihan berhasil ditambahkan.")
		} else {
			setFlash(w, "Tagihan berhasil diperbarui.")
		}
		http.Redirect(w, r, back, http.StatusSeeOther)
	}
}

func validateBill(b bill) []string {
	var messages []string
	if b.CustomerID <= 0 {
		messages = append(messages, "Pilih pelanggan.")
	}
	if b.PackageID <= 0 {
		messages = append(messages, "Pilih paket.")
	}
	if b.Period == "" || utf8.RuneCountInString(b.Period) > 20 {
		messages = append(messages, "Periode wajib diisi dengan maksimal 20 karakter.")
	}
	if b.Year < 2020 || b.Year > 2100 {
		messages = append(messages, "Tahun tagihan harus antara 2020 dan 2100.")
	}
	if b.Status != billPaid && b.Status != billUnpaid {
		messages = append(messages, "Status tagihan tidak valid.")
	}
	if _, ok := billCents(b.Amount); !ok {
		messages = append(messages, "Jumlah tagihan harus antara 0 dan 9.999.999.999,99.")
	}
	if b.Status == billPaid {
		if paidOn, err := time.Parse(time.DateOnly, b.PaidOn); err != nil || paidOn.Year() < 1000 {
			messages = append(messages, "Tanggal bayar tidak valid.")
		}
	}
	return messages
}

func billCents(value string) (int64, bool) {
	if len(value) > 128 || !billAmountPattern.MatchString(value) {
		return 0, false
	}
	amount, ok := new(big.Rat).SetString(value)
	if !ok {
		return 0, false
	}
	amount.Mul(amount, big.NewRat(100, 1))
	amount.Add(amount, big.NewRat(1, 2))
	cents := new(big.Int).Quo(amount.Num(), amount.Denom())
	if !cents.IsInt64() || cents.Int64() > 999_999_999_999 {
		return 0, false
	}
	return cents.Int64(), true
}

func billDecimal(cents int64) string {
	if cents < 0 {
		return fmt.Sprintf("-%d.%02d", -(cents / 100), -(cents % 100))
	}
	return fmt.Sprintf("%d.%02d", cents/100, cents%100)
}

func billMoney(cents int64) string {
	whole, fraction, _ := strings.Cut(billDecimal(cents), ".")
	sign := ""
	if strings.HasPrefix(whole, "-") {
		sign, whole = "-", whole[1:]
	}
	var value strings.Builder
	value.WriteString("Rp " + sign)
	for i, digit := range whole {
		if i > 0 && (len(whole)-i)%3 == 0 {
			value.WriteByte('.')
		}
		value.WriteRune(digit)
	}
	if fraction != "00" {
		value.WriteString("," + fraction)
	}
	return value.String()
}

func (s *Server) billingSum(expression string) string {
	if s.Dialect == "mysql" {
		return "CAST(COALESCE(SUM(" + expression + "),0)*100 AS SIGNED)"
	}
	return "COALESCE(SUM(CAST(ROUND((" + expression + ")*100) AS INTEGER)),0)"
}

func (s *Server) billLockCustomer(ctx context.Context, tx *sql.Tx, customerID int64) error {
	if s.Dialect == "sqlite" {
		// Acquire the write lock before any read establishes a SQLite snapshot.
		res, err := tx.ExecContext(ctx, "UPDATE customers SET id = id WHERE id = ?", customerID)
		if err != nil {
			return err
		}
		if count, err := res.RowsAffected(); err != nil {
			return err
		} else if count == 0 {
			return sql.ErrNoRows
		}
		return nil
	}
	var id int64
	return tx.QueryRowContext(ctx, "SELECT id FROM customers WHERE id = ? FOR UPDATE", customerID).Scan(&id)
}

func (s *Server) billDuplicate(ctx context.Context, tx *sql.Tx, b bill) (bool, error) {
	var id int64
	err := tx.QueryRowContext(ctx, `SELECT id FROM payments
		WHERE customer_id = ? AND periode = ? AND tahun = ? AND id <> ? LIMIT 1`,
		b.CustomerID, b.Period, b.Year, b.ID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func (s *Server) insertBill(ctx context.Context, tx *sql.Tx, b bill, now time.Time) error {
	timestamp := now.UTC().Format(time.DateTime)
	res, err := tx.ExecContext(ctx, `INSERT INTO payments
		(customer_id, package_id, periode, tahun, jumlah_tagihan, status, tanggal_bayar, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		b.CustomerID, b.PackageID, b.Period, b.Year, b.Amount, b.Status, billNullableDate(b.PaidOn), timestamp, timestamp)
	if err != nil {
		return err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return err
	}
	return s.syncChange(ctx, tx, "payment", "created", id)
}

func (s *Server) saveBill(ctx context.Context, b bill) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := s.billLockCustomer(ctx, tx, b.CustomerID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return errBillReference
		}
		return err
	}
	if b.ID != 0 {
		if _, err := s.billLockedPaymentCustomer(ctx, tx, b.ID); err != nil {
			return err
		}
	}
	var id int64
	if err := tx.QueryRowContext(ctx, "SELECT id FROM packages WHERE id = ?", b.PackageID).Scan(&id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return errBillReference
		}
		return err
	}
	duplicate, err := s.billDuplicate(ctx, tx, b)
	if err != nil {
		return err
	}
	if duplicate {
		return errBillDuplicate
	}
	now := s.billingNow()
	if b.ID == 0 {
		err = s.insertBill(ctx, tx, b, now)
	} else {
		_, err = tx.ExecContext(ctx, `UPDATE payments
			SET customer_id = ?, package_id = ?, periode = ?, tahun = ?, jumlah_tagihan = ?,
			    status = ?, tanggal_bayar = ?, updated_at = ? WHERE id = ?`,
			b.CustomerID, b.PackageID, b.Period, b.Year, b.Amount, b.Status, billNullableDate(b.PaidOn), now.UTC().Format(time.DateTime), b.ID)
		if err == nil {
			err = s.syncChange(ctx, tx, "payment", "updated", b.ID)
		}
	}
	if err != nil {
		return err
	}
	return tx.Commit()
}

func billNullableDate(value string) any {
	if value == "" {
		return nil
	}
	return value
}

func (s *Server) billLockedPaymentCustomer(ctx context.Context, tx *sql.Tx, paymentID int64) (int64, error) {
	sqlText := "SELECT customer_id FROM payments WHERE id = ?"
	if s.Dialect == "mysql" {
		sqlText += " FOR UPDATE"
	}
	var customerID int64
	err := tx.QueryRowContext(ctx, sqlText, paymentID).Scan(&customerID)
	return customerID, err
}

func (s *Server) billingDelete(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		fail(w, r, http.StatusBadRequest, "Form tagihan tidak valid.")
		return
	}
	if !billingFilterValid(r.Form) {
		fail(w, r, http.StatusUnprocessableEntity, "Filter tagihan tidak valid.")
		return
	}
	customerID, err := s.removeBill(r.Context(), billingPathID(r))
	if err != nil {
		s.billingFailure(w, r, err)
		return
	}
	setFlash(w, "Tagihan berhasil dihapus.")
	http.Redirect(w, r, billingReturn(r.Form, customerID), http.StatusSeeOther)
}

func (s *Server) removeBill(ctx context.Context, id int64) (int64, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	if s.Dialect == "sqlite" {
		if _, err := tx.ExecContext(ctx, "UPDATE payments SET id = id WHERE id = ?", id); err != nil {
			return 0, err
		}
	}
	customerID, err := s.billLockedPaymentCustomer(ctx, tx, id)
	if err != nil {
		return 0, err
	}
	if err := s.syncChange(ctx, tx, "payment", "deleted", id); err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM payments WHERE id = ?", id); err != nil {
		return 0, err
	}
	return customerID, tx.Commit()
}

func (s *Server) billingGenerate(w http.ResponseWriter, r *http.Request) {
	now := s.billingNow()
	num, err := s.generateBills(r.Context(), now)
	if err != nil {
		s.billingFailure(w, r, err)
		return
	}
	setFlash(w, fmt.Sprintf("Generate tagihan %s %d berhasil. %d tagihan baru dibuat.", billingMonths[now.Month()-1], now.Year(), num))
	http.Redirect(w, r, "/payments", http.StatusSeeOther)
}

func (s *Server) generateMonthly(ctx context.Context) (int, error) {
	return s.generateBills(ctx, s.billingNow())
}

func (s *Server) generateBills(ctx context.Context, now time.Time) (int, error) {
	const batchSize = 100
	total := 0
	var lastID int64
	for {
		ids, err := s.billGenerationIDs(ctx, lastID, batchSize)
		if err != nil {
			return total, err
		}
		for _, id := range ids {
			created, err := s.generateBill(ctx, id, now)
			if err != nil {
				return total, fmt.Errorf("generate bill for customer %d: %w", id, err)
			}
			if created {
				total++
			}
			lastID = id
		}
		if len(ids) < batchSize {
			return total, nil
		}
	}
}

func (s *Server) billGenerationIDs(ctx context.Context, afterID int64, limit int) ([]int64, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id FROM customers
		WHERE id > ? AND package_id IS NOT NULL ORDER BY id LIMIT ?`, afterID, limit)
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

func (s *Server) generateBill(ctx context.Context, customerID int64, now time.Time) (bool, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	if err := s.billLockCustomer(ctx, tx, customerID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	b := bill{CustomerID: customerID, Period: billingMonths[now.Month()-1], Year: now.Year(), Status: billUnpaid}
	duplicate, err := s.billDuplicate(ctx, tx, b)
	if err != nil || duplicate {
		return false, err
	}
	err = tx.QueryRowContext(ctx, `SELECT k.id, CAST(k.harga AS CHAR) FROM customers c
		JOIN packages k ON k.id = c.package_id WHERE c.id = ?`, customerID).Scan(&b.PackageID, &b.Amount)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err := s.insertBill(ctx, tx, b, now); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

type billingStats struct {
	Customers, Paid, Unpaid, Total, Revenue, Outstanding int64
}

type billingMetric struct {
	Name, Value, Icon, Color string
}

type billingBar struct {
	Label, Display string
	Value          int64
}

type billingChart struct {
	Title, Empty, EmptyTitle, EmptyDescription string
	ID, Description                            string
	Max                                        int64
	Rows                                       []billingBar
}

type billingDashboardPage struct {
	Owner, All, FilterActive, HasBillableCustomers bool
	SelectedMonthCount                             int
	Year                                           int
	Years                                          []int
	Period                                         string
	Months                                         []billMonthOption
	Metrics                                        []billingMetric
	Charts                                         []billingChart
	Missing                                        []billOption
	MissingCount                                   int64
	Pages                                          billPagination
}

type billingReportPage struct {
	billPage
	Years          []int
	SelectedYear   string
	SelectedMonths string
	Metrics        []billingMetric
}

func billingMoneyMetric(name string, cents int64) billingMetric {
	return presentBillingMetric(billingMetric{Name: name, Value: billMoney(cents)})
}

func billingCountMetric(name string, count int64) billingMetric {
	return presentBillingMetric(billingMetric{Name: name, Value: strconv.FormatInt(count, 10)})
}

func presentBillingMetric(metric billingMetric) billingMetric {
	switch metric.Name {
	case "Total User":
		metric.Icon, metric.Color = "people", "primary"
	case "Total Tagihan":
		metric.Icon, metric.Color = "receipt", "warning"
	case "Pendapatan":
		metric.Icon, metric.Color = "cash-stack", "success"
	case "Sudah Bayar":
		metric.Icon, metric.Color = "check-circle", "info"
	case "Belum Bayar":
		metric.Icon, metric.Color = "clock-history", "warning"
	case "Piutang":
		metric.Icon, metric.Color = "exclamation-circle", "danger"
	}
	return metric
}

func (s *Server) billingYears(ctx context.Context) ([]int, error) {
	rows, err := s.DB.QueryContext(ctx, "SELECT DISTINCT tahun FROM payments ORDER BY tahun DESC")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var years []int
	for rows.Next() {
		var year int
		if err := rows.Scan(&year); err != nil {
			return nil, err
		}
		years = append(years, year)
	}
	return years, rows.Err()
}

func (s *Server) billingStats(ctx context.Context, where, mode string, args ...any) (billingStats, error) {
	var stats billingStats
	paid := "COUNT(DISTINCT CASE WHEN p.status = 'lunas' THEN p.customer_id END)"
	unpaid := "COUNT(DISTINCT CASE WHEN p.status = 'belum_bayar' THEN p.customer_id END)"
	switch mode {
	case "admin", "admin-month":
		eligible := "c.package_id IS NOT NULL"
		if mode == "admin-month" {
			eligible += ` AND p.id = (SELECT MIN(first_bill.id) FROM payments first_bill
				WHERE first_bill.customer_id = p.customer_id AND first_bill.tahun = p.tahun
				AND first_bill.periode = p.periode)`
		}
		paid = "COUNT(DISTINCT CASE WHEN " + eligible + " AND p.status = 'lunas' THEN p.customer_id END)"
		unpaid = "COUNT(DISTINCT CASE WHEN " + eligible + " THEN p.customer_id END) - " + paid
	case "report":
		paid = "COUNT(DISTINCT p.customer_id) - " + unpaid
	}
	err := s.DB.QueryRowContext(ctx, "SELECT "+paid+", "+unpaid+", "+
		s.billingSum("p.jumlah_tagihan")+", "+
		s.billingSum("CASE p.status WHEN 'lunas' THEN p.jumlah_tagihan ELSE 0 END")+", "+
		s.billingSum("CASE p.status WHEN 'belum_bayar' THEN p.jumlah_tagihan ELSE 0 END")+
		billRecordFrom+where, args...).Scan(&stats.Paid, &stats.Unpaid, &stats.Total, &stats.Revenue, &stats.Outstanding)
	return stats, err
}

func (s *Server) monthlyBillingStats(ctx context.Context, year int, months []string) ([]billingBar, []billingBar, error) {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT p.periode, `+s.billingSum("CASE p.status WHEN 'lunas' THEN p.jumlah_tagihan ELSE 0 END")+`,
		       COUNT(DISTINCT CASE WHEN p.status = 'belum_bayar' THEN p.customer_id END)
		FROM payments p WHERE p.tahun = ? GROUP BY p.periode`, year)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	type totals struct{ revenue, unpaid int64 }
	data := make(map[string]totals)
	for rows.Next() {
		var month string
		var total totals
		if err := rows.Scan(&month, &total.revenue, &total.unpaid); err != nil {
			return nil, nil, err
		}
		data[month] = total
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	var revenue, unpaid []billingBar
	for _, month := range months {
		total := data[month]
		revenue = append(revenue, billingBar{Label: month, Display: billMoney(total.revenue), Value: total.revenue})
		unpaid = append(unpaid, billingBar{Label: month, Display: strconv.FormatInt(total.unpaid, 10), Value: total.unpaid})
	}
	return revenue, unpaid, nil
}

func newBillingChart(title, empty string, rows []billingBar) billingChart {
	var maximum int64
	for _, row := range rows {
		maximum = max(maximum, row.Value)
	}
	chart := billingChart{Title: title, Empty: empty, Rows: rows, Max: maximum}
	switch title {
	case "Pendapatan per Bulan":
		chart.ID, chart.Description = "pendapatanChart", "Grafik pendapatan berdasarkan bulan"
		chart.EmptyTitle, chart.EmptyDescription = "Belum ada pendapatan pada periode ini", "Ubah filter bulan untuk melihat periode lain."
	case "Tunggakan Customer per Bulan":
		chart.ID, chart.Description = "tunggakanCustomerChart", "Jumlah customer yang belum membayar pada setiap bulan"
	case "Status Pembayaran":
		chart.ID, chart.Description = "pembayaranChart", "Perbandingan pembayaran yang sudah dan belum dilakukan."
		chart.EmptyTitle, chart.EmptyDescription = "Belum ada data pembayaran", "Ubah filter bulan untuk melihat periode lain."
	case "Distribusi Paket Wi-Fi":
		chart.ID, chart.Title, chart.Description = "paketChart", "Distribusi Paket Pelanggan", "Jumlah pelanggan berdasarkan paket Wi-Fi yang digunakan."
		chart.EmptyTitle, chart.EmptyDescription = "Belum ada pelanggan pada paket", "Distribusi ditampilkan setelah pelanggan terhubung ke paket Wi-Fi."
	}
	return chart
}

func chartData(chart billingChart) string {
	if chart.ID == "paketChart" {
		values := make([]struct {
			Name  string `json:"nama"`
			Count int64  `json:"jumlah"`
		}, 0, len(chart.Rows))
		for _, row := range chart.Rows {
			values = append(values, struct {
				Name  string `json:"nama"`
				Count int64  `json:"jumlah"`
			}{row.Label, row.Value})
		}
		encoded, _ := json.Marshal(values)
		return string(encoded)
	}
	values := make([]float64, 0, len(chart.Rows))
	for _, row := range chart.Rows {
		value := float64(row.Value)
		if chart.ID == "pendapatanChart" {
			value /= 100
		}
		values = append(values, value)
	}
	encoded, _ := json.Marshal(values)
	return string(encoded)
}

func billingStatusChart(stats billingStats) billingChart {
	return newBillingChart("Status Pembayaran", "Belum ada data pembayaran.", []billingBar{
		{Label: "Sudah Bayar", Display: strconv.FormatInt(stats.Paid, 10), Value: stats.Paid},
		{Label: "Belum Bayar", Display: strconv.FormatInt(stats.Unpaid, 10), Value: stats.Unpaid},
	})
}

func (s *Server) billingAdminDashboard(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	now := s.billingNow()
	q := r.URL.Query()
	data := billingDashboardPage{Year: now.Year(), Period: q.Get("bulan"), All: billingBool(q.Get("all")), FilterActive: q.Get("bulan") != ""}
	if selected, err := strconv.Atoi(q.Get("tahun")); err == nil {
		data.Year = selected
	}
	if data.Period == "" {
		data.Period = billingMonths[now.Month()-1]
	}
	data.Months = billingMonthOptions(nil)
	var err error
	data.Years, err = s.billingYears(ctx)
	if err != nil {
		s.billingFailure(w, r, err)
		return
	}
	if len(data.Years) == 0 {
		data.Years = []int{now.Year()}
	}
	if !slices.Contains(data.Years, data.Year) {
		data.Years = append(data.Years, data.Year)
		sort.Sort(sort.Reverse(sort.IntSlice(data.Years)))
	}
	months := billingMonths[:]
	where := " WHERE p.tahun = ?"
	args := []any{data.Year}
	mode := "admin"
	if !data.All {
		mode = "admin-month"
		where += " AND p.periode = ?"
		args = append(args, data.Period)
		months = []string{data.Period}
	}
	stats, err := s.billingStats(ctx, where, mode, args...)
	if err == nil {
		err = s.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM customers WHERE package_id IS NOT NULL").Scan(&stats.Customers)
	}
	if err != nil {
		s.billingFailure(w, r, err)
		return
	}
	_, unpaid, err := s.monthlyBillingStats(ctx, data.Year, months)
	if err != nil {
		s.billingFailure(w, r, err)
		return
	}
	data.Metrics = []billingMetric{
		billingCountMetric("Total User", stats.Customers),
		billingMoneyMetric("Total Tagihan", stats.Total),
		billingCountMetric("Sudah Bayar", stats.Paid),
		billingCountMetric("Belum Bayar", stats.Unpaid),
	}
	data.Charts = []billingChart{
		billingStatusChart(stats),
		newBillingChart("Tunggakan Customer per Bulan", "Tidak ada tunggakan customer pada periode yang ditampilkan.", unpaid),
	}
	if data.All {
		data.Charts[0].Description = fmt.Sprintf("Status pembayaran seluruh tahun %d", data.Year)
	} else {
		data.Charts[0].Description = fmt.Sprintf("Status pembayaran %s %d", data.Period, data.Year)
	}
	data.Charts[0].EmptyDescription = "Pilih periode lain untuk melihat status pembayaran."
	data.Charts[1].Description += fmt.Sprintf(" tahun %d", data.Year)
	s.page(w, r, "Dashboard", data, "billing-dashboard")
}

func (s *Server) billingOwnerDashboard(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	now := s.billingNow()
	q := r.URL.Query()
	data := billingDashboardPage{
		Owner: true, All: billingBool(q.Get("all")), FilterActive: billingBool(q.Get("filter_active")),
		Period: billingMonths[now.Month()-1], Year: now.Year(),
	}
	selected, _ := billingMonthValues(q, false)
	data.Months = billingMonthOptions(selected)
	data.SelectedMonthCount = len(selected)
	months := []string{data.Period}
	var args []any
	var where string
	if data.All {
		months = billingMonths[:]
	} else {
		if data.FilterActive && len(selected) > 0 {
			months = selected
		}
		filter, values := billingMonthFilter(months)
		where = " WHERE p.tahun = ?" + filter
		args = append([]any{data.Year}, values...)
	}
	stats, err := s.billingStats(ctx, where, "owner", args...)
	if err == nil {
		err = s.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM customers").Scan(&stats.Customers)
	}
	if err != nil {
		s.billingFailure(w, r, err)
		return
	}
	revenue, unpaid, err := s.monthlyBillingStats(ctx, data.Year, billingMonths[:])
	if err != nil {
		s.billingFailure(w, r, err)
		return
	}
	selectedMonths := make(map[string]bool, len(selected))
	for _, month := range selected {
		selectedMonths[month] = true
	}
	for i, month := range billingMonths {
		include := data.All || (data.FilterActive && len(selected) > 0 && selectedMonths[month]) || (!data.FilterActive || len(selected) == 0) && month == data.Period
		if !include {
			revenue[i].Value, revenue[i].Display = 0, billMoney(0)
			unpaid[i].Value, unpaid[i].Display = 0, "0"
		}
	}
	packages, err := s.billingPackageDistribution(ctx)
	if err != nil {
		s.billingFailure(w, r, err)
		return
	}
	for _, p := range packages {
		data.HasBillableCustomers = data.HasBillableCustomers || p.Value > 0
	}
	data.Metrics = []billingMetric{
		billingCountMetric("Total User", stats.Customers),
		billingMoneyMetric("Total Tagihan", stats.Total),
		billingMoneyMetric("Pendapatan", stats.Revenue),
		billingCountMetric("Sudah Bayar", stats.Paid),
		billingCountMetric("Belum Bayar", stats.Unpaid),
	}
	data.Charts = []billingChart{
		newBillingChart("Pendapatan per Bulan", "Belum ada pendapatan.", revenue),
		newBillingChart("Tunggakan Customer per Bulan", "Tidak ada tunggakan customer pada periode yang ditampilkan.", unpaid),
		billingStatusChart(stats),
		newBillingChart("Distribusi Paket Wi-Fi", "Belum ada pelanggan yang memiliki paket.", packages),
	}
	data.Charts[1].Description += fmt.Sprintf(" tahun %d", data.Year)

	page := billPageNumber(q.Get("missing_bills_page"))
	data.MissingCount, data.Missing, err = s.billingMissingCustomers(ctx, data.Period, data.Year, (page-1)*5)
	if err != nil {
		s.billingFailure(w, r, err)
		return
	}
	filter := make(url.Values)
	if data.All {
		filter.Set("all", "1")
	}
	if data.FilterActive {
		filter.Set("filter_active", "1")
	}
	for i, month := range selected {
		filter.Set(fmt.Sprintf("months[%d]", i), month)
	}
	data.Pages = billingPages("/owner/dashboard", filter, "missing_bills_page", "#tagihan-belum-dibuat", page, data.MissingCount, 5)
	s.page(w, r, "Dashboard Owner", data, "billing-dashboard")
}

func (s *Server) billingPackageDistribution(ctx context.Context) ([]billingBar, error) {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT k.nama_paket, COUNT(c.id) FROM packages k LEFT JOIN customers c ON c.package_id = k.id
		GROUP BY k.id, k.nama_paket, k.harga ORDER BY k.harga, k.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var packages []billingBar
	for rows.Next() {
		var p billingBar
		if err := rows.Scan(&p.Label, &p.Value); err != nil {
			return nil, err
		}
		p.Display = strconv.FormatInt(p.Value, 10)
		packages = append(packages, p)
	}
	return packages, rows.Err()
}

func (s *Server) billingMissingCustomers(ctx context.Context, period string, year int, offset int64) (int64, []billOption, error) {
	from := ` FROM customers c JOIN packages k ON k.id = c.package_id
		WHERE NOT EXISTS (SELECT 1 FROM payments p WHERE p.customer_id = c.id AND p.periode = ? AND p.tahun = ?)`
	var total int64
	if err := s.DB.QueryRowContext(ctx, "SELECT COUNT(*)"+from, period, year).Scan(&total); err != nil {
		return 0, nil, err
	}
	rows, err := s.DB.QueryContext(ctx, "SELECT c.id, c.nama, k.nama_paket"+from+" ORDER BY c.nama, c.id LIMIT 5 OFFSET ?", period, year, offset)
	if err != nil {
		return 0, nil, err
	}
	defer rows.Close()
	var missing []billOption
	for rows.Next() {
		var customer billOption
		if err := rows.Scan(&customer.ID, &customer.Name, &customer.Code); err != nil {
			return 0, nil, err
		}
		missing = append(missing, customer)
	}
	return total, missing, rows.Err()
}

func (s *Server) billingReport(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := r.URL.Query()
	page := billPageNumber(q.Get("page"))
	months, _ := billingMonthValues(q, false)
	data := billingReportPage{
		billPage:       billPage{Search: strings.TrimSpace(q.Get("search")), Months: billingMonthOptions(months)},
		SelectedYear:   q.Get("tahun"),
		SelectedMonths: strings.Join(months, ", "),
	}
	var args []any
	where := " WHERE 1 = 1"
	filter := make(url.Values)
	if data.Search != "" {
		where += " AND (c.nama LIKE ? OR c.kode_pelanggan LIKE ?)"
		pattern := "%" + data.Search + "%"
		args = append(args, pattern, pattern)
		filter.Set("search", data.Search)
	}
	if len(months) > 0 {
		monthFilter, monthArgs := billingMonthFilter(months)
		where += monthFilter
		args = append(args, monthArgs...)
		for i, month := range months {
			filter.Set(fmt.Sprintf("months[%d]", i), month)
		}
	}
	if data.SelectedYear != "" {
		where += " AND p.tahun = ?"
		args = append(args, data.SelectedYear)
		filter.Set("tahun", data.SelectedYear)
	}
	if status := q.Get("status"); status == billPaid || status == billUnpaid {
		data.Status = status
		where += " AND p.status = ?"
		args = append(args, status)
		filter.Set("status", status)
	}

	stats, err := s.billingStats(ctx, where, "report", args...)
	if err == nil {
		err = s.DB.QueryRowContext(ctx, "SELECT COUNT(*)"+billRecordFrom+where, args...).Scan(&data.Total)
	}
	if err == nil {
		data.Rows, err = s.findBills(ctx, where, "p.created_at DESC, p.id DESC", billPageSize, (page-1)*billPageSize, args...)
	}
	if err == nil {
		data.Years, err = s.billingYears(ctx)
	}
	if err != nil {
		s.billingFailure(w, r, err)
		return
	}
	data.Pages = billingPages("/owner/laporan", filter, "page", "", page, data.Total, billPageSize)
	paidMetric := billingCountMetric("Sudah Bayar", stats.Paid)
	paidMetric.Value += " pelanggan"
	unpaidMetric := billingCountMetric("Belum Bayar", stats.Unpaid)
	unpaidMetric.Value += " pelanggan"
	data.Metrics = []billingMetric{
		billingMoneyMetric("Total Tagihan", stats.Total),
		billingMoneyMetric("Pendapatan", stats.Revenue),
		paidMetric,
		unpaidMetric,
		billingMoneyMetric("Piutang", stats.Outstanding),
	}
	s.page(w, r, "Laporan Pembayaran", data, "billing-report")
}

func (s *Server) billingMonitoring(w http.ResponseWriter, r *http.Request) {
	s.page(w, r, "Monitoring", nil, "billing-monitoring")
}
