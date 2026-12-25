package handlers

import (
	"database/sql"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"salira-backend/internal/db"
)

// Supermarket kecil Salira: katalog produk terpisah dari menu restoran.
// Produk tidak punya barcode, kasir mengetuk tombol produk di layar
// Kasir. Tax ikut pengaturan Tax yang ada (default, bisa diubah pemilik
// nanti). Stok berkurang saat terjual; stock -1 tidak dilacak, 0 habis.

type ShopCategory struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	SortOrder int    `json:"sort_order"`
}

type ShopProduct struct {
	ID          int64  `json:"id"`
	CategoryID  int64  `json:"category_id"`
	Category    string `json:"category"`
	Name        string `json:"name"`
	Price       int    `json:"price"`
	ImageURL    string `json:"image_url"`
	Stock       int    `json:"stock"`
	IsActive    bool   `json:"is_active"`
	TaxRateType string `json:"tax_rate_type"`
}

type ShopSaleItem struct {
	ProductID   int64  `json:"product_id"`
	Name        string `json:"name"`
	Price       int    `json:"price"`
	Qty         int    `json:"qty"`
	Subtotal    int    `json:"subtotal"`
	TaxRateType string `json:"tax_rate_type"`
	TaxPercent  int    `json:"tax_percent"`
}

// GET /api/shop/categories — staf.
func (s *Server) ListShopCategories(w http.ResponseWriter, r *http.Request) {
	rows, err := s.DB.Query("SELECT id, name, sort_order FROM shop_categories ORDER BY sort_order, name COLLATE NOCASE, id")
	if err != nil {
		writeError(w, http.StatusInternalServerError, "gagal membaca kategori toko")
		return
	}
	defer rows.Close()
	out := []ShopCategory{}
	for rows.Next() {
		var c ShopCategory
		if err := rows.Scan(&c.ID, &c.Name, &c.SortOrder); err == nil {
			out = append(out, c)
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// POST /api/shop/categories — admin.
func (s *Server) CreateShopCategory(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name string `json:"name"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" {
		writeError(w, http.StatusBadRequest, "nama kategori wajib diisi")
		return
	}
	res, err := s.DB.Exec("INSERT INTO shop_categories(name, sort_order) VALUES(?, (SELECT COALESCE(MAX(sort_order),0)+1 FROM shop_categories))", name)
	if err != nil {
		writeError(w, http.StatusBadRequest, "kategori toko sudah ada atau gagal disimpan")
		return
	}
	id, _ := res.LastInsertId()
	writeJSON(w, http.StatusCreated, ShopCategory{ID: id, Name: name})
}

// GET /api/shop/products — staf. Default hanya aktif; ?all=1 untuk admin.
func (s *Server) ListShopProducts(w http.ResponseWriter, r *http.Request) {
	query := `SELECT p.id, p.category_id, c.name, p.name, p.price, p.image_url, p.stock, p.is_active, p.tax_rate_type
		FROM shop_products p JOIN shop_categories c ON c.id = p.category_id`
	if r.URL.Query().Get("all") != "1" {
		query += " WHERE p.is_active = 1"
	}
	// Urutan tampil: kategori mengikuti sort_order yang diatur admin
	// (tidak diubah), di dalam tiap kategori produk urut abjad nama.
	// COLLATE NOCASE supaya huruf kapital/kecil tidak mengacaukan abjad.
	query += " ORDER BY c.sort_order, c.name COLLATE NOCASE, p.name COLLATE NOCASE, p.id"
	rows, err := s.DB.Query(query)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "gagal membaca produk toko")
		return
	}
	defer rows.Close()
	out := []ShopProduct{}
	for rows.Next() {
		var p ShopProduct
		var active int
		if err := rows.Scan(&p.ID, &p.CategoryID, &p.Category, &p.Name, &p.Price, &p.ImageURL, &p.Stock, &active, &p.TaxRateType); err == nil {
			p.IsActive = active == 1
			out = append(out, p)
		}
	}
	writeJSON(w, http.StatusOK, out)
}

type shopProductBody struct {
	CategoryID  *int64  `json:"category_id"`
	Name        *string `json:"name"`
	Price       *int    `json:"price"`
	ImageURL    *string `json:"image_url"`
	Stock       *int    `json:"stock"`
	IsActive    *bool   `json:"is_active"`
	TaxRateType *string `json:"tax_rate_type"`
}

func validateShopProduct(b shopProductBody, creating bool) string {
	if creating && (b.CategoryID == nil || b.Name == nil || b.Price == nil) {
		return "kategori, nama, dan harga produk wajib diisi"
	}
	if b.Name != nil && strings.TrimSpace(*b.Name) == "" {
		return "nama produk wajib diisi"
	}
	if b.Price != nil && *b.Price < 0 {
		return "harga tidak boleh negatif"
	}
	if b.TaxRateType != nil {
		if _, ok := validTaxRateType(*b.TaxRateType, "reduced"); !ok {
			return "tarif pajak harus standard atau reduced"
		}
	}
	if b.Stock != nil && *b.Stock < -1 {
		return "stok minimal -1 (tidak dilacak)"
	}
	return ""
}

// POST /api/shop/products — admin.
func (s *Server) CreateShopProduct(w http.ResponseWriter, r *http.Request) {
	var body shopProductBody
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if msg := validateShopProduct(body, true); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	stock := -1
	if body.Stock != nil {
		stock = *body.Stock
	}
	image := ""
	if body.ImageURL != nil {
		image = strings.TrimSpace(*body.ImageURL)
	}
	active := 1
	if body.IsActive != nil && !*body.IsActive {
		active = 0
	}
	rateType := "reduced"
	if body.TaxRateType != nil {
		rateType, _ = validTaxRateType(*body.TaxRateType, "reduced")
	}
	res, err := s.DB.Exec(
		"INSERT INTO shop_products(category_id, name, price, image_url, stock, is_active, tax_rate_type, created_at) VALUES(?, ?, ?, ?, ?, ?, ?, ?)",
		*body.CategoryID, strings.TrimSpace(*body.Name), *body.Price, image, stock, active, rateType, time.Now().UTC().Format(time.RFC3339))
	if err != nil {
		writeError(w, http.StatusBadRequest, "gagal menyimpan produk toko (kategori tidak ditemukan?)")
		return
	}
	id, _ := res.LastInsertId()
	writeJSON(w, http.StatusCreated, map[string]any{"id": id})
}

// PUT /api/shop/products/{id} — admin. Hanya field yang dikirim.
func (s *Server) UpdateShopProduct(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "id produk tidak valid")
		return
	}
	var body shopProductBody
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if msg := validateShopProduct(body, false); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	sets := []string{}
	args := []any{}
	add := func(col string, v any) { sets = append(sets, col+" = ?"); args = append(args, v) }
	if body.CategoryID != nil {
		add("category_id", *body.CategoryID)
	}
	if body.Name != nil {
		add("name", strings.TrimSpace(*body.Name))
	}
	if body.Price != nil {
		add("price", *body.Price)
	}
	if body.ImageURL != nil {
		add("image_url", strings.TrimSpace(*body.ImageURL))
	}
	if body.Stock != nil {
		add("stock", *body.Stock)
	}
	if body.IsActive != nil {
		v := 0
		if *body.IsActive {
			v = 1
		}
		add("is_active", v)
	}
	if body.TaxRateType != nil {
		rateType, _ := validTaxRateType(*body.TaxRateType, "reduced")
		add("tax_rate_type", rateType)
	}
	if len(sets) == 0 {
		writeError(w, http.StatusBadRequest, "tidak ada field yang diubah")
		return
	}
	args = append(args, id)
	res, err := s.DB.Exec("UPDATE shop_products SET "+strings.Join(sets, ", ")+" WHERE id = ?", args...)
	if err != nil {
		writeError(w, http.StatusBadRequest, "gagal mengubah produk toko")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		writeError(w, http.StatusNotFound, "produk toko tidak ditemukan")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": id})
}

// DELETE /api/shop/products/{id} — admin. Soft delete (nonaktif),
// supaya riwayat penjualan toko tetap utuh.
func (s *Server) DeleteShopProduct(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "id produk tidak valid")
		return
	}
	var sold int
	// Produk yang pernah digabung ke tagihan meja juga tidak boleh
	// dihapus permanen: audit bill_shop_items harus tetap utuh.
	_ = s.DB.QueryRow(
		`SELECT (SELECT COUNT(*) FROM shop_sale_items WHERE product_id = ?)
		      + (SELECT COUNT(*) FROM bill_shop_items WHERE product_id = ?)`, id, id).Scan(&sold)
	var res sql.Result
	if sold == 0 {
		res, err = s.DB.Exec("DELETE FROM shop_products WHERE id = ?", id)
	} else {
		res, err = s.DB.Exec("UPDATE shop_products SET is_active = 0 WHERE id = ?", id)
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "gagal menonaktifkan produk toko")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		writeError(w, http.StatusNotFound, "produk toko tidak ditemukan")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "is_active": false})
}

// existingShopSale mengembalikan penjualan toko tersimpan (anti-dobel)
// lengkap dengan rincian pajaknya, tanpa hitung ulang pengaturan baru.
// shopPayloadHash mengikat kunci anti-dobel ke isi keranjang+uang.
func shopPayloadHash(items []struct {
	ProductID int64 `json:"product_id"`
	Qty       int   `json:"qty"`
}, amountPaid int) string {
	qtyByID := map[int64]int{}
	for _, it := range items {
		qtyByID[it.ProductID] += it.Qty
	}
	ids := []int64{}
	for id := range qtyByID {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	type line struct {
		ProductID int64 `json:"product_id"`
		Qty       int   `json:"qty"`
	}
	lines := []line{}
	for _, id := range ids {
		lines = append(lines, line{id, qtyByID[id]})
	}
	return payloadHash(map[string]any{"items": lines, "amount_paid": amountPaid})
}

func (s *Server) existingShopSale(idemKey, hash string) (map[string]any, bool, bool) {
	var eid int64
	var ecode, ecreated, breakdownRaw, storedHash string
	var esub, etax, etotal, epaid, echange, eincluded, eenabled, epercent int
	err := s.DB.QueryRow(`SELECT id, code, subtotal, tax_amount, total, amount_paid, change_amount, created_at, tax_breakdown_json, tax_included, tax_enabled, tax_percent, idempotency_hash FROM shop_sales WHERE idempotency_key = ?`, idemKey).
		Scan(&eid, &ecode, &esub, &etax, &etotal, &epaid, &echange, &ecreated, &breakdownRaw, &eincluded, &eenabled, &epercent, &storedHash)
	if err != nil {
		return nil, false, false
	}
	if storedHash != "" && storedHash != hash {
		return nil, false, true // kunci sama, payload beda -> 409
	}
	eitems := []ShopSaleItem{}
	rows, _ := s.DB.Query("SELECT product_id, name_snapshot, price_snapshot, qty, subtotal, tax_rate_type, tax_percent_snapshot FROM shop_sale_items WHERE sale_id = ?", eid)
	if rows != nil {
		for rows.Next() {
			var it ShopSaleItem
			if rows.Scan(&it.ProductID, &it.Name, &it.Price, &it.Qty, &it.Subtotal, &it.TaxRateType, &it.TaxPercent) == nil {
				eitems = append(eitems, it)
			}
		}
		rows.Close()
	}
	return map[string]any{"id": eid, "code": ecode, "source": "toko", "items": eitems, "subtotal": esub,
		"tax_amount": etax, "tax_percent": epercent, "tax_enabled": eenabled == 1,
		"tax_included":  eincluded == 1 || (etax > 0 && etotal == esub),
		"tax_breakdown": parseBreakdown(breakdownRaw),
		"total":         etotal, "amount_paid": epaid, "change": echange, "created_at": ecreated, "duplicate": true}, true, false
}

// POST /api/shop/sales — staf (kasir/admin di meja kasir).
// Body: {items:[{product_id, qty}], amount_paid}
// Harga selalu dibaca ulang dari database; kurang bayar ditolak;
// stok berkurang dalam transaksi yang sama.
func (s *Server) CreateShopSale(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Items []struct {
			ProductID int64 `json:"product_id"`
			Qty       int   `json:"qty"`
		} `json:"items"`
		AmountPaid int    `json:"amount_paid"`
		IdemKey    string `json:"idempotency_key"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if body.IdemKey == "" {
		writeError(w, http.StatusBadRequest, idemKeyRequiredMsg)
		return
	}
	hash := shopPayloadHash(body.Items, body.AmountPaid)
	if existing, ok, mismatch := s.existingShopSale(body.IdemKey, hash); mismatch {
		writeError(w, http.StatusConflict, idemPayloadMismatchMsg)
		return
	} else if ok {
		writeJSON(w, http.StatusCreated, existing)
		return
	}
	if len(body.Items) == 0 {
		writeError(w, http.StatusBadRequest, "keranjang toko masih kosong")
		return
	}
	// Gabungkan produk yang sama supaya cek stok tidak dobel.
	qtyByID := map[int64]int{}
	order := []int64{}
	for _, it := range body.Items {
		if it.Qty <= 0 || it.Qty > 999 {
			writeError(w, http.StatusBadRequest, "jumlah produk harus 1-999")
			return
		}
		if _, seen := qtyByID[it.ProductID]; !seen {
			order = append(order, it.ProductID)
		}
		qtyByID[it.ProductID] += it.Qty
	}

	// Tax dibaca sebelum transaksi: koneksi SQLite hanya satu, query
	// pengaturan di tengah transaksi terbuka akan deadlock.
	cfg := s.taxConfig()
	taxEnabled, taxPercent, taxLabel := cfg.Enabled, cfg.Percent, cfg.Label
	taxExcluded := cfg.Excluded
	tx, err := s.DB.Begin()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "gagal memulai transaksi toko")
		return
	}
	defer tx.Rollback()

	items := []ShopSaleItem{}
	subtotal := 0
	for _, pid := range order {
		var name, rateType string
		var price, stock, active int
		err := tx.QueryRow("SELECT name, price, stock, is_active, tax_rate_type FROM shop_products WHERE id = ?", pid).
			Scan(&name, &price, &stock, &active, &rateType)
		if err == sql.ErrNoRows {
			writeError(w, http.StatusBadRequest, "produk toko tidak ditemukan")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "gagal membaca produk toko")
			return
		}
		if active != 1 {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("produk %s sedang nonaktif", name))
			return
		}
		qty := qtyByID[pid]
		if stock >= 0 && qty > stock {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("stok %s tinggal %d", name, stock))
			return
		}
		if stock >= 0 {
			if _, err := tx.Exec("UPDATE shop_products SET stock = stock - ? WHERE id = ? AND stock >= ?", qty, pid, qty); err != nil {
				writeError(w, http.StatusInternalServerError, "gagal mengurangi stok toko")
				return
			}
		}
		line := price * qty
		subtotal += line
		items = append(items, ShopSaleItem{ProductID: pid, Name: name, Price: price, Qty: qty, Subtotal: line, TaxRateType: rateType, TaxPercent: cfg.percentFor(rateType)})
	}

	parts := []db.TaxGroup{}
	for _, it := range items {
		parts = append(parts, db.TaxGroup{RateType: it.TaxRateType, Percent: it.TaxPercent, Subtotal: it.Subtotal})
	}
	groups, taxAmount, total := db.CalcTaxGroups(parts, taxEnabled, taxExcluded)
	if body.AmountPaid < total {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("uang kurang %d yen", total-body.AmountPaid))
		return
	}
	change := body.AmountPaid - total
	now := time.Now().UTC().Format(time.RFC3339)
	user := currentUser(r)
	// Kode sementara unik, diganti SLR-T-<id> setelah insert.
	tmpCode := fmt.Sprintf("SLR-T-TMP-%d", time.Now().UnixNano())
	res, err := tx.Exec(
		`INSERT INTO shop_sales(code, subtotal, tax_percent, tax_enabled, tax_amount, total,
		 amount_paid, change_amount, cashier_id, created_at, idempotency_key, tax_breakdown_json, tax_included, idempotency_hash) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		tmpCode, subtotal, taxPercent, boolInt(taxEnabled), taxAmount, total,
		body.AmountPaid, change, user.ID, now, nullStr(body.IdemKey), breakdownJSON(groups), boolInt(!taxExcluded), hash)
	if err != nil {
		if isUniqueErr(err) {
			// Request bersamaan dengan kunci yang sama sudah
			// tercatat: batalkan transaksi ini (stok kembali)
			// lalu kembalikan penjualan yang sudah ada.
			_ = tx.Rollback()
			if existing, ok, mismatch := s.existingShopSale(body.IdemKey, hash); mismatch {
				writeError(w, http.StatusConflict, idemPayloadMismatchMsg)
				return
			} else if ok {
				writeJSON(w, http.StatusCreated, existing)
				return
			}
		}
		writeError(w, http.StatusInternalServerError, "gagal menyimpan penjualan toko")
		return
	}
	saleID, _ := res.LastInsertId()
	code := fmt.Sprintf("SLR-T-%03d", saleID)
	if _, err := tx.Exec("UPDATE shop_sales SET code = ? WHERE id = ?", code, saleID); err != nil {
		writeError(w, http.StatusInternalServerError, "gagal membuat kode penjualan toko")
		return
	}
	for _, it := range items {
		if _, err := tx.Exec(
			"INSERT INTO shop_sale_items(sale_id, product_id, name_snapshot, price_snapshot, qty, subtotal, tax_rate_type, tax_percent_snapshot) VALUES(?, ?, ?, ?, ?, ?, ?, ?)",
			saleID, it.ProductID, it.Name, it.Price, it.Qty, it.Subtotal, it.TaxRateType, it.TaxPercent); err != nil {
			writeError(w, http.StatusInternalServerError, "gagal menyimpan item penjualan toko")
			return
		}
	}
	if err := tx.Commit(); err != nil {
		writeError(w, http.StatusInternalServerError, "gagal menyelesaikan penjualan toko")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"id": saleID, "code": code, "source": "toko",
		"items": items, "subtotal": subtotal,
		"tax_label": taxLabel, "tax_percent": taxPercent, "tax_enabled": taxEnabled,
		"tax_amount": taxAmount, "tax_included": !taxExcluded, "tax_breakdown": groups, "total": total,
		"amount_paid": body.AmountPaid, "change": change,
		"created_at": now,
	})
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// POST /api/shop/quick-product — staf. Produk baru yang baru datang:
// kasir ketik nama + harga, produk langsung terdaftar (kategori
// "Produk Baru", stok tidak dilacak) dan bisa dijual sekarang juga.
// Nama yang sama memakai produk yang sudah ada, harga diperbarui.
func (s *Server) QuickCreateShopProduct(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name  string `json:"name"`
		Price int    `json:"price"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" || body.Price < 0 {
		writeError(w, http.StatusBadRequest, "nama dan harga produk wajib diisi")
		return
	}
	var existingID, existingCatID int64
	var existingRate string
	err := s.DB.QueryRow("SELECT id, category_id, tax_rate_type FROM shop_products WHERE lower(name) = lower(?)", name).Scan(&existingID, &existingCatID, &existingRate)
	if err == nil {
		_, _ = s.DB.Exec("UPDATE shop_products SET price = ?, is_active = 1 WHERE id = ?", body.Price, existingID)
		// Tarif asli produk dikembalikan supaya pratinjau kasir sama
		// dengan yang dicatat backend (produk baru = ringan).
		writeJSON(w, http.StatusOK, map[string]any{"id": existingID, "category_id": existingCatID, "name": name, "price": body.Price, "stock": -1, "is_active": true, "tax_rate_type": existingRate})
		return
	}
	var catID int64
	err = s.DB.QueryRow("SELECT id FROM shop_categories WHERE name = 'Produk Baru'").Scan(&catID)
	if err != nil {
		res, cerr := s.DB.Exec("INSERT INTO shop_categories(name, sort_order) VALUES('Produk Baru', (SELECT COALESCE(MAX(sort_order),0)+1 FROM shop_categories))")
		if cerr != nil {
			writeError(w, http.StatusInternalServerError, "gagal membuat kategori produk baru")
			return
		}
		catID, _ = res.LastInsertId()
	}
	res, err := s.DB.Exec(
		"INSERT INTO shop_products(category_id, name, price, stock, is_active, tax_rate_type, created_at) VALUES(?, ?, ?, -1, 1, 'reduced', ?)",
		catID, name, body.Price, nowStr())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "gagal menyimpan produk baru")
		return
	}
	id, _ := res.LastInsertId()
	writeJSON(w, http.StatusCreated, map[string]any{"id": id, "category_id": catID, "name": name, "price": body.Price, "stock": -1, "is_active": true, "tax_rate_type": "reduced"})
}
