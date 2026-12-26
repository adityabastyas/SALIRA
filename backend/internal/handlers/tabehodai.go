package handlers

import (
	"database/sql"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"time"

	"salira-backend/internal/db"
)

// Tabehodai: harga per orang bisa diubah kasir/admin, bawaan ¥2.000
// dan harga terakhir jadi bawaan berikutnya. 90 menit, tanpa meja,
// tabehodai sendiri TANPA pajak (keputusan lama), barang toko
// tambahan kena tarifnya masing-masing. Satu pembayaran, satu struk.

const tabehodaiMinutes = 90

func tabehodaiPriceSetting(s *Server) int {
	p, err := strconv.Atoi(db.GetSetting(s.DB, "tabehodai_price", "2000"))
	if err != nil || p < 0 {
		return 2000
	}
	return p
}

type TabehodaiItem struct {
	ProductID     int64  `json:"product_id"`
	Name          string `json:"name"`
	Price         int    `json:"price"`
	Qty           int    `json:"qty"`
	Subtotal      int    `json:"subtotal"`
	GrossSubtotal int    `json:"gross_subtotal"`
	PromoEnabled  bool   `json:"promo_enabled"`
	PromoQty      int    `json:"promo_qty"`
	PromoPrice    int    `json:"promo_price"`
	PromoBundles  int    `json:"promo_bundles"`
	PromoDiscount int    `json:"promo_discount"`
	TaxRateType   string `json:"tax_rate_type"`
	TaxPercent    int    `json:"tax_percent"`
}

type TabehodaiSale struct {
	ID             int64           `json:"id"`
	Code           string          `json:"code"`
	People         int             `json:"people"`
	PricePerPerson int             `json:"price_per_person"`
	Items          []TabehodaiItem `json:"items"`
	ExtrasSubtotal int             `json:"extras_subtotal"`
	PromoDiscount  int             `json:"promo_discount"`
	TaxAmount      int             `json:"tax_amount"`
	TaxPercent     int             `json:"tax_percent"`
	TaxIncluded    bool            `json:"tax_included"`
	TaxEnabled     bool            `json:"tax_enabled"`
	TaxBreakdown   []db.TaxGroup   `json:"tax_breakdown"`
	Subtotal       int             `json:"subtotal"`
	Total          int             `json:"total"`
	AmountPaid     int             `json:"amount_paid"`
	Change         int             `json:"change"`
	StartedAt      string          `json:"started_at"`
	EndsAt         string          `json:"ends_at"`
	CreatedAt      string          `json:"created_at"`
}

// existingTabehodai mengembalikan penjualan tersimpan lengkap dengan
// item + rincian pajaknya (anti-dobel, tanpa hitung ulang).
func tabehodaiPayloadHash(people, price, amountPaid int, items []struct {
	ProductID int64 `json:"product_id"`
	Qty       int   `json:"qty"`
}) string {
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
	return payloadHash(map[string]any{"people": people, "price": price, "amount_paid": amountPaid, "items": lines})
}

func (s *Server) existingTabehodai(idemKey, hash string) (TabehodaiSale, bool, bool) {
	var ex TabehodaiSale
	var breakdownRaw, storedHash string
	var included, enabled int
	err := s.DB.QueryRow(`SELECT id, code, people, price_per_person, subtotal, extras_subtotal, promo_discount, tax_amount, tax_percent, tax_enabled, tax_included, tax_breakdown_json, total, amount_paid, change_amount, started_at, ends_at, created_at, idempotency_hash FROM tabehodai_sales WHERE idempotency_key = ?`, idemKey).
		Scan(&ex.ID, &ex.Code, &ex.People, &ex.PricePerPerson, &ex.Subtotal, &ex.ExtrasSubtotal, &ex.PromoDiscount, &ex.TaxAmount, &ex.TaxPercent, &enabled, &included, &breakdownRaw, &ex.Total, &ex.AmountPaid, &ex.Change, &ex.StartedAt, &ex.EndsAt, &ex.CreatedAt, &storedHash)
	if err != nil {
		return ex, false, false
	}
	if storedHash != "" && storedHash != hash {
		return ex, false, true
	}
	ex.TaxEnabled = enabled == 1
	ex.TaxIncluded = included == 1
	ex.TaxBreakdown = parseBreakdown(breakdownRaw)
	ex.Items = []TabehodaiItem{}
	rows, _ := s.DB.Query("SELECT product_id, name, price, qty, subtotal, gross_subtotal, promo_enabled_snapshot, promo_qty_snapshot, promo_price_snapshot, promo_discount, tax_rate_type, tax_percent_snapshot FROM tabehodai_items WHERE sale_id = ? ORDER BY id", ex.ID)
	if rows != nil {
		for rows.Next() {
			var it TabehodaiItem
			var pid *int64
			var promoEnabled int
			if rows.Scan(&pid, &it.Name, &it.Price, &it.Qty, &it.Subtotal, &it.GrossSubtotal, &promoEnabled, &it.PromoQty, &it.PromoPrice, &it.PromoDiscount, &it.TaxRateType, &it.TaxPercent) == nil {
				if pid != nil {
					it.ProductID = *pid
				}
				it.PromoEnabled = promoEnabled == 1
				if it.GrossSubtotal == 0 {
					it.GrossSubtotal = it.Subtotal + it.PromoDiscount
				}
				if it.PromoEnabled && it.PromoQty >= 2 {
					it.PromoBundles = it.Qty / it.PromoQty
				}
				ex.Items = append(ex.Items, it)
			}
		}
		rows.Close()
	}
	return ex, true, false
}

// POST /api/tabehodai — staf. Daftar + bayar di awal.
// Atomik: stok extras, baris penjualan, dan item dalam SATU
// transaksi; gagal di tengah = semua batal, stok tidak bocor.
func (s *Server) CreateTabehodai(w http.ResponseWriter, r *http.Request) {
	var body struct {
		People         int    `json:"people"`
		PricePerPerson int    `json:"price_per_person"`
		AmountPaid     int    `json:"amount_paid"`
		IdemKey        string `json:"idempotency_key"`
		Items          []struct {
			ProductID int64 `json:"product_id"`
			Qty       int   `json:"qty"`
		} `json:"items"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if body.IdemKey == "" {
		writeError(w, http.StatusBadRequest, idemKeyRequiredMsg)
		return
	}
	hash := tabehodaiPayloadHash(body.People, body.PricePerPerson, body.AmountPaid, body.Items)
	if ex, ok, mismatch := s.existingTabehodai(body.IdemKey, hash); mismatch {
		writeError(w, http.StatusConflict, idemPayloadMismatchMsg)
		return
	} else if ok {
		writeJSON(w, http.StatusCreated, ex)
		return
	}
	if body.People < 1 || body.People > 100 {
		writeError(w, http.StatusBadRequest, "jumlah orang harus 1-100")
		return
	}
	price := body.PricePerPerson
	if price == 0 {
		price = tabehodaiPriceSetting(s)
	}
	if price < 0 || price > 1000000 {
		writeError(w, http.StatusBadRequest, "harga per orang tidak valid")
		return
	}
	// Gabungkan extras produk yang sama dulu: cek stok atas jumlah
	// gabungan, bukan per baris (oversell lewat baris kembar).
	qtyByID := map[int64]int{}
	order := []int64{}
	for _, it := range body.Items {
		if it.Qty < 1 || it.Qty > 999 {
			writeError(w, http.StatusBadRequest, "jumlah barang tambahan tidak valid")
			return
		}
		if _, seen := qtyByID[it.ProductID]; !seen {
			order = append(order, it.ProductID)
		}
		qtyByID[it.ProductID] += it.Qty
		if qtyByID[it.ProductID] > 999 {
			writeError(w, http.StatusBadRequest, "jumlah barang tambahan tidak valid")
			return
		}
	}

	cfg := s.taxConfig()
	tx, err := s.DB.Begin()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "gagal memulai transaksi tabehodai")
		return
	}
	defer tx.Rollback()

	items := []TabehodaiItem{}
	extras := 0
	promoDiscount := 0
	for _, pid := range order {
		qty := qtyByID[pid]
		var name, rateType string
		var p, stock, active, promoEnabledInt, promoQty, promoPrice int
		err := tx.QueryRow("SELECT name, price, stock, is_active, tax_rate_type, promo_enabled, promo_qty, promo_price FROM shop_products WHERE id = ?", pid).
			Scan(&name, &p, &stock, &active, &rateType, &promoEnabledInt, &promoQty, &promoPrice)
		if err == sql.ErrNoRows || active != 1 {
			writeError(w, http.StatusBadRequest, "produk toko tidak ditemukan")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "gagal membaca produk toko")
			return
		}
		if stock >= 0 {
			res, err := tx.Exec("UPDATE shop_products SET stock = stock - ? WHERE id = ? AND stock >= ?", qty, pid, qty)
			if err != nil {
				writeError(w, http.StatusInternalServerError, "gagal mengurangi stok")
				return
			}
			if n, _ := res.RowsAffected(); n == 0 {
				writeError(w, http.StatusBadRequest, "stok "+name+" tidak cukup")
				return
			}
		}
		bundles, discount, gross, effective := calcPromo(qty, p, promoEnabledInt == 1, promoQty, promoPrice)
		items = append(items, TabehodaiItem{ProductID: pid, Name: name, Price: p, Qty: qty, Subtotal: effective, GrossSubtotal: gross,
			PromoEnabled: promoEnabledInt == 1, PromoQty: promoQty, PromoPrice: promoPrice, PromoBundles: bundles, PromoDiscount: discount,
			TaxRateType: rateType, TaxPercent: cfg.percentFor(rateType)})
		extras += effective
		promoDiscount += discount
	}
	// Tabehodai sendiri TANPA pajak dua mode (keputusan lama).
	base := body.People * price
	parts := []db.TaxGroup{}
	for _, it := range items {
		parts = append(parts, db.TaxGroup{RateType: it.TaxRateType, Percent: it.TaxPercent, Subtotal: it.Subtotal})
	}
	groups, taxAmount, extrasTotal := db.CalcTaxGroups(parts, cfg.Enabled, cfg.Excluded)
	total := base + extrasTotal
	subtotal := base + extras
	taxPercent, taxIncluded := cfg.Percent, !cfg.Excluded
	if body.AmountPaid < total {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"error": "uang kurang", "total": total, "shortfall": total - body.AmountPaid,
		})
		return
	}
	now := time.Now()
	started := now.Format(time.RFC3339)
	ends := now.Add(tabehodaiMinutes * time.Minute).Format(time.RFC3339)
	var maxID int64
	_ = tx.QueryRow("SELECT COALESCE(MAX(id), 0) FROM tabehodai_sales").Scan(&maxID)
	code := fmt.Sprintf("SLR-H-%03d", maxID+1)
	res, err := tx.Exec(
		`INSERT INTO tabehodai_sales(code, people, price_per_person, total, amount_paid, change_amount, cashier_id, started_at, ends_at, created_at, idempotency_key, subtotal, extras_subtotal, promo_discount, tax_amount, tax_percent, tax_enabled, tax_included, tax_breakdown_json, idempotency_hash)
		 VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		code, body.People, price, total, body.AmountPaid, body.AmountPaid-total,
		currentUser(r).ID, started, ends, nowStr(), nullStr(body.IdemKey),
		subtotal, extras, promoDiscount, taxAmount, taxPercent, boolInt(cfg.Enabled), boolInt(taxIncluded), breakdownJSON(groups), hash)
	if err != nil {
		_ = tx.Rollback()
		if isUniqueErr(err) {
			if ex, ok, mismatch := s.existingTabehodai(body.IdemKey, hash); mismatch {
				writeError(w, http.StatusConflict, idemPayloadMismatchMsg)
				return
			} else if ok {
				writeJSON(w, http.StatusCreated, ex)
				return
			}
		}
		writeError(w, http.StatusInternalServerError, "gagal menyimpan tabehodai")
		return
	}
	id, _ := res.LastInsertId()
	for _, it := range items {
		if _, err := tx.Exec(`INSERT INTO tabehodai_items(sale_id, product_id, name, price, qty, subtotal, gross_subtotal, promo_enabled_snapshot, promo_qty_snapshot, promo_price_snapshot, promo_discount, tax_rate_type, tax_percent_snapshot) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			id, it.ProductID, it.Name, it.Price, it.Qty, it.Subtotal, it.GrossSubtotal, boolInt(it.PromoEnabled), it.PromoQty, it.PromoPrice, it.PromoDiscount, it.TaxRateType, it.TaxPercent); err != nil {
			writeError(w, http.StatusInternalServerError, "gagal menyimpan item tabehodai")
			return
		}
	}
	// Harga terakhir jadi bawaan berikutnya, dalam transaksi yang sama.
	if _, err := tx.Exec(`INSERT INTO settings(key, value) VALUES('tabehodai_price', ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, strconv.Itoa(price)); err != nil {
		writeError(w, http.StatusInternalServerError, "gagal menyimpan harga tabehodai")
		return
	}
	if err := tx.Commit(); err != nil {
		writeError(w, http.StatusInternalServerError, "gagal menyelesaikan tabehodai")
		return
	}
	sale := TabehodaiSale{ID: id, Code: code, People: body.People, PricePerPerson: price,
		Items: items, ExtrasSubtotal: extras, PromoDiscount: promoDiscount, Subtotal: subtotal, TaxAmount: taxAmount, TaxPercent: taxPercent, TaxIncluded: taxIncluded, TaxEnabled: cfg.Enabled, TaxBreakdown: groups,
		Total: total, AmountPaid: body.AmountPaid, Change: body.AmountPaid - total,
		StartedAt: started, EndsAt: ends, CreatedAt: nowStr()}
	s.Broker.Publish("tabehodai_created", sale)
	writeJSON(w, http.StatusCreated, sale)
}

// GET /api/tabehodai/active — staf. Yang masih berjalan.
func (s *Server) ListActiveTabehodai(w http.ResponseWriter, r *http.Request) {
	rows, err := s.DB.Query(
		`SELECT id, code, people, price_per_person, total, amount_paid, change_amount, started_at, ends_at, created_at
		 FROM tabehodai_sales WHERE ends_at > ? ORDER BY ends_at`, time.Now().Format(time.RFC3339))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "gagal membaca tabehodai")
		return
	}
	defer rows.Close()
	out := []TabehodaiSale{}
	for rows.Next() {
		var t TabehodaiSale
		if err := rows.Scan(&t.ID, &t.Code, &t.People, &t.PricePerPerson, &t.Total, &t.AmountPaid, &t.Change, &t.StartedAt, &t.EndsAt, &t.CreatedAt); err == nil {
			t.Items = []TabehodaiItem{}
			out = append(out, t)
		}
	}
	writeJSON(w, http.StatusOK, out)
}
