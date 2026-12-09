package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"go.laravel.com/db"
	"go.laravel.com/db/mysql"
	"go.laravel.com/db/sqlite"
)

const catalogPageSize = 10

type catalogPackage struct {
	ID          int64
	Number      int
	Name        string
	Speed       string
	Price       string
	Description string
}

type catalogCustomer struct {
	ID      int64
	Number  int64
	Code    string
	Name    string
	Phone   string
	Address string
	Package catalogPackage
}

type catalogBill struct {
	ID       int64
	Number   int64
	Month    string
	Year     int
	Package  string
	Amount   string
	IsPaid   bool
	PaidDate string
}

type catalogPageLink struct {
	Number  int64
	URL     string
	Current bool
	Gap     bool
}

type catalogPageData struct {
	Page, Last, FirstItem, LastItem, Total int64
	Prev, Next                             string
	Links                                  []catalogPageLink
}

type catalogForm struct {
	ID          int64
	Title       string
	Description string
	Action      string
	Values      map[string]string
	Errors      map[string]string
	Packages    []catalogPackage
}

func (s *Server) registerCatalog(mux routeRegistrar) {
	mux.HandleFunc("GET /packages", s.require(s.catalogPackages))
	mux.HandleFunc("GET /packages/create", s.require(s.catalogPackageCreate))
	mux.HandleFunc("POST /packages", s.require(s.catalogPackageSave))
	mux.HandleFunc("GET /packages/{id}", s.require(s.catalogPackageShow))
	mux.HandleFunc("GET /packages/{id}/edit", s.require(s.catalogPackageEdit))
	mux.HandleFunc("PUT /packages/{id}", s.require(s.catalogPackageSave))
	mux.HandleFunc("PATCH /packages/{id}", s.require(s.catalogPackageSave))
	mux.HandleFunc("DELETE /packages/{id}", s.require(s.catalogPackageDelete))

	mux.HandleFunc("GET /customers", s.require(s.catalogCustomers))
	mux.HandleFunc("GET /customers/create", s.require(s.catalogCustomerCreate))
	mux.HandleFunc("POST /customers", s.require(s.catalogCustomerSave))
	mux.HandleFunc("GET /customers/{id}", s.require(s.catalogCustomerShow, "owner", "admin"))
	mux.HandleFunc("GET /customers/{id}/edit", s.require(s.catalogCustomerEdit))
	mux.HandleFunc("PUT /customers/{id}", s.require(s.catalogCustomerSave))
	mux.HandleFunc("PATCH /customers/{id}", s.require(s.catalogCustomerSave))
	mux.HandleFunc("DELETE /customers/{id}", s.require(s.catalogCustomerDelete))
}

func (s *Server) catalogPackages(w http.ResponseWriter, r *http.Request) {
	items, err := s.catalogPackageChoices(r.Context())
	if err != nil {
		s.catalogDBError(w, r, err)
		return
	}
	s.page(w, r, "Data Paket", items, "catalogPackages")
}

func (s *Server) catalogPackageChoices(ctx context.Context) ([]catalogPackage, error) {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT id, nama_paket, kecepatan, harga, COALESCE(deskripsi, '')
		FROM packages ORDER BY harga, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var items []catalogPackage
	for rows.Next() {
		item := catalogPackage{Number: len(items) + 1}
		if err := rows.Scan(&item.ID, &item.Name, &item.Speed, &item.Price, &item.Description); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *Server) catalogPackageByID(ctx context.Context, id int64) (catalogPackage, error) {
	var item catalogPackage
	err := s.DB.QueryRowContext(ctx, `
		SELECT id, nama_paket, kecepatan, harga, COALESCE(deskripsi, '')
		FROM packages WHERE id = ?`, id).
		Scan(&item.ID, &item.Name, &item.Speed, &item.Price, &item.Description)
	return item, err
}

func (s *Server) catalogPackageShow(w http.ResponseWriter, r *http.Request) {
	item, err := s.catalogPackageByID(r.Context(), catalogID(r))
	if err != nil {
		s.catalogDBError(w, r, err)
		return
	}
	s.page(w, r, "Detail Paket", item, "catalogPackageDetail")
}

func (s *Server) catalogPackageCreate(w http.ResponseWriter, r *http.Request) {
	s.catalogPackageForm(w, r, catalogForm{}, http.StatusOK)
}

func (s *Server) catalogPackageEdit(w http.ResponseWriter, r *http.Request) {
	item, err := s.catalogPackageByID(r.Context(), catalogID(r))
	if err != nil {
		s.catalogDBError(w, r, err)
		return
	}
	s.catalogPackageForm(w, r, catalogForm{
		ID: item.ID,
		Values: map[string]string{
			"nama_paket": item.Name,
			"kecepatan":  item.Speed,
			"harga":      item.Price,
			"deskripsi":  item.Description,
		},
	}, http.StatusOK)
}

func (s *Server) catalogPackageForm(w http.ResponseWriter, r *http.Request, form catalogForm, status int) {
	form.Title = "Tambah Paket"
	form.Description = "Tambahkan paket internet baru"
	form.Action = "/packages"
	if form.ID > 0 {
		form.Title = "Edit Paket"
		form.Description = "Perbarui informasi paket internet"
		form.Action = fmt.Sprintf("/packages/%d", form.ID)
	}
	s.pageStatus(w, r, status, form.Title, form, "catalogPackageForm")
}

func (s *Server) catalogPackageSave(w http.ResponseWriter, r *http.Request) {
	var form catalogForm
	if r.Method != http.MethodPost {
		form.ID = catalogID(r)
		if form.ID == 0 {
			s.catalogDBError(w, r, sql.ErrNoRows)
			return
		}
	}
	if err := r.ParseForm(); err != nil {
		fail(w, r, http.StatusBadRequest, "Form paket tidak valid.")
		return
	}
	form.Values = catalogValues(r, "nama_paket", "kecepatan", "harga", "deskripsi")
	form.Errors = make(map[string]string)
	form.validateText("nama_paket", "Nama Paket", 255, true)
	form.validateText("kecepatan", "Kecepatan", 100, true)
	price, ok := billCents(form.Values["harga"])
	if !ok {
		form.Errors["harga"] = "Harga harus berupa angka dari 0 sampai Rp9.999.999.999,99."
	}
	if len(form.Errors) > 0 {
		s.catalogPackageForm(w, r, form, http.StatusUnprocessableEntity)
		return
	}

	if err := s.catalogWritePackage(r.Context(), form, billDecimal(price)); err != nil {
		if errors.Is(err, errCatalogDuplicate) {
			form.Errors["nama_paket"] = "Nama paket sudah digunakan."
			s.catalogPackageForm(w, r, form, http.StatusUnprocessableEntity)
			return
		}
		s.catalogDBError(w, r, err)
		return
	}

	message := "Paket berhasil ditambahkan."
	if form.ID > 0 {
		message = "Paket berhasil diperbarui."
	}
	setFlash(w, message)
	http.Redirect(w, r, "/packages", http.StatusFound)
}

var errCatalogDuplicate = errors.New("duplicate catalog record")
var errCatalogPackageMissing = errors.New("package does not exist")

func (s *Server) catalogWritePackage(ctx context.Context, form catalogForm, price string) error {
	// Laravel's legacy MySQL schema has no unique index on package names.
	tx, err := s.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		return err
	}
	defer tx.Rollback()

	id := form.ID
	if id > 0 {
		if err := s.catalogLockRow(ctx, tx, "packages", id); err != nil {
			return err
		}
	}
	var duplicate bool
	if err := tx.QueryRowContext(ctx, `
		SELECT EXISTS (SELECT 1 FROM packages WHERE nama_paket = ? AND id <> ?)`,
		form.Values["nama_paket"], id).Scan(&duplicate); err != nil {
		return err
	}
	if duplicate {
		return errCatalogDuplicate
	}

	now := s.Now().UTC().Format(time.DateTime)
	event := "updated"
	args := []any{form.Values["nama_paket"], form.Values["kecepatan"], price, catalogOptionalText(form.Values["deskripsi"]), now}
	if id == 0 {
		result, err := tx.ExecContext(ctx, `
			INSERT INTO packages (nama_paket, kecepatan, harga, deskripsi, updated_at, created_at)
			VALUES (?, ?, ?, ?, ?, ?)`, append(args, now)...)
		if err != nil {
			return s.catalogWriteError(err)
		}
		id, err = result.LastInsertId()
		if err != nil {
			return err
		}
		event = "created"
	} else if _, err := tx.ExecContext(ctx, `
		UPDATE packages SET nama_paket = ?, kecepatan = ?, harga = ?, deskripsi = ?, updated_at = ?
		WHERE id = ?`, append(args, id)...); err != nil {
		return s.catalogWriteError(err)
	}
	if err := s.syncChange(ctx, tx, "package", event, id); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Server) catalogPackageDelete(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := catalogID(r)
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		s.catalogDBError(w, r, err)
		return
	}
	defer tx.Rollback()
	if err := s.catalogLockRow(ctx, tx, "packages", id); err != nil {
		s.catalogDBError(w, r, err)
		return
	}
	var hasCustomers, hasPayments bool
	err = tx.QueryRowContext(ctx, `
		SELECT EXISTS (SELECT 1 FROM customers WHERE package_id = ?),
		       EXISTS (SELECT 1 FROM payments WHERE package_id = ?)`,
		id, id).Scan(&hasCustomers, &hasPayments)
	if err != nil {
		s.catalogDBError(w, r, err)
		return
	}
	if hasCustomers {
		setErrorFlash(w, "Paket tidak dapat dihapus karena masih digunakan oleh customer.")
	} else if hasPayments {
		setErrorFlash(w, "Paket tidak dapat dihapus karena memiliki riwayat pembayaran.")
	} else {
		if err := s.catalogDelete(ctx, tx, "package", "packages", id); err != nil {
			s.catalogDBError(w, r, err)
			return
		}
		setFlash(w, "Paket berhasil dihapus.")
	}
	http.Redirect(w, r, "/packages", http.StatusFound)
}

func (s *Server) catalogCustomers(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	query := r.URL.Query()
	search := strings.TrimSpace(query.Get("search"))
	page := catalogPageNumber(query.Get("page"))
	where := ""
	var args []any
	if search != "" {
		where = " WHERE c.nama LIKE ?"
		args = append(args, "%"+search+"%")
	}
	var total int64
	if err := s.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM customers c"+where, args...).Scan(&total); err != nil {
		s.catalogDBError(w, r, err)
		return
	}
	offset := (page - 1) * catalogPageSize
	rows, err := s.DB.QueryContext(ctx, `
		SELECT c.id, c.kode_pelanggan, c.nama, COALESCE(c.no_hp, ''), COALESCE(p.nama_paket, '')
		FROM customers c LEFT JOIN packages p ON p.id = c.package_id`+where+`
		ORDER BY c.created_at DESC LIMIT ? OFFSET ?`, append(args, catalogPageSize, offset)...)
	if err != nil {
		s.catalogDBError(w, r, err)
		return
	}
	defer rows.Close()

	var items []catalogCustomer
	for rows.Next() {
		item := catalogCustomer{Number: offset + int64(len(items)) + 1}
		if err := rows.Scan(&item.ID, &item.Code, &item.Name, &item.Phone, &item.Package.Name); err != nil {
			s.catalogDBError(w, r, err)
			return
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		s.catalogDBError(w, r, err)
		return
	}
	user := currentUser(r)
	data := struct {
		Items      []catalogCustomer
		Search     string
		Pagination *catalogPageData
		ShowDetail bool
	}{
		Items: items, Search: search,
		Pagination: catalogPagination("/customers", query, "page", "", page, total, 1),
		ShowDetail: user != nil && (user.Role == "owner" || user.Role == "admin"),
	}
	s.page(w, r, "Data Customer", data, "catalogCustomers")
}

func (s *Server) catalogCustomerByID(ctx context.Context, id int64) (catalogCustomer, error) {
	var item catalogCustomer
	err := s.DB.QueryRowContext(ctx, `
		SELECT c.id, c.kode_pelanggan, c.nama, COALESCE(c.no_hp, ''), COALESCE(c.alamat, ''),
		       COALESCE(p.id, 0), COALESCE(p.nama_paket, ''), COALESCE(p.kecepatan, ''),
		       COALESCE(p.harga, 0), COALESCE(p.deskripsi, '')
		FROM customers c LEFT JOIN packages p ON p.id = c.package_id WHERE c.id = ?`, id).
		Scan(&item.ID, &item.Code, &item.Name, &item.Phone, &item.Address,
			&item.Package.ID, &item.Package.Name, &item.Package.Speed, &item.Package.Price, &item.Package.Description)
	return item, err
}

func (s *Server) catalogCustomerShow(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	item, err := s.catalogCustomerByID(ctx, catalogID(r))
	if err != nil {
		s.catalogDBError(w, r, err)
		return
	}
	page := catalogPageNumber(r.URL.Query().Get("history_page"))
	var total int64
	if err := s.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM payments WHERE customer_id = ?", item.ID).
		Scan(&total); err != nil {
		s.catalogDBError(w, r, err)
		return
	}
	bills, err := s.catalogBills(ctx, item.ID, page)
	if err != nil {
		s.catalogDBError(w, r, err)
		return
	}

	path := fmt.Sprintf("/customers/%d", item.ID)
	data := struct {
		Item       catalogCustomer
		Bills      []catalogBill
		Total      int64
		Page       int64
		Pagination *catalogPageData
		FirstURL   string
	}{
		Item: item, Bills: bills, Total: total, Page: page,
		Pagination: catalogPagination(path, nil, "history_page", "riwayat-tagihan", page, total, 3),
		FirstURL:   path + "?history_page=1#riwayat-tagihan",
	}
	s.page(w, r, "Detail Customer", data, "catalogCustomerDetail")
}

func (s *Server) catalogBills(ctx context.Context, customerID, page int64) ([]catalogBill, error) {
	offset := (page - 1) * catalogPageSize
	args := []any{customerID}
	for _, month := range billingMonths {
		args = append(args, month)
	}
	args = append(args, catalogPageSize, offset)
	rows, err := s.DB.QueryContext(ctx, `
		SELECT b.id, b.periode, b.tahun, COALESCE(p.nama_paket, ''), b.jumlah_tagihan, b.status,
		       COALESCE(CAST(b.tanggal_bayar AS CHAR), '')
		FROM payments b LEFT JOIN packages p ON p.id = b.package_id
		WHERE b.customer_id = ?
		ORDER BY b.tahun DESC, CASE b.periode
		    WHEN ? THEN 1 WHEN ? THEN 2 WHEN ? THEN 3 WHEN ? THEN 4 WHEN ? THEN 5 WHEN ? THEN 6
		    WHEN ? THEN 7 WHEN ? THEN 8 WHEN ? THEN 9 WHEN ? THEN 10 WHEN ? THEN 11 WHEN ? THEN 12
		    ELSE 0 END DESC, b.id DESC
		LIMIT ? OFFSET ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var bills []catalogBill
	for rows.Next() {
		bill := catalogBill{Number: offset + int64(len(bills)) + 1, PaidDate: "-"}
		var status, date string
		if err := rows.Scan(&bill.ID, &bill.Month, &bill.Year, &bill.Package, &bill.Amount, &status, &date); err != nil {
			return nil, err
		}
		bill.IsPaid = status == billPaid
		if len(date) >= len(time.DateOnly) {
			if paid, err := time.Parse(time.DateOnly, date[:len(time.DateOnly)]); err == nil {
				bill.PaidDate = paid.Format("02-01-2006")
			}
		}
		bills = append(bills, bill)
	}
	return bills, rows.Err()
}

func (s *Server) catalogCustomerCreate(w http.ResponseWriter, r *http.Request) {
	s.catalogCustomerForm(w, r, catalogForm{}, http.StatusOK)
}

func (s *Server) catalogCustomerEdit(w http.ResponseWriter, r *http.Request) {
	item, err := s.catalogCustomerByID(r.Context(), catalogID(r))
	if err != nil {
		s.catalogDBError(w, r, err)
		return
	}
	form := catalogForm{
		ID: item.ID,
		Values: map[string]string{
			"kode_pelanggan": item.Code,
			"nama":           item.Name,
			"no_hp":          item.Phone,
			"alamat":         item.Address,
		},
	}
	if item.Package.ID > 0 {
		form.Values["package_id"] = strconv.FormatInt(item.Package.ID, 10)
	}
	s.catalogCustomerForm(w, r, form, http.StatusOK)
}

func (s *Server) catalogCustomerForm(w http.ResponseWriter, r *http.Request, form catalogForm, status int) {
	packages, err := s.catalogPackageChoices(r.Context())
	if err != nil {
		s.catalogDBError(w, r, err)
		return
	}
	form.Title = "Tambah Customer"
	form.Description = "Tambahkan data pelanggan baru ke dalam sistem."
	form.Action = "/customers"
	form.Packages = packages
	if form.ID > 0 {
		form.Title = "Edit Customer"
		form.Description = "Perbarui informasi pelanggan"
		form.Action = fmt.Sprintf("/customers/%d", form.ID)
	}
	s.pageStatus(w, r, status, form.Title, form, "catalogCustomerForm")
}

func (s *Server) catalogCustomerSave(w http.ResponseWriter, r *http.Request) {
	var form catalogForm
	if r.Method != http.MethodPost {
		form.ID = catalogID(r)
		if form.ID == 0 {
			s.catalogDBError(w, r, sql.ErrNoRows)
			return
		}
	}
	if err := r.ParseForm(); err != nil {
		fail(w, r, http.StatusBadRequest, "Form pelanggan tidak valid.")
		return
	}
	form.Values = catalogValues(r, "kode_pelanggan", "nama", "no_hp", "alamat", "package_id")
	form.Errors = make(map[string]string)
	form.validateText("kode_pelanggan", "Kode Pelanggan", 255, true)
	form.validateText("nama", "Nama Customer", 255, true)
	form.validateText("no_hp", "Nomor HP", 20, false)

	var packageID int64
	if value := form.Values["package_id"]; value != "" {
		var err error
		packageID, err = strconv.ParseInt(value, 10, 64)
		if err != nil || packageID < 1 {
			form.Errors["package_id"] = "Pilih paket yang tersedia."
		}
	}
	if len(form.Errors) > 0 {
		s.catalogCustomerForm(w, r, form, http.StatusUnprocessableEntity)
		return
	}
	err := s.catalogWriteCustomer(r.Context(), form, packageID)
	if err != nil {
		switch {
		case errors.Is(err, errCatalogDuplicate):
			form.Errors["kode_pelanggan"] = "Kode pelanggan sudah digunakan."
		case errors.Is(err, errCatalogPackageMissing):
			form.Errors["package_id"] = "Pilih paket yang tersedia."
		default:
			s.catalogDBError(w, r, err)
			return
		}
		s.catalogCustomerForm(w, r, form, http.StatusUnprocessableEntity)
		return
	}

	message := "Customer berhasil ditambahkan."
	if form.ID > 0 {
		message = "Data customer berhasil diperbarui."
	} else if packageID > 0 {
		message = "Customer berhasil ditambahkan dan tagihan otomatis dibuat."
	}
	setFlash(w, message)
	http.Redirect(w, r, "/customers", http.StatusFound)
}

func (s *Server) catalogWriteCustomer(ctx context.Context, form catalogForm, packageID int64) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	id := form.ID
	var packageValue any
	if packageID > 0 {
		if err := s.catalogLockRow(ctx, tx, "packages", packageID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return errCatalogPackageMissing
			}
			return err
		}
		packageValue = packageID
	}
	if id > 0 {
		if err := s.catalogLockRow(ctx, tx, "customers", id); err != nil {
			return err
		}
	}
	var duplicate bool
	err = tx.QueryRowContext(ctx, `
		SELECT EXISTS (SELECT 1 FROM customers WHERE kode_pelanggan = ? AND id <> ?)`,
		form.Values["kode_pelanggan"], id).Scan(&duplicate)
	if err != nil {
		return err
	}
	if duplicate {
		return errCatalogDuplicate
	}

	now := s.billingNow()
	timestamp := now.UTC().Format(time.DateTime)
	args := []any{
		form.Values["kode_pelanggan"], form.Values["nama"], form.Values["no_hp"],
		form.Values["alamat"], packageValue, timestamp,
	}
	var result sql.Result
	if id == 0 {
		result, err = tx.ExecContext(ctx, `
			INSERT INTO customers (kode_pelanggan, nama, no_hp, alamat, package_id, updated_at, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?)`, append(args, timestamp)...)
	} else {
		_, err = tx.ExecContext(ctx, `
			UPDATE customers SET kode_pelanggan = ?, nama = ?, no_hp = ?, alamat = ?, package_id = ?, updated_at = ?
			WHERE id = ?`, append(args, id)...)
	}
	if err != nil {
		return s.catalogWriteError(err)
	}

	event := "updated"
	if id == 0 {
		id, err = result.LastInsertId()
		if err != nil {
			return err
		}
		event = "created"
	}
	if err := s.syncChange(ctx, tx, "customer", event, id); err != nil {
		return err
	}
	if form.ID == 0 && packageID > 0 {
		result, err := tx.ExecContext(ctx, `
			INSERT INTO payments (customer_id, package_id, periode, tahun, jumlah_tagihan, status, tanggal_bayar, created_at, updated_at)
			SELECT ?, id, ?, ?, harga, 'belum_bayar', NULL, ?, ? FROM packages WHERE id = ?`,
			id, billingMonths[now.Month()-1], now.Year(), timestamp, timestamp, packageID)
		if err != nil {
			return err
		}
		paymentID, err := result.LastInsertId()
		if err != nil {
			return err
		}
		if err := s.syncChange(ctx, tx, "payment", "created", paymentID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Server) catalogCustomerDelete(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := catalogID(r)
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		s.catalogDBError(w, r, err)
		return
	}
	defer tx.Rollback()

	if err := s.catalogLockRow(ctx, tx, "customers", id); err != nil {
		s.catalogDBError(w, r, err)
		return
	}
	if err := s.catalogDelete(ctx, tx, "customer", "customers", id); err != nil {
		s.catalogDBError(w, r, err)
		return
	}
	setFlash(w, "Data customer berhasil dihapus.")
	http.Redirect(w, r, "/customers", http.StatusFound)
}

func (s *Server) catalogDelete(ctx context.Context, tx *sql.Tx, entity, table string, id int64) error {
	if err := s.syncChange(ctx, tx, entity, "deleted", id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM "+table+" WHERE id = ?", id); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Server) catalogLockRow(ctx context.Context, tx *sql.Tx, table string, id int64) error {
	if id <= 0 {
		return sql.ErrNoRows
	}
	query := "SELECT id FROM " + table + " WHERE id = ?"
	if s.Dialect == "mysql" {
		query += " FOR UPDATE"
	}
	var lockedID int64
	return tx.QueryRowContext(ctx, query, id).Scan(&lockedID)
}

func (s *Server) catalogDBError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, sql.ErrNoRows) {
		fail(w, r, http.StatusNotFound, "Data tidak ditemukan.")
		return
	}
	if s.Log != nil {
		s.Log.Error("catalog database operation failed", "method", r.Method, "error", err)
	}
	fail(w, r, http.StatusInternalServerError, "Data gagal diproses.")
}

func catalogID(r *http.Request) int64 {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 1 {
		return 0
	}
	return id
}

func catalogValues(r *http.Request, fields ...string) map[string]string {
	values := make(map[string]string, len(fields))
	for _, field := range fields {
		values[field] = strings.TrimSpace(r.PostForm.Get(field))
	}
	return values
}

func (form catalogForm) validateText(field, label string, maxLength int, required bool) {
	value := form.Values[field]
	if required && value == "" {
		form.Errors[field] = label + " wajib diisi."
	} else if utf8.RuneCountInString(value) > maxLength {
		form.Errors[field] = fmt.Sprintf("%s maksimal %d karakter.", label, maxLength)
	}
}

func catalogOptionalText(value string) any {
	if value == "" {
		return nil
	}
	return value
}

func (s *Server) catalogWriteError(err error) error {
	driver := sqlite.Driver
	if s.Dialect == "mysql" {
		driver = mysql.Driver
	}
	if driver.Failure(err) == db.UniqueViolation {
		return errCatalogDuplicate
	}
	return err
}

func catalogPageNumber(value string) int64 {
	page, err := strconv.ParseInt(value, 10, 53)
	if err != nil || page < 1 {
		return 1
	}
	return page
}

func catalogPagination(path string, query url.Values, key, anchor string, current, total, side int64) *catalogPageData {
	if total <= catalogPageSize {
		return nil
	}
	last := (total-1)/catalogPageSize + 1
	current = min(current, last)
	makeURL := func(page int64) string {
		values := make(url.Values, len(query)+1)
		for name, valuesForName := range query {
			values[name] = valuesForName
		}
		values.Set(key, strconv.FormatInt(page, 10))
		return (&url.URL{Path: path, RawQuery: values.Encode(), Fragment: anchor}).String()
	}

	data := &catalogPageData{
		Page: current, Last: last, Total: total,
		FirstItem: (current-1)*catalogPageSize + 1,
		LastItem:  min(current*catalogPageSize, total),
	}
	if current > 1 {
		data.Prev = makeURL(current - 1)
	}
	if current < last {
		data.Next = makeURL(current + 1)
	}
	pages := make([]int64, 0, 10)
	for page := int64(1); page <= last; page++ {
		if page <= 1+side || page >= last-side || (page >= current-side && page <= current+side) {
			pages = append(pages, page)
		}
	}
	previous := int64(0)
	for _, page := range pages {
		if previous > 0 && page-previous > 1 {
			data.Links = append(data.Links, catalogPageLink{Gap: true})
		}
		data.Links = append(data.Links, catalogPageLink{Number: page, URL: makeURL(page), Current: page == current})
		previous = page
	}
	return data
}
