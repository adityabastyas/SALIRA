package handlers

import (
	"fmt"
	"net/http"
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
	ProductID   int64  `json:"product_id"`
	Name        string `json:"name"`
	Price       int    `json:"price"`
	Qty         int    `json:"qty"`
	Subtotal    int    `json:"subtotal"`
	TaxRateType string `json:"tax_rate_type"`
	TaxPercent  int    `json:"tax_percent"`
}

type TabehodaiSale struct {
	ID             int64           `json:"id"`
	Code           string          `json:"code"`
	People         int             `json:"people"`
	PricePerPerson int             `json:"price_per_person"`
	Items          []TabehodaiItem `json:"items"`
	ExtrasSubtotal int             `json:"extras_subtotal"`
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
func (s *Server) existingTabehodai(idemKey string) (TabehodaiSale, bool) {
	var ex TabehodaiSale
	var breakdownRaw string
	var included, enabled int
	err := s.DB.QueryRow(`SELECT id, code, people, price_per_person, subtotal, extras_subtotal, tax_amount, tax_percent, tax_enabled, tax_included, tax_breakdown_json, total, amount_paid, change_amount, started_at, ends_at, created_at FROM tabehodai_sales WHERE idempotency_key = ?`, idemKey).
		Scan(&ex.ID, &ex.Code, &ex.People, &ex.PricePerPerson, &ex.Subtotal, &ex.ExtrasSubtotal, &ex.TaxAmount, &ex.TaxPercent, &enabled, &included, &breakdownRaw, &ex.Total, &ex.AmountPaid, &ex.Change, &ex.StartedAt, &ex.EndsAt, &ex.CreatedAt)
	if err != nil {
		return ex, false
	}
	ex.TaxEnabled = enabled == 1
	ex.TaxIncluded = included == 1
	ex.TaxBreakdown = parseBreakdown(breakdownRaw)
	ex.Items = []TabehodaiItem{}
	rows, _ := s.DB.Query("SELECT product_id, name, price, qty, subtotal, tax_rate_type, tax_percent_snapshot FROM tabehodai_items WHERE sale_id = ? ORDER BY id", ex.ID)
	if rows != nil {
		for rows.Next() {
			var it TabehodaiItem
			var pid *int64
			if rows.Scan(&pid, &it.Name, &it.Price, &it.Qty, &it.Subtotal, &it.TaxRateType, &it.TaxPercent) == nil {
				if pid != nil {
					it.ProductID = *pid
				}
				ex.Items = append(ex.Items, it)
			}
		}
		rows.Close()
	}
	return ex, true
}

// POST /api/tabehodai — staf. Daftar + bayar di awal.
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
	if ex, ok := s.existingTabehodai(body.IdemKey); ok {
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

	cfg := s.taxConfig()
	// Barang tambahan: harga dan stok dari database, bukan dari kasir.
	items := []TabehodaiItem{}
	extras := 0
	type stockDec struct {
		id  int64
		qty int
	}
	decs := []stockDec{}
	for _, it := range body.Items {
		if it.Qty < 1 || it.Qty > 999 {
			writeError(w, http.StatusBadRequest, "jumlah barang tambahan tidak valid")
			return
		}
		var name, rateType string
		var p, stock, active int
		err := s.DB.QueryRow("SELECT name, price, stock, is_active, tax_rate_type FROM shop_products WHERE id = ?", it.ProductID).
			Scan(&name, &p, &stock, &active, &rateType)
		if err != nil || active != 1 {
			writeError(w, http.StatusBadRequest, "produk toko tidak ditemukan")
			return
		}
		if stock >= 0 && stock < it.Qty {
			writeError(w, http.StatusBadRequest, "stok "+name+" tidak cukup")
			return
		}
		items = append(items, TabehodaiItem{ProductID: it.ProductID, Name: name, Price: p, Qty: it.Qty, Subtotal: p * it.Qty, TaxRateType: rateType, TaxPercent: cfg.percentFor(rateType)})
		extras += p * it.Qty
		if stock >= 0 {
			decs = append(decs, stockDec{it.ProductID, it.Qty})
		}
	}
	// Tabehodai sendiri TANPA pajak dua mode (keputusan lama):
	// harga per orang tidak masuk kelompok pajak. Extras toko
	// kena tarifnya masing-masing per kelompok.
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
	for _, d := range decs {
		if _, err := s.DB.Exec("UPDATE shop_products SET stock = stock - ? WHERE id = ? AND stock >= ?", d.qty, d.id, d.qty); err != nil {
			writeError(w, http.StatusInternalServerError, "gagal mengurangi stok")
			return
		}
	}
	now := time.Now()
	started := now.Format(time.RFC3339)
	ends := now.Add(tabehodaiMinutes * time.Minute).Format(time.RFC3339)
	// Kode dari id terbesar, bukan jumlah baris: sesudah history
	// dihapus, jumlah baris turun dan kode bisa bentrok.
	var maxID int64
	_ = s.DB.QueryRow("SELECT COALESCE(MAX(id), 0) FROM tabehodai_sales").Scan(&maxID)
	code := fmt.Sprintf("SLR-H-%03d", maxID+1)
	res, err := s.DB.Exec(
		`INSERT INTO tabehodai_sales(code, people, price_per_person, total, amount_paid, change_amount, cashier_id, started_at, ends_at, created_at, idempotency_key, subtotal, extras_subtotal, tax_amount, tax_percent, tax_enabled, tax_included, tax_breakdown_json)
		 VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		code, body.People, price, total, body.AmountPaid, body.AmountPaid-total,
		currentUser(r).ID, started, ends, nowStr(), nullStr(body.IdemKey),
		subtotal, extras, taxAmount, taxPercent, boolInt(cfg.Enabled), boolInt(taxIncluded), breakdownJSON(groups))
	if err != nil {
		if isUniqueErr(err) {
			// Request bersamaan dengan kunci yang sama sudah
			// tercatat: kembalikan stok yang barusan dikurangi
			// di request ini, lalu kembalikan sale yang ada.
			for _, d := range decs {
				_, _ = s.DB.Exec("UPDATE shop_products SET stock = stock + ? WHERE id = ? AND stock >= 0", d.qty, d.id)
			}
			if ex, ok := s.existingTabehodai(body.IdemKey); ok {
				writeJSON(w, http.StatusCreated, ex)
				return
			}
		}
		writeError(w, http.StatusInternalServerError, "gagal menyimpan tabehodai")
		return
	}
	id, _ := res.LastInsertId()
	for _, it := range items {
		_, _ = s.DB.Exec(`INSERT INTO tabehodai_items(sale_id, product_id, name, price, qty, subtotal, tax_rate_type, tax_percent_snapshot) VALUES(?, ?, ?, ?, ?, ?, ?, ?)`,
			id, it.ProductID, it.Name, it.Price, it.Qty, it.Subtotal, it.TaxRateType, it.TaxPercent)
	}
	// Harga terakhir jadi bawaan berikutnya.
	_ = db.SetSetting(s.DB, "tabehodai_price", strconv.Itoa(price))
	sale := TabehodaiSale{ID: id, Code: code, People: body.People, PricePerPerson: price,
		Items: items, ExtrasSubtotal: extras, Subtotal: subtotal, TaxAmount: taxAmount, TaxPercent: taxPercent, TaxIncluded: taxIncluded, TaxEnabled: cfg.Enabled, TaxBreakdown: groups,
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
