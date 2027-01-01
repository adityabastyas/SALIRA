package handlers

import (
	"database/sql"
	"fmt"
	"net/http"
	"strings"

	"github.com/skip2/go-qrcode"
)

// Model katalog yang dikirim sebagai JSON.

type Table struct {
	ID        int64  `json:"id"`
	Number    int    `json:"number"`
	Name      string `json:"name"`
	QRCode    string `json:"qr_code"`    // URL halaman pelanggan untuk meja ini
	Status    string `json:"status"`     // kosong | terisi
	IsActive  bool   `json:"is_active"`  // false = dinonaktifkan admin, QR/pesanan ditolak
	HasOrders bool   `json:"has_orders"` // true = pernah ada pesanan/history, hapus permanen diblokir
	Finished  bool   `json:"finished"`   // true = pelanggan sudah Selesai, pesanan baru ditolak sampai lunas/dibuka kunci
	HasUnpaid bool   `json:"has_unpaid"` // true = meja masih punya pesanan belum lunas (untuk gerbang peringatan HP baru)
}

type Category struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	SortOrder int    `json:"sort_order"`
}

type VariantOption struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	PriceDelta int    `json:"price_delta"`
}

type Variant struct {
	ID      int64           `json:"id"`
	Name    string          `json:"name"`
	Options []VariantOption `json:"options"`
}

type MenuItem struct {
	ID          int64     `json:"id"`
	CategoryID  int64     `json:"category_id"`
	Category    string    `json:"category"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	Price       int       `json:"price"`
	ImageURL    string    `json:"image_url"`
	Stock       int       `json:"stock"` // -1 = tidak dilacak
	IsActive    bool      `json:"is_active"`
	TaxRateType string    `json:"tax_rate_type"` // standard | reduced
	Variants    []Variant `json:"variants"`
}

// --- Meja ---

// GET /api/tables — publik untuk meja aktif. ?all=1 menampilkan juga
// meja nonaktif dan HANYA untuk staf yang login (Admin supaya bisa
// mengaktifkan lagi); publik yang meminta ?all=1 ditolak 401.
func (s *Server) ListTables(w http.ResponseWriter, r *http.Request) {
	if !s.requireStaffForAll(w, r) {
		return
	}
	query := `SELECT id, number, name, status, is_active, finished,
		EXISTS(SELECT 1 FROM orders WHERE table_id = tables.id),
		EXISTS(SELECT 1 FROM orders WHERE table_id = tables.id AND status IN ('baru','dimasak','siap')) FROM tables`
	if r.URL.Query().Get("all") != "1" {
		query += " WHERE is_active = 1"
	}
	query += " ORDER BY number"
	rows, err := s.DB.Query(query)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "gagal membaca meja")
		return
	}
	defer rows.Close()
	tables := []Table{}
	for rows.Next() {
		var t Table
		var active, finished, hasOrders, hasUnpaid int
		if err := rows.Scan(&t.ID, &t.Number, &t.Name, &t.Status, &active, &finished, &hasOrders, &hasUnpaid); err != nil {
			writeError(w, http.StatusInternalServerError, "gagal membaca meja")
			return
		}
		t.IsActive = active == 1
		t.Finished = finished == 1
		t.HasOrders = hasOrders == 1
		t.HasUnpaid = hasUnpaid == 1
		tables = append(tables, t)
	}
	writeJSON(w, http.StatusOK, tables)
}

// GET /api/tables/verify?table=N&key=K — publik. Memeriksa link QR meja:
// nomor meja + kode rahasianya harus cocok, dan mejanya harus aktif.
// Kalau tidak cocok (mis. pelanggan mengubah ?table=4 menjadi ?table=5),
// jawab 404 supaya frontend menampilkan halaman 404, bukan menu meja lain.
func (s *Server) VerifyTable(w http.ResponseWriter, r *http.Request) {
	number := queryInt(r, "table", 0)
	key := r.URL.Query().Get("key")
	if number <= 0 || !s.validTableLinkKey(number, key) {
		writeError(w, http.StatusNotFound, "link meja tidak valid, scan QR di meja")
		return
	}
	var t Table
	var active, finished, hasUnpaid int
	if err := s.DB.QueryRow(`SELECT id, number, name, status, is_active, finished,
		EXISTS(SELECT 1 FROM orders WHERE table_id = tables.id AND status IN ('baru','dimasak','siap'))
		FROM tables WHERE number = ?`, number).
		Scan(&t.ID, &t.Number, &t.Name, &t.Status, &active, &finished, &hasUnpaid); err == sql.ErrNoRows {
		writeError(w, http.StatusNotFound, "meja tidak ditemukan")
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, "gagal membaca meja")
		return
	}
	t.IsActive = active == 1
	t.Finished = finished == 1
	t.HasUnpaid = hasUnpaid == 1
	if !t.IsActive {
		writeError(w, http.StatusNotFound, "meja sudah dinonaktifkan")
		return
	}
	t.QRCode = s.customerURL(t.Number)
	writeJSON(w, http.StatusOK, t)
}

// POST /api/tables/{id}/finish — PUBLIK (pelanggan, dengan table_key dari
// QR meja). Pelanggan menekan "Selesai & Bayar di Kasir": meja dikunci
// (finished=1) supaya pesanan baru ditolak sampai kasir melunasi
// tagihannya atau membuka kunci. Hanya mengunci kalau meja itu memang
// masih punya pesanan belum lunas; kalau tidak ada, tidak ada yang
// perlu dikunci dan meja tetap bisa dipesan tamu berikutnya.
func (s *Server) FinishTable(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "id meja tidak valid")
		return
	}
	var body struct {
		TableKey string `json:"table_key"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.checkTableKey(id, body.TableKey); err != nil {
		status, msg := orderErr(err)
		writeError(w, status, msg)
		return
	}
	var unpaid int
	if err := s.DB.QueryRow(
		"SELECT COUNT(*) FROM orders WHERE table_id = ? AND status IN ('baru','dimasak','siap')", id,
	).Scan(&unpaid); err != nil {
		writeError(w, http.StatusInternalServerError, "gagal memeriksa tagihan meja")
		return
	}
	if unpaid == 0 {
		writeError(w, http.StatusBadRequest, "belum ada pesanan yang perlu diselesaikan di meja ini")
		return
	}
	if _, err := s.DB.Exec("UPDATE tables SET finished = 1 WHERE id = ?", id); err != nil {
		writeError(w, http.StatusInternalServerError, "gagal menyelesaikan meja")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "finished": true})
}

// POST /api/tables/{id}/unlock — kasir/admin. Membuka kunci meja yang
// sudah Selesai (mis. pelanggan salah tekan), supaya meja itu bisa
// menerima pesanan lagi. Pembayaran di kasir juga membuka kunci ini
// secara otomatis, begitu juga pembatalan semua pesanan di meja itu.
func (s *Server) UnlockTable(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "id meja tidak valid")
		return
	}
	if _, err := s.DB.Exec("UPDATE tables SET finished = 0 WHERE id = ?", id); err != nil {
		writeError(w, http.StatusInternalServerError, "gagal membuka kunci meja")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "finished": false})
}

// POST /api/tables — admin. Body: {number, name?}.
// Admin boleh menambah meja kapan saja, tanpa jumlah meja yang tetap.
func (s *Server) CreateTable(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Number int    `json:"number"`
		Name   string `json:"name"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if body.Number <= 0 {
		writeError(w, http.StatusBadRequest, "number meja harus lebih dari 0")
		return
	}
	if body.Name == "" {
		body.Name = fmt.Sprintf("Meja %d", body.Number)
	}
	now := nowStr()
	res, err := s.DB.Exec(
		"INSERT INTO tables(number, name, qr_code, status, is_active, created_at) VALUES(?, ?, ?, 'kosong', 1, ?)",
		body.Number, body.Name, s.customerURL(body.Number), now)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			writeError(w, http.StatusConflict, "nomor meja sudah ada")
			return
		}
		writeError(w, http.StatusInternalServerError, "gagal menambah meja")
		return
	}
	id, _ := res.LastInsertId()
	writeJSON(w, http.StatusCreated, Table{ID: id, Number: body.Number, Name: body.Name, QRCode: s.customerURL(body.Number), Status: "kosong", IsActive: true})
}

// PATCH /api/tables/{id} — admin. Body: {name?, is_active?}.
// Nama meja boleh diubah kapan saja; nomor meja TIDAK bisa diubah karena
// nomor itu identitas QR dan kode tagihan meja tersebut.
// Menonaktifkan meja diblokir kalau meja masih terisi / masih ada pesanan
// yang belum lunas, supaya tagihan tidak hilang. Meja dinonaktifkan bukan
// dihapus: history tetap utuh dan meja bisa diaktifkan lagi.
func (s *Server) UpdateTable(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "id meja tidak valid")
		return
	}
	var body struct {
		Name     *string `json:"name"`
		IsActive *bool   `json:"is_active"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var current Table
	var active, finished int
	if err := s.DB.QueryRow("SELECT id, number, name, status, is_active, finished FROM tables WHERE id = ?", id).
		Scan(&current.ID, &current.Number, &current.Name, &current.Status, &active, &finished); err == sql.ErrNoRows {
		writeError(w, http.StatusNotFound, "meja tidak ditemukan")
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, "gagal membaca meja")
		return
	}
	current.IsActive = active == 1
	current.Finished = finished == 1
	current.QRCode = s.customerURL(current.Number)

	if body.Name != nil {
		name := strings.TrimSpace(*body.Name)
		if name == "" {
			writeError(w, http.StatusBadRequest, "nama meja tidak boleh kosong")
			return
		}
		if _, err := s.DB.Exec("UPDATE tables SET name = ? WHERE id = ?", name, id); err != nil {
			writeError(w, http.StatusInternalServerError, "gagal mengubah nama meja")
			return
		}
		current.Name = name
	}
	if body.IsActive != nil && *body.IsActive != current.IsActive {
		if !*body.IsActive {
			var unpaid int
			if err := s.DB.QueryRow(
				"SELECT COUNT(*) FROM orders WHERE table_id = ? AND status IN ('baru','dimasak','siap')", id,
			).Scan(&unpaid); err != nil {
				writeError(w, http.StatusInternalServerError, "gagal memeriksa tagihan meja")
				return
			}
			if current.Status != "kosong" || unpaid > 0 {
				writeError(w, http.StatusConflict, "meja masih ada tagihan belum lunas, lunasi dulu sebelum dinonaktifkan")
				return
			}
			if _, err := s.DB.Exec("UPDATE tables SET is_active = 0 WHERE id = ?", id); err != nil {
				writeError(w, http.StatusInternalServerError, "gagal menonaktifkan meja")
				return
			}
			current.IsActive = false
		} else {
			if _, err := s.DB.Exec("UPDATE tables SET is_active = 1 WHERE id = ?", id); err != nil {
				writeError(w, http.StatusInternalServerError, "gagal mengaktifkan meja")
				return
			}
			current.IsActive = true
		}
	}
	writeJSON(w, http.StatusOK, current)
}

// DELETE /api/tables/{id} — admin. Hapus permanen, HANYA untuk meja yang
// belum pernah ada pesanan/history sama sekali. Meja yang sudah punya
// history (pesanan lunas/batal sekali pun) ditolak 409 dan hanya bisa
// dinonaktifkan, supaya history tidak rusak. Meja tanpa pesanan pasti
// kosong, jadi tidak ada tagihan yang hilang.
func (s *Server) DeleteTable(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "id meja tidak valid")
		return
	}
	var exists int
	if err := s.DB.QueryRow("SELECT COUNT(*) FROM tables WHERE id = ?", id).Scan(&exists); err != nil {
		writeError(w, http.StatusInternalServerError, "gagal membaca meja")
		return
	}
	if exists == 0 {
		writeError(w, http.StatusNotFound, "meja tidak ditemukan")
		return
	}
	var orderCount int
	if err := s.DB.QueryRow("SELECT COUNT(*) FROM orders WHERE table_id = ?", id).Scan(&orderCount); err != nil {
		writeError(w, http.StatusInternalServerError, "gagal memeriksa history meja")
		return
	}
	if orderCount > 0 {
		writeError(w, http.StatusConflict, "meja sudah ada history pesanan, hanya bisa dinonaktifkan supaya history tetap utuh")
		return
	}
	if _, err := s.DB.Exec("DELETE FROM tables WHERE id = ?", id); err != nil {
		writeError(w, http.StatusInternalServerError, "gagal menghapus meja")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// GET /api/tables/{id}/qr — publik. Mengembalikan gambar PNG QR meja.
// QR-nya mengkodekan URL halaman pelanggan beserta kode rahasia meja,
// misal http://localhost:5173/order?table=5&key=...
func (s *Server) TableQR(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "id meja tidak valid")
		return
	}
	var number int
	var active int
	if err := s.DB.QueryRow("SELECT number, is_active FROM tables WHERE id = ?", id).Scan(&number, &active); err == sql.ErrNoRows {
		writeError(w, http.StatusNotFound, "meja tidak ditemukan")
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, "gagal membaca meja")
		return
	}
	if active != 1 {
		writeError(w, http.StatusNotFound, "meja sudah dinonaktifkan")
		return
	}
	png, err := qrcode.Encode(s.customerURL(number), qrcode.Medium, 256)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "gagal membuat QR")
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(png)
}

// --- Kategori & Menu ---

// GET /api/categories — publik.
func (s *Server) ListCategories(w http.ResponseWriter, r *http.Request) {
	rows, err := s.DB.Query("SELECT id, name, sort_order FROM categories ORDER BY sort_order, name COLLATE NOCASE, id")
	if err != nil {
		writeError(w, http.StatusInternalServerError, "gagal membaca kategori")
		return
	}
	defer rows.Close()
	cats := []Category{}
	for rows.Next() {
		var c Category
		if err := rows.Scan(&c.ID, &c.Name, &c.SortOrder); err != nil {
			writeError(w, http.StatusInternalServerError, "gagal membaca kategori")
			return
		}
		cats = append(cats, c)
	}
	writeJSON(w, http.StatusOK, cats)
}

// GET /api/menu?category_id=&q= — publik untuk menu aktif (pelanggan).
// ?all=1 menampilkan juga menu nonaktif dan HANYA untuk staf yang
// login (Admin); publik yang meminta ?all=1 ditolak 401.
func (s *Server) ListMenu(w http.ResponseWriter, r *http.Request) {
	if !s.requireStaffForAll(w, r) {
		return
	}
	q := r.URL.Query()
	query := `SELECT m.id, m.category_id, c.name, m.name, m.description, m.price, m.image_url, m.stock, m.is_active, m.tax_rate_type
		FROM menu_items m JOIN categories c ON c.id = m.category_id WHERE 1=1`
	args := []any{}
	if q.Get("category_id") != "" {
		query += " AND m.category_id = ?"
		args = append(args, q.Get("category_id"))
	}
	if q.Get("category") != "" {
		query += " AND c.name = ?"
		args = append(args, q.Get("category"))
	}
	if q.Get("q") != "" {
		query += " AND (m.name LIKE ? OR m.description LIKE ?)"
		like := "%" + q.Get("q") + "%"
		args = append(args, like, like)
	}
	if q.Get("all") != "1" {
		query += " AND m.is_active = 1"
	}
	// Urutan tampil: kategori mengikuti sort_order yang diatur admin
	// (tidak diubah), di dalam tiap kategori menu urut abjad nama.
	// COLLATE NOCASE supaya huruf kapital/kecil tidak mengacaukan abjad.
	query += " ORDER BY c.sort_order, c.name COLLATE NOCASE, m.name COLLATE NOCASE, m.id"

	rows, err := s.DB.Query(query, args...)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "gagal membaca menu")
		return
	}
	items := []MenuItem{}
	for rows.Next() {
		var it MenuItem
		var active int
		if err := rows.Scan(&it.ID, &it.CategoryID, &it.Category, &it.Name, &it.Description, &it.Price, &it.ImageURL, &it.Stock, &active, &it.TaxRateType); err != nil {
			writeError(w, http.StatusInternalServerError, "gagal membaca menu")
			rows.Close()
			return
		}
		it.IsActive = active == 1
		items = append(items, it)
	}
	rows.Close()
	// Varian diambil SETELAH rows ditutup: koneksi SQLite dibatasi 1,
	// query bersarang selagi rows terbuka akan deadlock.
	for i := range items {
		items[i].Variants = s.loadVariants(items[i].ID)
	}
	writeJSON(w, http.StatusOK, items)
}

// loadVariants mengambil varian + opsi untuk satu menu.
// Opsi diambil setelah rows varian ditutup (hindari query bersarang
// selagi rows terbuka, karena koneksi SQLite dibatasi 1).
func (s *Server) loadVariants(menuID int64) []Variant {
	rows, err := s.DB.Query("SELECT id, name FROM variants WHERE menu_id = ? ORDER BY id", menuID)
	if err != nil {
		return []Variant{}
	}
	variants := []Variant{}
	for rows.Next() {
		var v Variant
		if err := rows.Scan(&v.ID, &v.Name); err != nil {
			continue
		}
		variants = append(variants, v)
	}
	rows.Close()
	for i := range variants {
		variants[i].Options = []VariantOption{}
		orows, err := s.DB.Query("SELECT id, name, price_delta FROM variant_options WHERE variant_id = ? ORDER BY id", variants[i].ID)
		if err != nil {
			continue
		}
		for orows.Next() {
			var o VariantOption
			if err := orows.Scan(&o.ID, &o.Name, &o.PriceDelta); err == nil {
				variants[i].Options = append(variants[i].Options, o)
			}
		}
		orows.Close()
	}
	return variants
}

type menuInput struct {
	CategoryID  int64  `json:"category_id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Price       int    `json:"price"`
	ImageURL    string `json:"image_url"`
	Stock       *int   `json:"stock"`
	IsActive    *bool  `json:"is_active"`
	TaxRateType string `json:"tax_rate_type"`
	Variants    []struct {
		Name    string `json:"name"`
		Options []struct {
			Name       string `json:"name"`
			PriceDelta int    `json:"price_delta"`
		} `json:"options"`
	} `json:"variants"`
}

// POST /api/menu — admin.
func (s *Server) CreateMenu(w http.ResponseWriter, r *http.Request) {
	var body menuInput
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if body.Name == "" || body.CategoryID == 0 || body.Price < 0 {
		writeError(w, http.StatusBadRequest, "name, category_id, dan price (>=0) wajib diisi")
		return
	}
	stock := -1
	if body.Stock != nil {
		stock = *body.Stock
	}
	rateType, ok := validTaxRateType(body.TaxRateType, "standard")
	if !ok {
		writeError(w, http.StatusBadRequest, "tarif pajak harus standard atau reduced")
		return
	}
	res, err := s.DB.Exec(
		`INSERT INTO menu_items(category_id, name, description, price, image_url, stock, is_active, tax_rate_type, created_at)
		 VALUES(?, ?, ?, ?, ?, ?, 1, ?, ?)`,
		body.CategoryID, body.Name, body.Description, body.Price, body.ImageURL, stock, rateType, nowStr())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "gagal menambah menu")
		return
	}
	id, _ := res.LastInsertId()
	s.replaceVariants(id, body.Variants)
	writeJSON(w, http.StatusCreated, map[string]any{"id": id})
}

// PUT /api/menu/{id} — admin. Field yang tidak dikirim tidak diubah,
// kecuali variants: kalau dikirim (walau kosong), varian diganti semua.
func (s *Server) UpdateMenu(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "id menu tidak valid")
		return
	}
	var body struct {
		CategoryID  *int64  `json:"category_id"`
		Name        *string `json:"name"`
		Description *string `json:"description"`
		Price       *int    `json:"price"`
		ImageURL    *string `json:"image_url"`
		Stock       *int    `json:"stock"`
		IsActive    *bool   `json:"is_active"`
		TaxRateType *string `json:"tax_rate_type"`
		Variants    *[]struct {
			Name    string `json:"name"`
			Options []struct {
				Name       string `json:"name"`
				PriceDelta int    `json:"price_delta"`
			} `json:"options"`
		} `json:"variants"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	// Update per field dengan SQL terpisah supaya jelas untuk dipelajari.
	if body.CategoryID != nil {
		_, _ = s.DB.Exec("UPDATE menu_items SET category_id = ? WHERE id = ?", *body.CategoryID, id)
	}
	if body.Name != nil {
		_, _ = s.DB.Exec("UPDATE menu_items SET name = ? WHERE id = ?", *body.Name, id)
	}
	if body.Description != nil {
		_, _ = s.DB.Exec("UPDATE menu_items SET description = ? WHERE id = ?", *body.Description, id)
	}
	if body.Price != nil && *body.Price >= 0 {
		_, _ = s.DB.Exec("UPDATE menu_items SET price = ? WHERE id = ?", *body.Price, id)
	}
	if body.ImageURL != nil {
		var oldImageURL string
		_ = s.DB.QueryRow("SELECT image_url FROM menu_items WHERE id = ?", id).Scan(&oldImageURL)
		_, _ = s.DB.Exec("UPDATE menu_items SET image_url = ? WHERE id = ?", *body.ImageURL, id)
		// Foto upload lama yang diganti/dihapus dibersihkan dari disk.
		if oldImageURL != "" && oldImageURL != *body.ImageURL {
			s.deleteUploadedFile(oldImageURL)
		}
	}
	if body.Stock != nil {
		_, _ = s.DB.Exec("UPDATE menu_items SET stock = ? WHERE id = ?", *body.Stock, id)
	}
	if body.IsActive != nil {
		active := 0
		if *body.IsActive {
			active = 1
		}
		_, _ = s.DB.Exec("UPDATE menu_items SET is_active = ? WHERE id = ?", active, id)
	}
	if body.TaxRateType != nil {
		rateType, ok := validTaxRateType(*body.TaxRateType, "standard")
		if !ok {
			writeError(w, http.StatusBadRequest, "tarif pajak harus standard atau reduced")
			return
		}
		_, _ = s.DB.Exec("UPDATE menu_items SET tax_rate_type = ? WHERE id = ?", rateType, id)
	}
	if body.Variants != nil {
		// Ubah ke bentuk menuInput agar bisa dipakai ulang.
		var vs []struct {
			Name    string `json:"name"`
			Options []struct {
				Name       string `json:"name"`
				PriceDelta int    `json:"price_delta"`
			} `json:"options"`
		}
		for _, v := range *body.Variants {
			vs = append(vs, v)
		}
		s.replaceVariants(id, vs)
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// DELETE /api/menu/{id} — admin. Soft delete: menu dinonaktifkan,
// supaya snapshot di pesanan lama tetap utuh.
func (s *Server) DeleteMenu(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "id menu tidak valid")
		return
	}
	_, _ = s.DB.Exec("UPDATE menu_items SET is_active = 0 WHERE id = ?", id)
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// PATCH /api/menu/{id}/stock — admin/kasir. Body: {stock}; 0=habis, -1=tersedia/tidak dilacak. Hanya menu resto, stok toko tidak disentuh.
func (s *Server) UpdateStock(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "id menu tidak valid")
		return
	}
	var body struct {
		Stock int `json:"stock"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if body.Stock < -1 {
		writeError(w, http.StatusBadRequest, "stok tidak valid")
		return
	}
	res, err := s.DB.Exec("UPDATE menu_items SET stock = ? WHERE id = ?", body.Stock, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "stok gagal diubah")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		writeError(w, http.StatusNotFound, "menu tidak ditemukan")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) replaceVariants(menuID int64, variants any) {
	// Hapus varian lama, lalu tulis ulang. Sederhana dan aman untuk demo.
	_, _ = s.DB.Exec("DELETE FROM variant_options WHERE variant_id IN (SELECT id FROM variants WHERE menu_id = ?)", menuID)
	_, _ = s.DB.Exec("DELETE FROM variants WHERE menu_id = ?", menuID)
	type opt struct {
		Name       string `json:"name"`
		PriceDelta int    `json:"price_delta"`
	}
	type variant struct {
		Name    string `json:"name"`
		Options []opt  `json:"options"`
	}
	// variants datang dalam dua bentuk struct yang identik; normalisasi lewat JSON.
	raw, err := jsonMarshal(variants)
	if err != nil {
		return
	}
	var list []variant
	if err := jsonUnmarshal(raw, &list); err != nil {
		return
	}
	for _, v := range list {
		if v.Name == "" {
			continue
		}
		res, err := s.DB.Exec("INSERT INTO variants(menu_id, name) VALUES(?, ?)", menuID, v.Name)
		if err != nil {
			continue
		}
		vid, _ := res.LastInsertId()
		for _, o := range v.Options {
			_, _ = s.DB.Exec("INSERT INTO variant_options(variant_id, name, price_delta) VALUES(?, ?, ?)", vid, o.Name, o.PriceDelta)
		}
	}
}

// POST /api/categories — admin saja. Tambah kategori menu.
func (s *Server) CreateCategory(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name string `json:"name"`
	}
	if err := decodeJSON(r, &body); err != nil || body.Name == "" {
		writeError(w, http.StatusBadRequest, "nama kategori wajib diisi")
		return
	}
	var maxSort int
	_ = s.DB.QueryRow("SELECT COALESCE(MAX(sort_order),0) FROM categories").Scan(&maxSort)
	res, err := s.DB.Exec("INSERT INTO categories (name, sort_order) VALUES (?, ?)", body.Name, maxSort+1)
	if err != nil {
		writeError(w, http.StatusBadRequest, "kategori gagal dibuat, mungkin nama sudah ada")
		return
	}
	id, _ := res.LastInsertId()
	writeJSON(w, http.StatusCreated, map[string]any{"id": id, "name": body.Name, "sort_order": maxSort + 1})
}

// DELETE /api/categories/{id} — admin saja. Hanya kategori kosong.
func (s *Server) DeleteCategory(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var count int
	if err := s.DB.QueryRow("SELECT COUNT(*) FROM menu_items WHERE category_id = ?", id).Scan(&count); err != nil {
		writeError(w, http.StatusInternalServerError, "gagal memeriksa kategori")
		return
	}
	if count > 0 {
		writeError(w, http.StatusBadRequest, "kategori masih punya menu, pindahkan atau nonaktifkan menunya dulu")
		return
	}
	if _, err := s.DB.Exec("DELETE FROM categories WHERE id = ?", id); err != nil {
		writeError(w, http.StatusInternalServerError, "gagal menghapus kategori")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// GET /api/admin/tables — admin saja, termasuk qr_code rahasia.
func (s *Server) ListAdminTables(w http.ResponseWriter, r *http.Request) {
	rows, err := s.DB.Query(`SELECT id, number, name, status, is_active, finished,
		EXISTS(SELECT 1 FROM orders WHERE table_id = tables.id),
		EXISTS(SELECT 1 FROM orders WHERE table_id = tables.id AND status IN ('baru','dimasak','siap'))
		FROM tables ORDER BY number`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "gagal membaca meja")
		return
	}
	defer rows.Close()
	tables := []Table{}
	for rows.Next() {
		var t Table
		var active, finished, hasOrders, hasUnpaid int
		if err := rows.Scan(&t.ID, &t.Number, &t.Name, &t.Status, &active, &finished, &hasOrders, &hasUnpaid); err != nil {
			writeError(w, http.StatusInternalServerError, "gagal membaca meja")
			return
		}
		t.IsActive = active == 1
		t.Finished = finished == 1
		t.HasOrders = hasOrders == 1
		t.HasUnpaid = hasUnpaid == 1
		t.QRCode = s.customerURL(t.Number)
		tables = append(tables, t)
	}
	writeJSON(w, http.StatusOK, tables)
}
