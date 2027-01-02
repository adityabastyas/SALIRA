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
	TableID             int64            `json:"table_id"`
	TableNumber         int              `json:"table_number"`
	BillCode            string           `json:"bill_code"` // kode kunjungan meja (satu kode sampai lunas/batal semua)
	Orders              []*Order         `json:"orders"`
	ShopItems           []BillShopItem   `json:"shop_items"`  // barang toko aktif sesi ini (removed ada di corrections/History)
	Corrections         []BillCorrection `json:"corrections"` // audit Edit Tagihan sesi ini
	Subtotal            int              `json:"subtotal"`    // efektif sesudah promo
	SubtotalBeforePromo int              `json:"subtotal_before_promo"`
	PromoDiscount       int              `json:"promo_discount"`
	PromoLines          []PromoLine      `json:"promo_lines"`
	TaxPercent          int              `json:"tax_percent"`
	TaxEnabled          bool             `json:"tax_enabled"`
	TaxLabel            string           `json:"tax_label"`
	TaxAmount           int              `json:"tax_amount"`
	TaxIncluded         bool             `json:"tax_included"`
	TaxBreakdown        []db.TaxGroup    `json:"tax_breakdown"`
	Total               int              `json:"total"`
	Finished            bool             `json:"finished"` // true = meja sudah Selesai, terkunci sampai lunas/dibuka kunci
}

// computeBill menghitung tagihan meja dari order yang belum lunas
// ditambah barang toko aktif yang digabung ke tagihan itu.
// Pajak memakai SNAPSHOT saat checkout tiap order (persen, mode,
// rincian tersimpan), bukan pengaturan Admin saat bayar: mengubah
// pajak di tengah tamu makan tidak mengubah total yang sudah
// dilihat pelanggan. Item voided tidak dihitung (total order sudah
// dihitung ulang saat koreksi). Barang toko memakai snapshot pajak
// saat ditambah ke tagihan; pajaknya dihitung per kelompok
// tarif/persen/mode lalu rincian gabungan (standar+ringan, mode
// included maupun excluded) digabung dengan rincian order.
// Barang toko 'removed' tidak dikirim di shop_items (supaya tidak
// ikut subtotal/struk kasir); auditnya ada di corrections dan
// HistoryDetail. Koreksi tetap dikirim lengkap.
func (s *Server) computeBill(tableID int64) (*Bill, error) {
	return s.computeBillQ(s.DB, tableID)
}

func (s *Server) computeBillQ(q queryer, tableID int64) (*Bill, error) {
	var tableNumber, finished int
	var session sql.NullString
	if err := q.QueryRow("SELECT number, finished, bill_session_id FROM tables WHERE id = ?", tableID).
		Scan(&tableNumber, &finished, &session); err != nil {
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
	bill := &Bill{
		TableID: tableID, TableNumber: tableNumber, Orders: []*Order{},
		ShopItems: []BillShopItem{}, Corrections: []BillCorrection{}, PromoLines: []PromoLine{},
		Finished: finished == 1, TaxLabel: "Pajak konsumsi",
	}
	if session.String != "" {
		bill.ShopItems = loadBillShopItemsQ(q,
			" WHERE b.table_id = ? AND b.bill_session_id = ? AND b.status = 'active'",
			tableID, session.String)
		bill.Corrections = loadBillCorrectionsQ(q,
			" WHERE table_id = ? AND bill_session_id = ?", tableID, session.String)
	}
	merged := map[string]*db.TaxGroup{}
	order := []string{}
	mergeGroup := func(g db.TaxGroup) {
		if g.Subtotal == 0 {
			return
		}
		if g.RateType != "reduced" {
			g.RateType = "standard"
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
		if bill.BillCode == "" {
			bill.BillCode = o.BillCode
		}
		bill.TaxPercent = o.TaxPercent
		if o.TaxEnabled {
			bill.TaxEnabled = true
			anyTax = true
			if !o.TaxIncluded {
				allIncluded = false
			}
		}
		for _, g := range o.TaxBreakdown {
			// Rincian lama tanpa penanda mode: pakai mode order-nya.
			if !g.TaxIncluded && o.TaxIncluded {
				g.TaxIncluded = true
			}
			mergeGroup(g)
		}
	}

	// Barang toko aktif: kelompokkan per tarif/persen/mode/enabled,
	// pembulatan pajak sekali per kelompok (round mode excluded,
	// floor mode included), lalu gabung ke rincian tagihan.
	type shopGroupKey struct {
		rateType string
		percent  int
		enabled  bool
		included bool
	}
	shopGroups := map[shopGroupKey]int{}
	shopGroupOrder := []shopGroupKey{}
	activeShopItems := 0
	// Promo dihitung atas TOTAL qty produk yang sama di tagihan ini,
	// bukan per baris tambah: tambah 2 lalu 1 tetap dapat paket 3.
	// Produk berbeda tidak pernah digabung untuk promo. Snapshot
	// harga/promo/pajak yang berbeda diperlakukan kelompok sendiri.
	type promoKey struct {
		productID   int64
		price       int
		enabled     bool
		promoQty    int
		promoPrice  int
		rateType    string
		percent     int
		taxEnabled  bool
		taxIncluded bool
	}
	promoQtyByKey := map[promoKey]int{}
	promoNameByKey := map[promoKey]string{}
	promoOrder := []promoKey{}
	for _, it := range bill.ShopItems {
		if it.Status != "active" {
			continue
		}
		activeShopItems++
		pk := promoKey{it.ProductID, it.Price, it.PromoEnabled, it.PromoQty, it.PromoPrice,
			it.TaxRateType, it.TaxPercent, it.TaxEnabled, it.TaxIncluded}
		if _, ok := promoQtyByKey[pk]; !ok {
			promoOrder = append(promoOrder, pk)
			promoNameByKey[pk] = it.Name
		}
		promoQtyByKey[pk] += it.Qty
	}
	for _, pk := range promoOrder {
		qty := promoQtyByKey[pk]
		line := promoLine(pk.productID, promoNameByKey[pk], qty, pk.price, pk.enabled, pk.promoQty, pk.promoPrice)
		if line.Discount > 0 {
			bill.PromoLines = append(bill.PromoLines, line)
			bill.PromoDiscount += line.Discount
		}
		key := shopGroupKey{pk.rateType, pk.percent, pk.taxEnabled, pk.taxIncluded}
		if _, ok := shopGroups[key]; !ok {
			shopGroupOrder = append(shopGroupOrder, key)
		}
		shopGroups[key] += line.Effective
	}
	for _, key := range shopGroupOrder {
		subtotal := shopGroups[key]
		taxAmount, groupTotal := db.CalcTaxTotal(subtotal, key.percent, key.enabled, !key.included)
		bill.Subtotal += subtotal
		bill.TaxAmount += taxAmount
		bill.Total += groupTotal
		if key.enabled {
			bill.TaxEnabled = true
			anyTax = true
			if !key.included {
				allIncluded = false
			}
		}
		if key.rateType == "standard" && len(bill.Orders) == 0 {
			bill.TaxPercent = key.percent
		}
		mergeGroup(db.TaxGroup{
			RateType: key.rateType, Percent: key.percent,
			Subtotal: subtotal, TaxAmount: taxAmount, TaxIncluded: key.included,
		})
	}

	if len(bill.Orders) == 0 && activeShopItems == 0 {
		return nil, sql.ErrNoRows
	}
	bill.SubtotalBeforePromo = bill.Subtotal + bill.PromoDiscount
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
		`SELECT table_id FROM (
			SELECT table_id FROM orders WHERE status IN ('baru','dimasak','siap')
			UNION
			SELECT table_id FROM bill_shop_items WHERE status = 'active'
		) ORDER BY table_id`)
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

// paymentPayloadByKey mengembalikan jawaban pembayaran tersimpan
// untuk kunci anti-dobel ini (replay sesudah lunas tidak membayar
// dua kali dan tidak menendang laci lagi: duplicate=true).
// mismatch=true berarti kunci sama, payload beda.
func (s *Server) paymentPayloadByKey(key, hash string) (map[string]any, bool, bool) {
	var paymentID int64
	var storedHash string
	err := s.DB.QueryRow("SELECT id, idempotency_hash FROM payments WHERE idempotency_key = ?", key).
		Scan(&paymentID, &storedHash)
	if err != nil {
		return nil, false, false
	}
	if storedHash != "" && storedHash != hash {
		return nil, false, true
	}
	payload, err := s.paymentPayloadByID(paymentID, true)
	if err != nil {
		return nil, false, false
	}
	return payload, true, false
}

// paymentPayloadByID menyusun ulang jawaban pembayaran dari data
// tersimpan, termasuk shop_items dan corrections untuk struk.
func (s *Server) paymentPayloadByID(paymentID int64, duplicate bool) (map[string]any, error) {
	var tableID int64
	var tableNumber, subtotal, taxAmount, total, amountPaid, change int
	var taxPercent, taxEnabledInt, taxIncludedInt, promoDiscount int
	var billCode, taxNote, breakdownRaw, createdAt string
	err := s.DB.QueryRow(
		`SELECT o.table_id, t.number, o.bill_code, p.subtotal, p.tax_amount, p.total,
			p.amount_paid, p.change_amount, p.tax_percent_used, p.tax_enabled,
			p.tax_included, p.tax_note, p.tax_breakdown_json, p.created_at, p.promo_discount
		 FROM payments p
		 JOIN orders o ON o.id = p.order_id
		 JOIN tables t ON t.id = o.table_id
		 WHERE p.id = ?`, paymentID).
		Scan(&tableID, &tableNumber, &billCode, &subtotal, &taxAmount, &total,
			&amountPaid, &change, &taxPercent, &taxEnabledInt, &taxIncludedInt,
			&taxNote, &breakdownRaw, &createdAt, &promoDiscount)
	if err != nil {
		return nil, err
	}
	shopItems := loadBillShopItemsQ(s.DB, " WHERE b.payment_id = ? AND b.status = 'paid'", paymentID)
	promoLines := promoLinesFromBillShopItems(shopItems)
	corrections := loadBillCorrectionsQ(s.DB, " WHERE payment_id = ?", paymentID)
	orders := []*Order{}
	// Order lunas menunjuk payment-nya (orders.payment_id).
	// Pembayaran lama sebelum kolom itu ada memakai paid_at.
	collectIDs := func(query string, args ...any) []int64 {
		rows, err := s.DB.Query(query, args...)
		if err != nil {
			return nil
		}
		defer rows.Close()
		var ids []int64
		for rows.Next() {
			var id int64
			if rows.Scan(&id) == nil {
				ids = append(ids, id)
			}
		}
		return ids
	}
	ids := collectIDs("SELECT id FROM orders WHERE payment_id = ? ORDER BY id", paymentID)
	if len(ids) == 0 {
		ids = collectIDs("SELECT id FROM orders WHERE table_id = ? AND paid_at = ? ORDER BY id", tableID, createdAt)
	}
	for _, id := range ids {
		if o, err := s.getOrder(id); err == nil {
			orders = append(orders, o)
		}
	}
	return map[string]any{
		"payment_id": paymentID, "table_id": tableID, "table_number": tableNumber,
		"bill_code": billCode, "subtotal": subtotal,
		"subtotal_before_promo": subtotal + promoDiscount, "promo_discount": promoDiscount, "promo_lines": promoLines,
		"tax_amount": taxAmount,
		"total":      total, "amount_paid": amountPaid, "change": change,
		"tax_percent": taxPercent, "tax_enabled": taxEnabledInt == 1,
		"tax_included":  taxIncludedInt == 1 || (taxAmount > 0 && total == subtotal),
		"tax_breakdown": parseBreakdown(breakdownRaw), "tax_note": taxNote,
		"orders": orders, "shop_items": shopItems, "corrections": corrections,
		"duplicate": duplicate,
	}, nil
}

// PayBill membayar SELURUH tagihan satu meja sekaligus: order menu
// (item voided tidak dihitung) + barang toko aktif, satu baris
// payment, satu struk (shop_items ikut di jawaban).
// Dipakai oleh POST /api/bills/{bill_code}/pay dan POST /api/orders/{id}/pay.
// anchorStatus adalah status order pemilik kode/id di URL: request
// basi dari order yang sudah lunas/batal tidak boleh melunasi
// tagihan tamu berikutnya, kecuali replay anti-dobel pembayaran
// yang sama. staleStatus/staleMsg mempertahankan kode jawaban lama
// masing-masing route untuk kasus basi itu.
//
// idempotency_key: kalau dikirim, kunci sama + payload sama
// mengembalikan pembayaran yang sudah tercatat (duplicate=true,
// tanpa pembayaran/laci kedua), kunci sama + payload beda = 409.
// Kalau tidak dikirim, perilaku lama tetap berlaku (expected_total
// wajib + update status bersyarat), supaya frontend laci yang
// belum mengirim kunci tidak rusak.
func (s *Server) PayBill(w http.ResponseWriter, r *http.Request, tableID int64) {
	s.payBill(w, r, tableID, "", http.StatusNotFound, "tidak ada tagihan belum dibayar di meja ini")
}

func (s *Server) payBill(w http.ResponseWriter, r *http.Request, tableID int64, anchorStatus string, staleStatus int, staleMsg string) {
	var body struct {
		AmountPaid    int    `json:"amount_paid"`
		Method        string `json:"method"`
		TaxPercent    *int   `json:"tax_percent"`
		TaxEnabled    *bool  `json:"tax_enabled"`
		TaxNote       string `json:"tax_note"`
		ExpectedTotal *int   `json:"expected_total"`
		IdemKey       string `json:"idempotency_key"`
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

	hash := ""
	if body.IdemKey != "" {
		hash = payloadHash(map[string]any{
			"action": "pay_bill", "table_id": tableID, "method": method,
			"amount_paid": body.AmountPaid, "expected_total": *body.ExpectedTotal,
			"tax_note": body.TaxNote,
		})
		if existing, ok, mismatch := s.paymentPayloadByKey(body.IdemKey, hash); mismatch {
			writeError(w, http.StatusConflict, idemPayloadMismatchMsg)
			return
		} else if ok {
			writeJSON(w, http.StatusOK, existing)
			return
		}
	}
	if anchorStatus != "" && anchorStatus != "baru" && anchorStatus != "dimasak" && anchorStatus != "siap" {
		writeError(w, staleStatus, staleMsg)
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
	if len(bill.Orders) == 0 {
		// Hanya barang toko aktif tanpa order: tidak ada order
		// pemilik payment. Kasir menghapus barang toko dari
		// tagihan lalu menjualnya lewat penjualan toko biasa.
		writeError(w, http.StatusConflict, "tagihan hanya berisi barang toko, hapus dari tagihan lalu jual lewat menu toko")
		return
	}

	// Pajak dari snapshot checkout order + snapshot barang toko.
	// Override kasir di body (tax_percent/tax_enabled dari tab
	// lama) DIABAIKAN.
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
	now := nowStr()
	session := currentBillSessionQ(tx, tableID)

	// Stok toko berkurang atomik DI SINI, saat pembayaran, bukan
	// saat barang ditambah ke tagihan. Kurang stok = seluruh
	// pembayaran batal (tidak ada payment, order tetap belum
	// lunas, laci tidak ditendang frontend karena jawaban gagal).
	qtyByProduct := map[int64]int{}
	productOrder := []int64{}
	productName := map[int64]string{}
	for _, it := range bill.ShopItems {
		if it.Status != "active" {
			continue
		}
		if _, seen := qtyByProduct[it.ProductID]; !seen {
			productOrder = append(productOrder, it.ProductID)
			productName[it.ProductID] = it.Name
		}
		qtyByProduct[it.ProductID] += it.Qty
	}
	for _, productID := range productOrder {
		qty := qtyByProduct[productID]
		res, err := tx.Exec(
			"UPDATE shop_products SET stock = CASE WHEN stock < 0 THEN stock ELSE stock - ? END WHERE id = ? AND (stock < 0 OR stock >= ?)",
			qty, productID, qty)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "gagal mengurangi stok toko")
			return
		}
		if n, _ := res.RowsAffected(); n == 0 {
			var stock int
			_ = tx.QueryRow("SELECT stock FROM shop_products WHERE id = ?", productID).Scan(&stock)
			writeJSON(w, http.StatusConflict, map[string]any{
				"error": fmt.Sprintf("stok %s tinggal %d, pembayaran dibatalkan", productName[productID], stock),
				"total": total,
			})
			return
		}
	}

	// Satu baris payment untuk tagihan ini (order_id = order terbaru).
	latestOrderID := bill.Orders[len(bill.Orders)-1].ID
	res, err := tx.Exec(
		`INSERT INTO payments(order_id, method, subtotal, tax_amount, total, amount_paid, change_amount, cashier_id, tax_percent_used, tax_note, created_at, tax_breakdown_json, tax_included, tax_enabled, idempotency_key, idempotency_hash, promo_discount)
		 VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		latestOrderID, method, bill.Subtotal, taxAmount, total, body.AmountPaid, change,
		currentUser(r).ID, taxPercent, taxNote, now, breakdownJSON(bill.TaxBreakdown),
		boolInt(bill.TaxIncluded), boolInt(taxEnabled), nullStr(body.IdemKey), hash, bill.PromoDiscount)
	if err != nil {
		if body.IdemKey != "" && isUniqueErr(err) {
			_ = tx.Rollback()
			if existing, ok, mismatch := s.paymentPayloadByKey(body.IdemKey, hash); mismatch {
				writeError(w, http.StatusConflict, idemPayloadMismatchMsg)
				return
			} else if ok {
				writeJSON(w, http.StatusOK, existing)
				return
			}
		}
		writeError(w, http.StatusInternalServerError, "gagal menyimpan pembayaran")
		return
	}
	paymentID, _ := res.LastInsertId()

	// Semua order di meja itu jadi lunas (update bersyarat status
	// belum lunas), meja kembali kosong untuk pelanggan baru.
	for _, o := range bill.Orders {
		res, err := tx.Exec("UPDATE orders SET status = 'lunas', paid_at = ?, payment_id = ? WHERE id = ? AND status IN ('baru','dimasak','siap')", now, paymentID, o.ID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "gagal menyimpan pembayaran")
			return
		}
		if n, _ := res.RowsAffected(); n == 0 {
			writeError(w, http.StatusConflict, "tagihan berubah, muat ulang lalu coba lagi")
			return
		}
	}
	// Barang toko dan audit sesi ini distempel payment-nya supaya
	// HistoryDetail menampilkannya; sesi tagihan ditutup.
	if session != "" {
		if _, err := tx.Exec(
			`UPDATE bill_shop_items SET status = 'paid', payment_id = ?, paid_at = ?
			 WHERE table_id = ? AND bill_session_id = ? AND status = 'active'`,
			paymentID, now, tableID, session); err != nil {
			writeError(w, http.StatusInternalServerError, "gagal menyimpan pembayaran")
			return
		}
		if _, err := tx.Exec(
			`UPDATE bill_shop_items SET payment_id = ?
			 WHERE table_id = ? AND bill_session_id = ? AND status = 'removed' AND payment_id IS NULL`,
			paymentID, tableID, session); err != nil {
			writeError(w, http.StatusInternalServerError, "gagal menyimpan pembayaran")
			return
		}
		if _, err := tx.Exec(
			`UPDATE bill_corrections SET payment_id = ?
			 WHERE table_id = ? AND bill_session_id = ? AND payment_id IS NULL`,
			paymentID, tableID, session); err != nil {
			writeError(w, http.StatusInternalServerError, "gagal menyimpan pembayaran")
			return
		}
	}
	if _, err := tx.Exec("UPDATE tables SET status = 'kosong', finished = 0, bill_session_id = NULL WHERE id = ?", tableID); err != nil {
		writeError(w, http.StatusInternalServerError, "gagal menyimpan pembayaran")
		return
	}
	if err := tx.Commit(); err != nil {
		writeError(w, http.StatusInternalServerError, "gagal menyimpan pembayaran")
		return
	}

	paidShopItems := []BillShopItem{}
	for _, it := range bill.ShopItems {
		if it.Status == "active" {
			it.Status = "paid"
			it.PaymentID = ptrID(paymentID)
			it.PaidAt = &now
			paidShopItems = append(paidShopItems, it)
		}
	}
	payload := map[string]any{
		"payment_id": paymentID, "table_id": tableID, "table_number": bill.TableNumber,
		"bill_code": bill.BillCode, "subtotal": bill.Subtotal,
		"subtotal_before_promo": bill.SubtotalBeforePromo, "promo_discount": bill.PromoDiscount, "promo_lines": bill.PromoLines,
		"tax_amount": taxAmount,
		"total":      total, "amount_paid": body.AmountPaid, "change": change,
		"tax_percent": taxPercent, "tax_enabled": taxEnabled, "tax_included": bill.TaxIncluded,
		"tax_breakdown": bill.TaxBreakdown, "tax_note": taxNote,
		"orders": bill.Orders, "shop_items": paidShopItems, "corrections": bill.Corrections,
		"duplicate": false,
	}
	s.Broker.Publish("order_paid", payload)
	s.Broker.Publish("table_cleared", map[string]any{"table_id": tableID, "table_number": bill.TableNumber})
	writeJSON(w, http.StatusOK, payload)
}

// PayByBillCode: POST /api/bills/{bill_code}/pay
func (s *Server) PayByBillCode(w http.ResponseWriter, r *http.Request) {
	code := r.PathValue("bill_code")
	var tableID int64
	var status string
	if err := s.DB.QueryRow("SELECT table_id, status FROM orders WHERE bill_code = ? ORDER BY CASE WHEN status IN ('baru','dimasak','siap') THEN 0 ELSE 1 END, id ASC LIMIT 1", code).Scan(&tableID, &status); err == sql.ErrNoRows {
		writeError(w, http.StatusNotFound, "kode tagihan tidak ditemukan")
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, "gagal membaca tagihan")
		return
	}
	// Kode order yang sudah lunas/batal: hanya replay anti-dobel
	// pembayaran yang sama yang dijawab; selain itu 404 seperti
	// perilaku lama, dan tagihan tamu berikutnya tidak ikut lunas.
	s.payBill(w, r, tableID, status, http.StatusNotFound, "kode tagihan tidak ditemukan")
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
	// pembayaran baru: request basi dari order lama yang sudah
	// lunas tidak boleh melunasi tagihan tamu berikutnya di meja
	// itu. Replay anti-dobel pembayaran yang sama tetap dijawab.
	s.payBill(w, r, tableID, status, http.StatusConflict, "pesanan ini sudah lunas atau dibatalkan")
}

// --- History ---

type HistoryRow struct {
	PaymentID       int64         `json:"payment_id"`
	BillCode        string        `json:"bill_code"`
	TableNumber     int           `json:"table_number"`
	Subtotal        int           `json:"subtotal"`
	TaxAmount       int           `json:"tax_amount"`
	TaxPercent      int           `json:"tax_percent"`
	TaxIncluded     bool          `json:"tax_included"`
	TaxEnabled      bool          `json:"tax_enabled"`
	TaxBreakdown    []db.TaxGroup `json:"tax_breakdown"`
	Total           int           `json:"total"`
	AmountPaid      int           `json:"amount_paid"`
	ChangeAmount    int           `json:"change_amount"`
	Method          string        `json:"method"`
	Cashier         string        `json:"cashier"`
	TaxNote         string        `json:"tax_note"`
	CreatedAt       string        `json:"created_at"`
	Source          string        `json:"source"` // restoran | toko | tabehodai | batal
	PromoDiscount   int           `json:"promo_discount"`
	Corrected       bool          `json:"corrected"`
	CorrectionCount int           `json:"correction_count"`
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
	cancelWhere := " WHERE 1=1"
	args := []any{}
	shopArgs := []any{}
	cancelArgs := []any{}
	if q.Get("table") != "" {
		restWhere += " AND t.number = ?"
		args = append(args, q.Get("table"))
		shopWhere += " AND 1=0" // filter meja hanya restoran
		cancelWhere += " AND c.table_number = ?"
		cancelArgs = append(cancelArgs, q.Get("table"))
	}
	if q.Get("from") != "" {
		if _, err := time.Parse("2006-01-02", q.Get("from")); err == nil {
			restWhere += " AND substr(datetime(p.created_at, '+9 hours'), 1, 10) >= ?"
			args = append(args, q.Get("from"))
			shopWhere += " AND substr(datetime(s.created_at, '+9 hours'), 1, 10) >= ?"
			shopArgs = append(shopArgs, q.Get("from"))
			cancelWhere += " AND substr(datetime(c.created_at, '+9 hours'), 1, 10) >= ?"
			cancelArgs = append(cancelArgs, q.Get("from"))
		}
	}
	if q.Get("to") != "" {
		if _, err := time.Parse("2006-01-02", q.Get("to")); err == nil {
			restWhere += " AND substr(datetime(p.created_at, '+9 hours'), 1, 10) <= ?"
			args = append(args, q.Get("to"))
			shopWhere += " AND substr(datetime(s.created_at, '+9 hours'), 1, 10) <= ?"
			shopArgs = append(shopArgs, q.Get("to"))
			cancelWhere += " AND substr(datetime(c.created_at, '+9 hours'), 1, 10) <= ?"
			cancelArgs = append(cancelArgs, q.Get("to"))
		}
	}
	shopWhereH := strings.ReplaceAll(shopWhere, "s.created_at", "h.created_at")
	query := `SELECT * FROM (
		SELECT p.id AS pid, o.bill_code AS code, t.number AS tbl, p.subtotal, p.tax_amount,
			p.tax_percent_used, p.total, p.amount_paid, p.change_amount, p.method,
			p.tax_breakdown_json, p.tax_included, p.tax_enabled, u.username, p.tax_note, p.created_at, 'restoran' AS source, p.promo_discount, (SELECT COUNT(*) FROM history_corrections hc WHERE hc.history_id = p.id)
		FROM payments p
		JOIN orders o ON o.id = p.order_id
		JOIN tables t ON t.id = o.table_id
		LEFT JOIN users u ON u.id = p.cashier_id` + restWhere + `
		UNION ALL
		SELECT -s.id, s.code, 0, s.subtotal, s.tax_amount, s.tax_percent, s.total,
			s.amount_paid, s.change_amount, 'tunai', s.tax_breakdown_json, s.tax_included, s.tax_enabled, u.username, '', s.created_at, 'toko', s.promo_discount, (SELECT COUNT(*) FROM history_corrections hc WHERE hc.history_id = -s.id)
		FROM shop_sales s
		LEFT JOIN users u ON u.id = s.cashier_id` + shopWhere + `
		UNION ALL
		SELECT -1000000 - h.id, h.code, 0, h.subtotal, h.tax_amount, h.tax_percent, h.total,
			h.amount_paid, h.change_amount, 'tunai', h.tax_breakdown_json, h.tax_included, h.tax_enabled, u.username, '', h.created_at, 'tabehodai', h.promo_discount, (SELECT COUNT(*) FROM history_corrections hc WHERE hc.history_id = -1000000 - h.id)
		FROM tabehodai_sales h
		LEFT JOIN users u ON u.id = h.cashier_id` + shopWhereH + `
		UNION ALL
		SELECT -2000000 - c.id, c.bill_code, c.table_number, 0, 0, 0, 0,
			0, 0, 'batal', '[]', 0, 0, c.actor_username, c.reason, c.created_at, 'batal', 0, 0
		FROM bill_cancellations c` + cancelWhere + `
	)`
	args = append(args, shopArgs...)
	args = append(args, shopArgs...)
	args = append(args, cancelArgs...)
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
			&h.TaxPercent, &h.Total, &h.AmountPaid, &h.ChangeAmount, &h.Method, &breakdownRaw, &taxIncludedInt, &taxEnabledInt, &cashier, &h.TaxNote, &h.CreatedAt, &h.Source, &h.PromoDiscount, &h.CorrectionCount); err != nil {
			continue
		}
		h.Cashier = cashier.String
		h.Corrected = h.CorrectionCount > 0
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
	if id <= -2000000 {
		writeError(w, http.StatusConflict, "audit tagihan dibatalkan tidak bisa dihapus dari History")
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
		case id <= -2000000:
			// Audit pembatalan tidak ikut terhapus massal.
			continue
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
// Untuk restoran, items berisi item menu TERMASUK yang voided hasil
// tukar (line_status='voided', tidak ikut total) dan barang toko
// yang digabung ke tagihan (source='toko', status paid/removed;
// removed tidak ikut total), supaya cetak ulang dan audit utuh.
// shop_items dan corrections juga dikembalikan terpisah.
func (s *Server) HistoryDetail(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "id history tidak valid")
		return
	}
	type item struct {
		ID            int64  `json:"id"`
		Source        string `json:"source"` // menu | toko | tabehodai
		OrderID       int64  `json:"order_id,omitempty"`
		MenuID        int64  `json:"menu_id,omitempty"`
		ProductID     int64  `json:"product_id,omitempty"`
		Name          string `json:"name"`
		Qty           int    `json:"qty"`
		Price         int    `json:"price"`
		Subtotal      int    `json:"subtotal"`
		Note          string `json:"note"`
		TaxRateType   string `json:"tax_rate_type"`
		TaxPercent    int    `json:"tax_percent"`
		LineStatus    string `json:"line_status"` // active | voided (menu)
		Status        string `json:"status"`      // active | voided | paid | removed
		GrossSubtotal int    `json:"gross_subtotal"`
		PromoEnabled  bool   `json:"promo_enabled"`
		PromoQty      int    `json:"promo_qty"`
		PromoPrice    int    `json:"promo_price"`
		PromoDiscount int    `json:"promo_discount"`
	}
	items := []item{}
	shopItems := []BillShopItem{}
	corrections := []BillCorrection{}
	var cancellation any
	if id <= -2000000 {
		detail, err := s.cancelledBillDetail(-2000000 - id)
		if err != nil {
			writeError(w, http.StatusNotFound, "history tidak ditemukan")
			return
		}
		writeJSON(w, http.StatusOK, detail)
		return
	} else if id <= -1000000 {
		saleID := -1000000 - id
		var people, price int
		if err := s.DB.QueryRow("SELECT people, price_per_person FROM tabehodai_sales WHERE id = ?", saleID).Scan(&people, &price); err != nil {
			writeError(w, http.StatusNotFound, "history tidak ditemukan")
			return
		}
		items = append(items, item{Source: "tabehodai", Name: "Tabehodai 90 menit", Qty: people, Price: price, Subtotal: people * price, TaxRateType: "standard", LineStatus: "active", Status: "active"})
		rs, err := s.DB.Query("SELECT id, COALESCE(product_id,0), name, qty, price, subtotal, gross_subtotal, promo_enabled_snapshot, promo_qty_snapshot, promo_price_snapshot, promo_discount, tax_rate_type, tax_percent_snapshot FROM tabehodai_items WHERE sale_id = ? ORDER BY id", saleID)
		if err == nil {
			defer rs.Close()
			for rs.Next() {
				var it item
				var promoEnabled int
				it.Source = "toko"
				it.LineStatus = "active"
				it.Status = "active"
				if rs.Scan(&it.ID, &it.ProductID, &it.Name, &it.Qty, &it.Price, &it.Subtotal, &it.GrossSubtotal, &promoEnabled, &it.PromoQty, &it.PromoPrice, &it.PromoDiscount, &it.TaxRateType, &it.TaxPercent) == nil {
					it.PromoEnabled = promoEnabled == 1
					if it.GrossSubtotal == 0 {
						it.GrossSubtotal = it.Subtotal + it.PromoDiscount
					}
					items = append(items, it)
				}
			}
		}
	} else if id < 0 {
		rs, err := s.DB.Query("SELECT id, product_id, name_snapshot, qty, price_snapshot, subtotal, gross_subtotal, promo_enabled_snapshot, promo_qty_snapshot, promo_price_snapshot, promo_discount, tax_rate_type, tax_percent_snapshot FROM shop_sale_items WHERE sale_id = ? ORDER BY id", -id)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "gagal membaca detail")
			return
		}
		defer rs.Close()
		for rs.Next() {
			var it item
			var promoEnabled int
			it.Source = "toko"
			it.LineStatus = "active"
			it.Status = "paid"
			if rs.Scan(&it.ID, &it.ProductID, &it.Name, &it.Qty, &it.Price, &it.Subtotal, &it.GrossSubtotal, &promoEnabled, &it.PromoQty, &it.PromoPrice, &it.PromoDiscount, &it.TaxRateType, &it.TaxPercent) == nil {
				it.PromoEnabled = promoEnabled == 1
				if it.GrossSubtotal == 0 {
					it.GrossSubtotal = it.Subtotal + it.PromoDiscount
				}
				items = append(items, it)
			}
		}
		if len(items) == 0 {
			writeError(w, http.StatusNotFound, "history tidak ditemukan")
			return
		}
	} else {
		var exists int
		if err := s.DB.QueryRow("SELECT COUNT(*) FROM payments WHERE id = ?", id).Scan(&exists); err != nil || exists == 0 {
			writeError(w, http.StatusNotFound, "history tidak ditemukan")
			return
		}
		// Order lunas menunjuk payment-nya; pembayaran lama
		// sebelum orders.payment_id ada memakai paid_at yang sama.
		var stamped int
		_ = s.DB.QueryRow("SELECT COUNT(*) FROM orders WHERE payment_id = ?", id).Scan(&stamped)
		orderJoin := "o.payment_id = p.id"
		if stamped == 0 {
			orderJoin = "o.table_id = latest.table_id AND o.paid_at = p.created_at"
		}
		rs, err := s.DB.Query(
			`SELECT oi.id, oi.order_id, oi.menu_id, oi.name_snapshot, oi.qty, oi.price_snapshot,
				oi.subtotal, oi.note, oi.tax_rate_type, oi.tax_percent_snapshot, oi.line_status
			 FROM payments p
			 JOIN orders latest ON latest.id = p.order_id
			 JOIN orders o ON `+orderJoin+`
			 JOIN order_items oi ON oi.order_id = o.id
			 WHERE p.id = ? ORDER BY o.id, oi.id`, id)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "gagal membaca detail")
			return
		}
		for rs.Next() {
			var it item
			it.Source = "menu"
			if rs.Scan(&it.ID, &it.OrderID, &it.MenuID, &it.Name, &it.Qty, &it.Price,
				&it.Subtotal, &it.Note, &it.TaxRateType, &it.TaxPercent, &it.LineStatus) == nil {
				if it.LineStatus == "" {
					it.LineStatus = "active"
				}
				it.Status = it.LineStatus
				items = append(items, it)
			}
		}
		rs.Close()
		// Barang toko sesi tagihan ini: paid masuk total, removed
		// hanya audit. Keduanya ikut items bertanda source=toko.
		shopItems = loadBillShopItemsQ(s.DB, " WHERE b.payment_id = ?", id)
		for _, si := range shopItems {
			items = append(items, item{
				ID: si.ID, Source: "toko", ProductID: si.ProductID, Name: si.Name,
				Qty: si.Qty, Price: si.Price, Subtotal: si.Subtotal,
				TaxRateType: si.TaxRateType, TaxPercent: si.TaxPercent,
				LineStatus: si.Status, Status: si.Status, GrossSubtotal: si.Subtotal,
				PromoEnabled: si.PromoEnabled, PromoQty: si.PromoQty, PromoPrice: si.PromoPrice,
			})
		}
		corrections = loadBillCorrectionsQ(s.DB, " WHERE payment_id = ?", id)
		if len(items) == 0 {
			writeError(w, http.StatusNotFound, "history tidak ditemukan")
			return
		}
	}
	historyCorrections := loadHistoryCorrectionsQ(s.DB, id)
	promoDiscount := 0
	for _, it := range items {
		if it.Status == "paid" || it.Status == "active" {
			promoDiscount += it.PromoDiscount
		}
	}
	// Barang toko gabungan meja: diskon promo agregat per produk.
	promoLines := []PromoLine{}
	if id > 0 {
		paidShop := []BillShopItem{}
		for _, si := range shopItems {
			if si.Status == "paid" {
				paidShop = append(paidShop, si)
			}
		}
		promoLines = promoLinesFromBillShopItems(paidShop)
		for _, line := range promoLines {
			promoDiscount += line.Discount
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"payment_id": id, "items": items,
		"shop_items": shopItems, "corrections": corrections,
		"history_corrections": historyCorrections,
		"company_receipts":    loadCompanyReceiptPrintsQ(s.DB, id),
		"corrected":           len(historyCorrections) > 0,
		"promo_discount":      promoDiscount, "promo_lines": promoLines,
		"cancellation": cancellation,
	})
}
