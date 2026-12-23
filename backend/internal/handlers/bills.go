package handlers

import (
	"database/sql"
	"fmt"
	"net/http"
	"salira-backend/internal/db"
	"strings"
	"time"
)

// Bill adalah tagihan satu meja: gabungan semua order yang belum dibayar
// di meja itu. Inilah yang dibuka kasir lewat scan barcode struk, atau
// secara manual lewat daftar tagihan / nomor meja kalau kertasnya hilang.
type Bill struct {
	TableID      int64         `json:"table_id"`
	TableNumber  int           `json:"table_number"`
	BillCode     string        `json:"bill_code"` // kode order terbaru yang belum lunas
	Orders       []*Order      `json:"orders"`
	Subtotal     int           `json:"subtotal"`
	TaxPercent   int           `json:"tax_percent"`
	TaxEnabled   bool          `json:"tax_enabled"`
	TaxLabel     string        `json:"tax_label"`
	TaxAmount    int           `json:"tax_amount"`
	TaxIncluded  bool          `json:"tax_included"`
	TaxBreakdown []db.TaxGroup `json:"tax_breakdown"`
	Total        int           `json:"total"`
	Finished     bool          `json:"finished"` // true = meja sudah Selesai, terkunci sampai lunas/dibuka kunci
}

// computeBill menghitung tagihan meja dari order yang belum lunas.
// Pajak memakai SNAPSHOT saat checkout tiap order (persen, mode,
// rincian tersimpan), bukan pengaturan Admin saat bayar: mengubah
// pajak di tengah tamu makan tidak mengubah total yang sudah
// dilihat pelanggan. Total tagihan = jumlah total order.
func (s *Server) computeBill(tableID int64) (*Bill, error) {
	return s.computeBillQ(s.DB, tableID)
}

func (s *Server) computeBillQ(q queryer, tableID int64) (*Bill, error) {
	var tableNumber, finished int
	if err := q.QueryRow("SELECT number, finished FROM tables WHERE id = ?", tableID).Scan(&tableNumber, &finished); err != nil {
		return nil, err
	}
	rows, err := q.Query(
		"SELECT id FROM orders WHERE table_id = ? AND status IN ('baru','dimasak','siap') ORDER BY created_at ASC, id ASC", tableID)
	if err != nil {
		return nil, err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	bill := &Bill{TableID: tableID, TableNumber: tableNumber, Orders: []*Order{}, Finished: finished == 1, TaxLabel: "Pajak konsumsi"}
	merged := map[string]*db.TaxGroup{}
	order := []string{}
	allIncluded := true
	anyTax := false
	for _, id := range ids {
		o, err := s.getOrderQ(q, id)
		if err != nil {
			continue
		}
		bill.Orders = append(bill.Orders, o)
		bill.Subtotal += o.Subtotal
		bill.TaxAmount += o.TaxAmount
		bill.Total += o.Total
		bill.BillCode = o.BillCode
		bill.TaxPercent = o.TaxPercent
		if o.TaxEnabled {
			bill.TaxEnabled = true
			anyTax = true
			if !o.TaxIncluded {
				allIncluded = false
			}
		}
		for _, g := range o.TaxBreakdown {
			if g.Subtotal == 0 {
				continue
			}
			// Rincian lama tanpa penanda mode: pakai mode order-nya.
			if !g.TaxIncluded && o.TaxIncluded {
				g.TaxIncluded = true
			}
			key := g.RateType + "/" + fmt.Sprint(g.Percent) + "/" + fmt.Sprint(g.TaxIncluded)
			if _, ok := merged[key]; !ok {
				gg := db.TaxGroup{RateType: g.RateType, Percent: g.Percent, TaxIncluded: g.TaxIncluded}
				merged[key] = &gg
				order = append(order, key)
			}
			merged[key].Subtotal += g.Subtotal
			merged[key].TaxAmount += g.TaxAmount
		}
	}
	if len(bill.Orders) == 0 {
		return nil, sql.ErrNoRows
	}
	bill.TaxIncluded = anyTax && allIncluded
	bill.TaxBreakdown = []db.TaxGroup{}
	for _, want := range []string{"standard", "reduced"} {
		for _, key := range order {
			if merged[key].RateType == want {
				bill.TaxBreakdown = append(bill.TaxBreakdown, *merged[key])
			}
		}
	}
	return bill, nil
}

// GET /api/bills — kasir/admin. Daftar tagihan belum lunas per meja.
func (s *Server) ListBills(w http.ResponseWriter, r *http.Request) {
	rows, err := s.DB.Query(
		`SELECT DISTINCT table_id FROM orders WHERE status IN ('baru','dimasak','siap') ORDER BY table_id`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "gagal membaca tagihan")
		return
	}
	var tableIDs []int64
	for rows.Next() {
		var tableID int64
		if err := rows.Scan(&tableID); err == nil {
			tableIDs = append(tableIDs, tableID)
		}
	}
	rows.Close()
	bills := []*Bill{}
	for _, tableID := range tableIDs {
		if b, err := s.computeBill(tableID); err == nil {
			bills = append(bills, b)
		}
	}
	writeJSON(w, http.StatusOK, bills)
}

// GET /api/bills/{bill_code} — kasir/admin. Buka tagihan lewat kode di struk.
func (s *Server) GetBillByCode(w http.ResponseWriter, r *http.Request) {
	code := r.PathValue("bill_code")
	var tableID int64
	err := s.DB.QueryRow("SELECT table_id FROM orders WHERE bill_code = ? AND status IN ('baru','dimasak','siap')", code).Scan(&tableID)
	if err == sql.ErrNoRows {
		writeError(w, http.StatusNotFound, "kode tagihan tidak ditemukan")
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, "gagal membaca tagihan")
		return
	}
	bill, err := s.computeBill(tableID)
	if err == sql.ErrNoRows {
		writeError(w, http.StatusNotFound, "tagihan sudah lunas, dibatalkan, atau tidak ada tagihan belum dibayar di meja ini")
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, "gagal membaca tagihan")
		return
	}
	writeJSON(w, http.StatusOK, bill)
}

// GET /api/tables/{id}/bill — kasir/admin. Bayar manual tanpa kertas:
// kasir cukup pilih meja, tagihan meja itu langsung terbuka.
func (s *Server) GetTableBill(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "id meja tidak valid")
		return
	}
	bill, err := s.computeBill(id)
	if err == sql.ErrNoRows {
		writeError(w, http.StatusNotFound, "tidak ada tagihan belum dibayar di meja ini")
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, "gagal membaca tagihan")
		return
	}
	writeJSON(w, http.StatusOK, bill)
}

// PayBill membayar SELURUH tagihan satu meja sekaligus.
// Dipakai oleh POST /api/bills/{bill_code}/pay dan POST /api/orders/{id}/pay.
func (s *Server) PayBill(w http.ResponseWriter, r *http.Request, tableID int64) {
	var body struct {
		AmountPaid    int    `json:"amount_paid"`
		Method        string `json:"method"`
		TaxPercent    *int   `json:"tax_percent"`
		TaxEnabled    *bool  `json:"tax_enabled"`
		TaxNote       string `json:"tax_note"`
		ExpectedTotal *int   `json:"expected_total"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	method := body.Method
	if method == "" {
		method = "tunai"
	}
	if method != "tunai" {
		writeError(w, http.StatusBadRequest, "saat ini hanya pembayaran tunai yang didukung")
		return
	}

	// expected_total wajib: tab lama tanpa field ini ditolak,
	// supaya kasir tidak membayar total yang tidak ia lihat.
	if body.ExpectedTotal == nil {
		writeError(w, http.StatusBadRequest, idemKeyRequiredMsg)
		return
	}
	// Atomik: tagihan dihitung DI DALAM transaksi pembayaran.
	// Order yang masuk bersamaan tidak bisa lolos dari tagihan
	// lalu ikut terhapus status mejanya.
	tx, err := s.DB.Begin()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "gagal memulai transaksi")
		return
	}
	defer tx.Rollback()
	bill, err := s.computeBillQ(tx, tableID)
	if err == sql.ErrNoRows {
		writeError(w, http.StatusNotFound, "tidak ada tagihan belum dibayar di meja ini")
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, "gagal membaca tagihan")
		return
	}

	// Pajak dari snapshot checkout order. Override kasir di body
	// (tax_percent/tax_enabled dari tab lama) DIABAIKAN.
	_ = body.TaxPercent
	_ = body.TaxEnabled
	taxEnabled, taxPercent := bill.TaxEnabled, bill.TaxPercent
	taxAmount, total := bill.TaxAmount, bill.Total
	if *body.ExpectedTotal != total {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "tagihan berubah sejak dibuka, periksa lagi totalnya", "total": total})
		return
	}

	if body.AmountPaid < total {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"error":     "uang kurang",
			"total":     total,
			"shortfall": total - body.AmountPaid,
		})
		return
	}
	change := body.AmountPaid - total
	taxNote := body.TaxNote

	// Satu baris payment untuk tagihan ini (order_id = order terbaru).
	latestOrderID := bill.Orders[len(bill.Orders)-1].ID
	now := nowStr()
	res, err := tx.Exec(
		`INSERT INTO payments(order_id, method, subtotal, tax_amount, total, amount_paid, change_amount, cashier_id, tax_percent_used, tax_note, created_at, tax_breakdown_json, tax_included)
		 VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		latestOrderID, method, bill.Subtotal, taxAmount, total, body.AmountPaid, change,
		currentUser(r).ID, taxPercent, taxNote, now, breakdownJSON(bill.TaxBreakdown), boolInt(bill.TaxIncluded))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "gagal menyimpan pembayaran")
		return
	}
	paymentID, _ := res.LastInsertId()

	// Semua order di meja itu jadi lunas, meja kembali kosong untuk pelanggan baru.
	for _, o := range bill.Orders {
		res, err := tx.Exec("UPDATE orders SET status = 'lunas', paid_at = ? WHERE id = ? AND status IN ('baru','dimasak','siap')", now, o.ID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "gagal menyimpan pembayaran")
			return
		}
		if n, _ := res.RowsAffected(); n == 0 {
			writeError(w, http.StatusConflict, "tagihan berubah, muat ulang lalu coba lagi")
			return
		}
	}
	if _, err := tx.Exec("UPDATE tables SET status = 'kosong', finished = 0 WHERE id = ?", tableID); err != nil {
		writeError(w, http.StatusInternalServerError, "gagal menyimpan pembayaran")
		return
	}
	if err := tx.Commit(); err != nil {
		writeError(w, http.StatusInternalServerError, "gagal menyimpan pembayaran")
		return
	}

	payload := map[string]any{
		"payment_id": paymentID, "table_id": tableID, "table_number": bill.TableNumber,
		"bill_code": bill.BillCode, "subtotal": bill.Subtotal, "tax_amount": taxAmount,
		"total": total, "amount_paid": body.AmountPaid, "change": change,
		"tax_percent": taxPercent, "tax_enabled": taxEnabled, "tax_included": bill.TaxIncluded, "tax_breakdown": bill.TaxBreakdown, "tax_note": taxNote,
	}
	s.Broker.Publish("order_paid", payload)
	s.Broker.Publish("table_cleared", map[string]any{"table_id": tableID, "table_number": bill.TableNumber})
	writeJSON(w, http.StatusOK, payload)
}

// PayByBillCode: POST /api/bills/{bill_code}/pay
func (s *Server) PayByBillCode(w http.ResponseWriter, r *http.Request) {
	code := r.PathValue("bill_code")
	var tableID int64
	if err := s.DB.QueryRow("SELECT table_id FROM orders WHERE bill_code = ? AND status IN ('baru','dimasak','siap')", code).Scan(&tableID); err == sql.ErrNoRows {
		writeError(w, http.StatusNotFound, "kode tagihan tidak ditemukan")
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, "gagal membaca tagihan")
		return
	}
	s.PayBill(w, r, tableID)
}

// PayByOrder: POST /api/orders/{id}/pay — membayar tagihan meja dari order itu.
func (s *Server) PayByOrder(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "id pesanan tidak valid")
		return
	}
	var tableID int64
	var status string
	if err := s.DB.QueryRow("SELECT table_id, status FROM orders WHERE id = ?", id).Scan(&tableID, &status); err == sql.ErrNoRows {
		writeError(w, http.StatusNotFound, "pesanan tidak ditemukan")
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, "gagal membaca pesanan")
		return
	}
	// Hanya order yang sendirinya belum lunas yang boleh memicu
	// pembayaran: request basi dari order lama yang sudah lunas
	// tidak boleh melunasi tagihan tamu berikutnya di meja itu.
	if status != "baru" && status != "dimasak" && status != "siap" {
		writeError(w, http.StatusConflict, "pesanan ini sudah lunas atau dibatalkan")
		return
	}
	s.PayBill(w, r, tableID)
}

// --- History ---

type HistoryRow struct {
	PaymentID    int64         `json:"payment_id"`
	BillCode     string        `json:"bill_code"`
	TableNumber  int           `json:"table_number"`
	Subtotal     int           `json:"subtotal"`
	TaxAmount    int           `json:"tax_amount"`
	TaxPercent   int           `json:"tax_percent"`
	TaxIncluded  bool          `json:"tax_included"`
	TaxEnabled   bool          `json:"tax_enabled"`
	TaxBreakdown []db.TaxGroup `json:"tax_breakdown"`
	Total        int           `json:"total"`
	AmountPaid   int           `json:"amount_paid"`
	ChangeAmount int           `json:"change_amount"`
	Method       string        `json:"method"`
	Cashier      string        `json:"cashier"`
	TaxNote      string        `json:"tax_note"`
	CreatedAt    string        `json:"created_at"`
	Source       string        `json:"source"` // restoran | toko
}

// GET /api/history?table=&from=&to= — kasir/admin.
// table = nomor meja, from/to = tanggal YYYY-MM-DD. History tetap ada
// walau struk kertasnya hilang, dan dipakai untuk bayar manual juga.
func (s *Server) History(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	// Penjualan toko digabung dengan label source=toko supaya pemilik
	// bisa membedakannya di history/rekap. payment_id toko negatif
	// (-id penjualan) supaya tidak bentrok dengan payments restoran;
	// hapus history hanya berlaku untuk baris restoran.
	restWhere := " WHERE 1=1"
	shopWhere := " WHERE 1=1"
	args := []any{}
	shopArgs := []any{}
	if q.Get("table") != "" {
		restWhere += " AND t.number = ?"
		args = append(args, q.Get("table"))
		shopWhere += " AND 1=0" // filter meja hanya restoran
	}
	if q.Get("from") != "" {
		if _, err := time.Parse("2006-01-02", q.Get("from")); err == nil {
			restWhere += " AND substr(datetime(p.created_at, '+9 hours'), 1, 10) >= ?"
			args = append(args, q.Get("from"))
			shopWhere += " AND substr(datetime(s.created_at, '+9 hours'), 1, 10) >= ?"
			shopArgs = append(shopArgs, q.Get("from"))
		}
	}
	if q.Get("to") != "" {
		if _, err := time.Parse("2006-01-02", q.Get("to")); err == nil {
			restWhere += " AND substr(datetime(p.created_at, '+9 hours'), 1, 10) <= ?"
			args = append(args, q.Get("to"))
			shopWhere += " AND substr(datetime(s.created_at, '+9 hours'), 1, 10) <= ?"
			shopArgs = append(shopArgs, q.Get("to"))
		}
	}
	shopWhereH := strings.ReplaceAll(shopWhere, "s.created_at", "h.created_at")
	query := `SELECT * FROM (
		SELECT p.id AS pid, o.bill_code AS code, t.number AS tbl, p.subtotal, p.tax_amount,
			p.tax_percent_used, p.total, p.amount_paid, p.change_amount, p.method,
			p.tax_breakdown_json, p.tax_included, 1, u.username, p.tax_note, p.created_at, 'restoran' AS source
		FROM payments p
		JOIN orders o ON o.id = p.order_id
		JOIN tables t ON t.id = o.table_id
		LEFT JOIN users u ON u.id = p.cashier_id` + restWhere + `
		UNION ALL
		SELECT -s.id, s.code, 0, s.subtotal, s.tax_amount, s.tax_percent, s.total,
			s.amount_paid, s.change_amount, 'tunai', s.tax_breakdown_json, s.tax_included, s.tax_enabled, u.username, '', s.created_at, 'toko'
		FROM shop_sales s
		LEFT JOIN users u ON u.id = s.cashier_id` + shopWhere + `
		UNION ALL
		SELECT -1000000 - h.id, h.code, 0, h.subtotal, h.tax_amount, h.tax_percent, h.total,
			h.amount_paid, h.change_amount, 'tunai', h.tax_breakdown_json, h.tax_included, h.tax_enabled, u.username, '', h.created_at, 'tabehodai'
		FROM tabehodai_sales h
		LEFT JOIN users u ON u.id = h.cashier_id` + shopWhereH + `
	)`
	args = append(args, shopArgs...)
	args = append(args, shopArgs...)
	// Batas sederhana supaya history tidak mengirim ribuan baris sekaligus.
	limit := queryInt(r, "limit", 100)
	if limit < 1 || limit > 500 {
		limit = 100
	}
	query += " ORDER BY created_at DESC LIMIT ?"
	args = append(args, limit)

	rows, err := s.DB.Query(query, args...)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "gagal membaca history")
		return
	}
	defer rows.Close()
	out := []HistoryRow{}
	for rows.Next() {
		var h HistoryRow
		var cashier sql.NullString
		var breakdownRaw string
		var taxIncludedInt, taxEnabledInt int
		if err := rows.Scan(&h.PaymentID, &h.BillCode, &h.TableNumber, &h.Subtotal, &h.TaxAmount,
			&h.TaxPercent, &h.Total, &h.AmountPaid, &h.ChangeAmount, &h.Method, &breakdownRaw, &taxIncludedInt, &taxEnabledInt, &cashier, &h.TaxNote, &h.CreatedAt, &h.Source); err != nil {
			continue
		}
		h.Cashier = cashier.String
		h.TaxIncluded = taxIncludedInt == 1 || (h.TaxAmount > 0 && h.Total == h.Subtotal)
		h.TaxEnabled = taxEnabledInt == 1 && h.TaxAmount > 0
		h.TaxBreakdown = parseBreakdown(breakdownRaw)
		if len(h.TaxBreakdown) == 0 && h.Subtotal > 0 && h.TaxAmount > 0 {
			h.TaxBreakdown = []db.TaxGroup{{RateType: "standard", Percent: h.TaxPercent, Subtotal: h.Subtotal, TaxAmount: h.TaxAmount}}
		}
		out = append(out, h)
	}
	writeJSON(w, http.StatusOK, out)
}

// DELETE /api/history/{id} — admin saja. Menghapus SATU catatan
// pembayaran (per item). Pesanannya tetap tersimpan sebagai lunas —
// yang hilang hanya baris history pembayarannya — sesuai keputusan
// Batch C, supaya stok dan data meja tidak ikut rusak.
func (s *Server) DeleteHistoryItem(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "id history tidak valid")
		return
	}
	// payment_id negatif = penjualan toko (-id) atau tabehodai
	// (-1000000-id), sesuai query History. Hapus dari tabel asalnya.
	query := "DELETE FROM payments WHERE id = ?"
	target := id
	if id <= -1000000 {
		if _, err := s.DB.Exec("DELETE FROM tabehodai_items WHERE sale_id = ?", -1000000-id); err != nil {
			writeError(w, http.StatusInternalServerError, "gagal menghapus history")
			return
		}
		query = "DELETE FROM tabehodai_sales WHERE id = ?"
		target = -1000000 - id
	} else if id < 0 {
		query = "DELETE FROM shop_sale_items WHERE sale_id = ?"
		if _, err := s.DB.Exec(query, -id); err != nil {
			writeError(w, http.StatusInternalServerError, "gagal menghapus history")
			return
		}
		query = "DELETE FROM shop_sales WHERE id = ?"
		target = -id
	}
	res, err := s.DB.Exec(query, target)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "gagal menghapus history")
		return
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		writeError(w, http.StatusNotFound, "history tidak ditemukan")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": n})
}

// DELETE /api/history — admin saja. Body WAJIB {ids:[payment_id...]}
// berisi tepat baris yang tampil dan dikonfirmasi admin (maks 500).
// Backend menghapus tepat ID itu dalam satu transaksi, tidak lebih:
// filter rentang lama bisa menghapus baris di luar 500 yang tampil.
// payment_id negatif = toko (-id) / tabehodai (-1000000-id).
func (s *Server) DeleteHistoryRange(w http.ResponseWriter, r *http.Request) {
	var body struct {
		IDs []int64 `json:"ids"`
	}
	if err := decodeJSON(r, &body); err != nil || len(body.IDs) == 0 {
		writeError(w, http.StatusBadRequest, "halaman ini versi lama, refresh halaman dulu lalu ulangi hapus history")
		return
	}
	if len(body.IDs) > 500 {
		writeError(w, http.StatusBadRequest, "hapus history maksimal 500 baris sekali konfirmasi")
		return
	}
	seen := map[int64]bool{}
	ids := []int64{}
	for _, id := range body.IDs {
		if id == 0 {
			writeError(w, http.StatusBadRequest, "id history tidak valid")
			return
		}
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	tx, err := s.DB.Begin()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "gagal memulai transaksi")
		return
	}
	defer tx.Rollback()
	var deleted int64
	var total int
	for _, id := range ids {
		var rowTotal int
		var err error
		switch {
		case id <= -1000000:
			saleID := -1000000 - id
			err = tx.QueryRow("SELECT total FROM tabehodai_sales WHERE id = ?", saleID).Scan(&rowTotal)
			if err == nil {
				if _, err = tx.Exec("DELETE FROM tabehodai_items WHERE sale_id = ?", saleID); err == nil {
					var res sql.Result
					res, err = tx.Exec("DELETE FROM tabehodai_sales WHERE id = ?", saleID)
					if err == nil {
						n, _ := res.RowsAffected()
						deleted += n
						if n > 0 {
							total += rowTotal
						}
					}
				}
			}
		case id < 0:
			saleID := -id
			err = tx.QueryRow("SELECT total FROM shop_sales WHERE id = ?", saleID).Scan(&rowTotal)
			if err == nil {
				if _, err = tx.Exec("DELETE FROM shop_sale_items WHERE sale_id = ?", saleID); err == nil {
					var res sql.Result
					res, err = tx.Exec("DELETE FROM shop_sales WHERE id = ?", saleID)
					if err == nil {
						n, _ := res.RowsAffected()
						deleted += n
						if n > 0 {
							total += rowTotal
						}
					}
				}
			}
		default:
			err = tx.QueryRow("SELECT total FROM payments WHERE id = ?", id).Scan(&rowTotal)
			if err == nil {
				var res sql.Result
				res, err = tx.Exec("DELETE FROM payments WHERE id = ?", id)
				if err == nil {
					n, _ := res.RowsAffected()
					deleted += n
					if n > 0 {
						total += rowTotal
					}
				}
			}
		}
		if err != nil && err != sql.ErrNoRows {
			writeError(w, http.StatusInternalServerError, "gagal menghapus history")
			return
		}
	}
	if err := tx.Commit(); err != nil {
		writeError(w, http.StatusInternalServerError, "gagal menghapus history")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": deleted, "total": total})
}

// GET /api/history/{id}/detail — staf. Isi pesanan satu baris
// history: restoran, toko, atau tabehodai.
func (s *Server) HistoryDetail(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "id history tidak valid")
		return
	}
	type item struct {
		Name        string `json:"name"`
		Qty         int    `json:"qty"`
		Price       int    `json:"price"`
		Subtotal    int    `json:"subtotal"`
		Note        string `json:"note"`
		TaxRateType string `json:"tax_rate_type"`
		TaxPercent  int    `json:"tax_percent"`
	}
	items := []item{}
	var rows interface{ Close() error }
	_ = rows
	if id <= -1000000 {
		saleID := -1000000 - id
		var people, price int
		if err := s.DB.QueryRow("SELECT people, price_per_person FROM tabehodai_sales WHERE id = ?", saleID).Scan(&people, &price); err != nil {
			writeError(w, http.StatusNotFound, "history tidak ditemukan")
			return
		}
		items = append(items, item{Name: "Tabehodai 90 menit", Qty: people, Price: price, Subtotal: people * price, TaxRateType: "standard"})
		rs, err := s.DB.Query("SELECT name, qty, price, subtotal, tax_rate_type, tax_percent_snapshot FROM tabehodai_items WHERE sale_id = ? ORDER BY id", saleID)
		if err == nil {
			defer rs.Close()
			for rs.Next() {
				var it item
				if rs.Scan(&it.Name, &it.Qty, &it.Price, &it.Subtotal, &it.TaxRateType, &it.TaxPercent) == nil {
					items = append(items, it)
				}
			}
		}
	} else if id < 0 {
		rs, err := s.DB.Query("SELECT name_snapshot, qty, price_snapshot, subtotal, tax_rate_type, tax_percent_snapshot FROM shop_sale_items WHERE sale_id = ? ORDER BY id", -id)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "gagal membaca detail")
			return
		}
		defer rs.Close()
		for rs.Next() {
			var it item
			if rs.Scan(&it.Name, &it.Qty, &it.Price, &it.Subtotal, &it.TaxRateType, &it.TaxPercent) == nil {
				items = append(items, it)
			}
		}
		if len(items) == 0 {
			writeError(w, http.StatusNotFound, "history tidak ditemukan")
			return
		}
	} else {
		rs, err := s.DB.Query(
			`SELECT oi.name_snapshot, oi.qty, oi.price_snapshot, oi.subtotal, oi.note, oi.tax_rate_type, oi.tax_percent_snapshot
			 FROM payments p
			 JOIN orders latest ON latest.id = p.order_id
			 JOIN orders o ON o.table_id = latest.table_id AND o.paid_at = p.created_at
			 JOIN order_items oi ON oi.order_id = o.id
			 WHERE p.id = ? ORDER BY o.id, oi.id`, id)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "gagal membaca detail")
			return
		}
		defer rs.Close()
		for rs.Next() {
			var it item
			if rs.Scan(&it.Name, &it.Qty, &it.Price, &it.Subtotal, &it.Note, &it.TaxRateType, &it.TaxPercent) == nil {
				items = append(items, it)
			}
		}
		if len(items) == 0 {
			writeError(w, http.StatusNotFound, "history tidak ditemukan")
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"payment_id": id, "items": items})
}
