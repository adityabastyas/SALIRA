package handlers

// Edit History khusus Admin (migrasi 011), model koreksi tercatat:
// tanggal dan pesanan/item/qty/harga bisa dikoreksi, tetapi data
// lama TIDAK hilang diam-diam. Setiap koreksi menyimpan snapshot
// sebelum dan sesudah, alasan wajib, aktor, total sebelum/sesudah
// di history_corrections. Total, pajak, promo, dan stok dihitung
// ulang server dalam satu transaksi; anti-dobel idempotency_key
// membuat replay tidak menerapkan selisih stok dua kali.
// Tanggal masa depan ditolak. Struk cetak ulang ditandai terkoreksi
// lewat field corrected/history_corrections di detail. Hapus
// History lama tetap ada dan tidak diubah oleh fitur ini.
//
// Sumber yang didukung: restoran (payment_id positif), toko
// (negatif), tabehodai (-1000000-id). Audit tagihan dibatalkan
// (-2000000-id) tidak bisa dikoreksi/dihapus dari sini.

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"salira-backend/internal/db"
)

type HistoryCorrection struct {
	ID            int64           `json:"id"`
	HistoryID     int64           `json:"history_id"`
	Source        string          `json:"source"`
	ActorID       *int64          `json:"actor_id"`
	ActorUsername string          `json:"actor_username"`
	Reason        string          `json:"reason"`
	Before        json.RawMessage `json:"before"`
	After         json.RawMessage `json:"after"`
	BeforeTotal   int             `json:"before_total"`
	AfterTotal    int             `json:"after_total"`
	DeltaTotal    int             `json:"delta_total"`
	CreatedAt     string          `json:"created_at"`
}

func loadHistoryCorrectionsQ(q queryer, historyID int64) []HistoryCorrection {
	rows, err := q.Query(
		`SELECT id, history_id, source, actor_id, actor_username, reason,
			before_json, after_json, before_total, after_total, delta_total, created_at
		 FROM history_corrections WHERE history_id = ? ORDER BY id`, historyID)
	if err != nil {
		return []HistoryCorrection{}
	}
	defer rows.Close()
	out := []HistoryCorrection{}
	for rows.Next() {
		var c HistoryCorrection
		var beforeRaw, afterRaw string
		if err := rows.Scan(&c.ID, &c.HistoryID, &c.Source, &c.ActorID, &c.ActorUsername,
			&c.Reason, &beforeRaw, &afterRaw, &c.BeforeTotal, &c.AfterTotal, &c.DeltaTotal,
			&c.CreatedAt); err != nil {
			continue
		}
		c.Before = json.RawMessage(beforeRaw)
		c.After = json.RawMessage(afterRaw)
		out = append(out, c)
	}
	return out
}

type historyCorrectionItemInput struct {
	ID           int64  `json:"id"`
	Source       string `json:"source"` // menu | toko | tabehodai
	OrderID      int64  `json:"order_id"`
	MenuID       int64  `json:"menu_id"`
	ProductID    int64  `json:"product_id"`
	Name         string `json:"name"`
	Qty          int    `json:"qty"`
	Price        int    `json:"price"`
	Note         string `json:"note"`
	TaxRateType  string `json:"tax_rate_type"`
	TaxPercent   *int   `json:"tax_percent"`
	PromoEnabled *bool  `json:"promo_enabled"`
	PromoQty     *int   `json:"promo_qty"`
	PromoPrice   *int   `json:"promo_price"`
}

// normalizedItem adalah item sesudah normalisasi server, dipakai
// untuk hitung total/pajak/promo/stok dan snapshot audit.
type normalizedHistoryItem struct {
	ID            int64  `json:"id,omitempty"`
	Source        string `json:"source"`
	OrderID       int64  `json:"order_id,omitempty"`
	MenuID        int64  `json:"menu_id,omitempty"`
	ProductID     int64  `json:"product_id,omitempty"`
	Name          string `json:"name"`
	Qty           int    `json:"qty"`
	Price         int    `json:"price"`
	Note          string `json:"note,omitempty"`
	TaxRateType   string `json:"tax_rate_type"`
	TaxPercent    int    `json:"tax_percent"`
	PromoEnabled  bool   `json:"promo_enabled"`
	PromoQty      int    `json:"promo_qty"`
	PromoPrice    int    `json:"promo_price"`
	GrossSubtotal int    `json:"gross_subtotal"`
	PromoDiscount int    `json:"promo_discount"`
	Subtotal      int    `json:"subtotal"` // efektif sesudah promo
}

type historyRecord struct {
	source         string
	sourceID       int64
	code           string
	createdAt      string
	subtotal       int
	promoDiscount  int
	taxAmount      int
	taxPercent     int
	taxEnabled     bool
	taxIncluded    bool
	total          int
	amountPaid     int
	change         int
	tableID        int64
	latestOrderID  int64
	people         int
	pricePerPerson int
	items          []normalizedHistoryItem // item aktif/paid saja
}

func (rec *historyRecord) snapshot() map[string]any {
	return map[string]any{
		"source": rec.source, "code": rec.code, "created_at": rec.createdAt,
		"subtotal": rec.subtotal, "promo_discount": rec.promoDiscount,
		"tax_amount": rec.taxAmount, "tax_percent": rec.taxPercent,
		"tax_enabled": rec.taxEnabled, "tax_included": rec.taxIncluded,
		"total": rec.total, "amount_paid": rec.amountPaid, "change": rec.change,
		"items": rec.items,
	}
}

func (s *Server) existingHistoryCorrectionResponse(key, hash string) (map[string]any, bool, bool) {
	var storedHash, responseJSON string
	err := s.DB.QueryRow(
		"SELECT idempotency_hash, response_json FROM history_corrections WHERE idempotency_key = ?", key).
		Scan(&storedHash, &responseJSON)
	if err != nil {
		return nil, false, false
	}
	if storedHash != "" && storedHash != hash {
		return nil, false, true
	}
	var resp map[string]any
	if err := json.Unmarshal([]byte(responseJSON), &resp); err != nil || resp == nil {
		resp = map[string]any{}
	}
	resp["duplicate"] = true
	return resp, true, false
}

var jstZone = time.FixedZone("JST", 9*60*60)

// correctedTimestamp memvalidasi tanggal koreksi. date YYYY-MM-DD
// mempertahankan jam lama (waktu Jepang); created_at RFC3339 dipakai
// apa adanya. Tanggal/waktu masa depan ditolak.
func correctedTimestamp(date, createdAt, existing string) (string, error) {
	now := time.Now()
	if strings.TrimSpace(createdAt) != "" {
		t, err := time.Parse(time.RFC3339, strings.TrimSpace(createdAt))
		if err != nil {
			return "", badRequest("created_at harus format RFC3339")
		}
		if t.After(now) {
			return "", badRequest("tanggal koreksi tidak boleh masa depan")
		}
		return t.UTC().Format(time.RFC3339), nil
	}
	if strings.TrimSpace(date) == "" {
		return existing, nil
	}
	day, err := time.ParseInLocation("2006-01-02", strings.TrimSpace(date), jstZone)
	if err != nil {
		return "", badRequest("tanggal koreksi harus YYYY-MM-DD")
	}
	today := now.In(jstZone)
	if day.Format("2006-01-02") > today.Format("2006-01-02") {
		return "", badRequest("tanggal koreksi tidak boleh masa depan")
	}
	existingTime, err := time.Parse(time.RFC3339, existing)
	if err != nil {
		existingTime = now
	}
	local := existingTime.In(jstZone)
	combined := time.Date(day.Year(), day.Month(), day.Day(),
		local.Hour(), local.Minute(), local.Second(), 0, jstZone)
	if combined.After(now) {
		combined = now
	}
	return combined.UTC().Format(time.RFC3339), nil
}

// loadHistoryRecordTx membaca catatan + item aktif/paid di dalam
// transaksi koreksi, supaya snapshot sebelum dan selisih stok
// dihitung dari keadaan yang sama dengan yang diubah.
func (s *Server) loadHistoryRecordTx(tx txQueryer, historyID int64) (*historyRecord, error) {
	rec := &historyRecord{items: []normalizedHistoryItem{}}
	switch {
	case historyID <= -2000000:
		return nil, conflictErr("audit tagihan dibatalkan tidak bisa dikoreksi")
	case historyID <= -1000000:
		rec.source = "tabehodai"
		rec.sourceID = -1000000 - historyID
		var enabled, included int
		err := tx.QueryRow(
			`SELECT code, people, price_per_person, subtotal, promo_discount, tax_amount,
				tax_percent, tax_enabled, tax_included, total, amount_paid, change_amount, created_at
			 FROM tabehodai_sales WHERE id = ?`, rec.sourceID).
			Scan(&rec.code, &rec.people, &rec.pricePerPerson, &rec.subtotal, &rec.promoDiscount,
				&rec.taxAmount, &rec.taxPercent, &enabled, &included, &rec.total,
				&rec.amountPaid, &rec.change, &rec.createdAt)
		if err == sql.ErrNoRows {
			return nil, notFoundErr("history tidak ditemukan")
		} else if err != nil {
			return nil, err
		}
		rec.taxEnabled = enabled == 1
		rec.taxIncluded = included == 1
		rec.items = append(rec.items, normalizedHistoryItem{
			Source: "tabehodai", Name: "Tabehodai 90 menit", Qty: rec.people,
			Price: rec.pricePerPerson, TaxRateType: "standard",
			GrossSubtotal: rec.people * rec.pricePerPerson, Subtotal: rec.people * rec.pricePerPerson,
		})
		rows, err := tx.Query(
			`SELECT id, COALESCE(product_id,0), name, qty, price, subtotal, gross_subtotal,
				promo_enabled_snapshot, promo_qty_snapshot, promo_price_snapshot, promo_discount,
				tax_rate_type, tax_percent_snapshot FROM tabehodai_items WHERE sale_id = ? ORDER BY id`, rec.sourceID)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var it normalizedHistoryItem
			var promoEnabled int
			it.Source = "toko"
			if err := rows.Scan(&it.ID, &it.ProductID, &it.Name, &it.Qty, &it.Price, &it.Subtotal,
				&it.GrossSubtotal, &promoEnabled, &it.PromoQty, &it.PromoPrice, &it.PromoDiscount,
				&it.TaxRateType, &it.TaxPercent); err != nil {
				return nil, err
			}
			it.PromoEnabled = promoEnabled == 1
			if it.GrossSubtotal == 0 {
				it.GrossSubtotal = it.Subtotal + it.PromoDiscount
			}
			rec.items = append(rec.items, it)
		}
		return rec, rows.Err()
	case historyID < 0:
		rec.source = "toko"
		rec.sourceID = -historyID
		var enabled, included int
		err := tx.QueryRow(
			`SELECT code, subtotal, promo_discount, tax_amount, tax_percent, tax_enabled,
				tax_included, total, amount_paid, change_amount, created_at
			 FROM shop_sales WHERE id = ?`, rec.sourceID).
			Scan(&rec.code, &rec.subtotal, &rec.promoDiscount, &rec.taxAmount, &rec.taxPercent,
				&enabled, &included, &rec.total, &rec.amountPaid, &rec.change, &rec.createdAt)
		if err == sql.ErrNoRows {
			return nil, notFoundErr("history tidak ditemukan")
		} else if err != nil {
			return nil, err
		}
		rec.taxEnabled = enabled == 1
		rec.taxIncluded = included == 1
		rows, err := tx.Query(
			`SELECT id, product_id, name_snapshot, qty, price_snapshot, subtotal, gross_subtotal,
				promo_enabled_snapshot, promo_qty_snapshot, promo_price_snapshot, promo_discount,
				tax_rate_type, tax_percent_snapshot FROM shop_sale_items WHERE sale_id = ? ORDER BY id`, rec.sourceID)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var it normalizedHistoryItem
			var promoEnabled int
			it.Source = "toko"
			if err := rows.Scan(&it.ID, &it.ProductID, &it.Name, &it.Qty, &it.Price, &it.Subtotal,
				&it.GrossSubtotal, &promoEnabled, &it.PromoQty, &it.PromoPrice, &it.PromoDiscount,
				&it.TaxRateType, &it.TaxPercent); err != nil {
				return nil, err
			}
			it.PromoEnabled = promoEnabled == 1
			if it.GrossSubtotal == 0 {
				it.GrossSubtotal = it.Subtotal + it.PromoDiscount
			}
			rec.items = append(rec.items, it)
		}
		return rec, rows.Err()
	default:
		rec.source = "restoran"
		rec.sourceID = historyID
		var enabled, included int
		err := tx.QueryRow(
			`SELECT o.bill_code, o.table_id, p.order_id, p.subtotal, p.promo_discount, p.tax_amount,
				p.tax_percent_used, p.tax_enabled, p.tax_included, p.total, p.amount_paid,
				p.change_amount, p.created_at
			 FROM payments p JOIN orders o ON o.id = p.order_id WHERE p.id = ?`, historyID).
			Scan(&rec.code, &rec.tableID, &rec.latestOrderID, &rec.subtotal, &rec.promoDiscount,
				&rec.taxAmount, &rec.taxPercent, &enabled, &included, &rec.total,
				&rec.amountPaid, &rec.change, &rec.createdAt)
		if err == sql.ErrNoRows {
			return nil, notFoundErr("history tidak ditemukan")
		} else if err != nil {
			return nil, err
		}
		rec.taxEnabled = enabled == 1
		rec.taxIncluded = included == 1
		// Item menu aktif dari order-order pembayaran ini.
		var stamped int
		_ = tx.QueryRow("SELECT COUNT(*) FROM orders WHERE payment_id = ?", historyID).Scan(&stamped)
		orderJoin := "o.payment_id = p.id"
		if stamped == 0 {
			orderJoin = "o.table_id = latest.table_id AND o.paid_at = p.created_at"
		}
		rows, err := tx.Query(
			`SELECT oi.id, oi.order_id, oi.menu_id, oi.name_snapshot, oi.qty, oi.price_snapshot,
				oi.subtotal, oi.note, oi.tax_rate_type, oi.tax_percent_snapshot
			 FROM payments p JOIN orders latest ON latest.id = p.order_id
			 JOIN orders o ON `+orderJoin+`
			 JOIN order_items oi ON oi.order_id = o.id
			 WHERE p.id = ? AND oi.line_status = 'active' ORDER BY o.id, oi.id`, historyID)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var it normalizedHistoryItem
			it.Source = "menu"
			if err := rows.Scan(&it.ID, &it.OrderID, &it.MenuID, &it.Name, &it.Qty, &it.Price,
				&it.Subtotal, &it.Note, &it.TaxRateType, &it.TaxPercent); err != nil {
				rows.Close()
				return nil, err
			}
			it.GrossSubtotal = it.Subtotal
			rec.items = append(rec.items, it)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
		// Barang toko paid yang digabung ke tagihan ini.
		shopRows, err := tx.Query(
			`SELECT id, product_id, name_snapshot, qty, price_snapshot, subtotal,
				promo_enabled_snapshot, promo_qty_snapshot, promo_price_snapshot,
				tax_rate_type, tax_percent_snapshot
			 FROM bill_shop_items WHERE payment_id = ? AND status = 'paid' ORDER BY id`, historyID)
		if err != nil {
			return nil, err
		}
		defer shopRows.Close()
		for shopRows.Next() {
			var it normalizedHistoryItem
			var promoEnabled int
			it.Source = "toko"
			if err := shopRows.Scan(&it.ID, &it.ProductID, &it.Name, &it.Qty, &it.Price, &it.Subtotal,
				&promoEnabled, &it.PromoQty, &it.PromoPrice, &it.TaxRateType, &it.TaxPercent); err != nil {
				return nil, err
			}
			it.PromoEnabled = promoEnabled == 1
			it.GrossSubtotal = it.Subtotal
			rec.items = append(rec.items, it)
		}
		// Diskon promo agregat barang toko untuk snapshot sebelum.
		rec.promoDiscount = 0
		for _, line := range promoLinesFromNormalized(rec.items) {
			rec.promoDiscount += line.Discount
		}
		return rec, shopRows.Err()
	}
}

// promoLinesFromNormalized mengagregasi promo per produk yang sama
// dari item ternormalisasi (sumber toko saja).
func promoLinesFromNormalized(items []normalizedHistoryItem) []PromoLine {
	type key struct {
		productID  int64
		price      int
		enabled    bool
		promoQty   int
		promoPrice int
	}
	qtyByKey := map[key]int{}
	nameByKey := map[key]string{}
	order := []key{}
	for _, it := range items {
		if it.Source != "toko" || it.Qty <= 0 {
			continue
		}
		k := key{it.ProductID, it.Price, it.PromoEnabled, it.PromoQty, it.PromoPrice}
		if _, ok := qtyByKey[k]; !ok {
			order = append(order, k)
			nameByKey[k] = it.Name
		}
		qtyByKey[k] += it.Qty
	}
	out := []PromoLine{}
	for _, k := range order {
		line := promoLine(k.productID, nameByKey[k], qtyByKey[k], k.price, k.enabled, k.promoQty, k.promoPrice)
		if line.Discount > 0 {
			out = append(out, line)
		}
	}
	return out
}

// applyPromoToNormalized mengisi gross/discount/efektif tiap item
// toko berdasarkan total qty produk yang sama. Diskon dicatat pada
// baris pertama kelompoknya supaya jumlah per baris tetap sama
// dengan diskon agregat.
func applyPromoToNormalized(items []normalizedHistoryItem) int {
	totalDiscount := 0
	seen := map[string]bool{}
	for i := range items {
		items[i].GrossSubtotal = items[i].Qty * items[i].Price
		items[i].PromoDiscount = 0
		items[i].Subtotal = items[i].GrossSubtotal
	}
	for _, line := range promoLinesFromNormalized(items) {
		totalDiscount += line.Discount
		for i := range items {
			it := &items[i]
			key := fmt.Sprintf("%d/%d/%v/%d/%d", it.ProductID, it.Price, it.PromoEnabled, it.PromoQty, it.PromoPrice)
			if it.Source == "toko" && it.ProductID == line.ProductID && it.Price == line.UnitPrice &&
				it.PromoQty == line.PromoQty && it.PromoPrice == line.PromoPrice && !seen[key] {
				it.PromoDiscount = line.Discount
				it.Subtotal = it.GrossSubtotal - line.Discount
				seen[key] = true
				break
			}
		}
	}
	return totalDiscount
}

// POST /api/history/{id}/correct — admin saja.
// Body: {reason, idempotency_key, date?|created_at?, amount_paid?,
// items?:[{id,source,menu_id,product_id,name,qty,price,...}]}.
// items kosong/dihilangkan = hanya tanggal/uang yang dikoreksi.
// qty 0 = item dihapus dari total (menu voided, toko removed).
func (s *Server) CorrectHistory(w http.ResponseWriter, r *http.Request) {
	historyID, err := pathID(r, "id")
	if err != nil || historyID == 0 {
		writeError(w, http.StatusBadRequest, "id history tidak valid")
		return
	}
	var body struct {
		Reason     string                        `json:"reason"`
		IdemKey    string                        `json:"idempotency_key"`
		Date       string                        `json:"date"`
		CreatedAt  string                        `json:"created_at"`
		AmountPaid *int                          `json:"amount_paid"`
		Items      *[]historyCorrectionItemInput `json:"items"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if body.IdemKey == "" {
		writeError(w, http.StatusBadRequest, idemKeyRequiredMsg)
		return
	}
	reason, msg := validReason(body.Reason, true)
	if msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	if body.Items != nil && len(*body.Items) > 100 {
		writeError(w, http.StatusBadRequest, "maksimal 100 item sekali koreksi")
		return
	}
	hash := payloadHash(map[string]any{
		"action": "correct_history", "history_id": historyID, "reason": reason,
		"date": body.Date, "created_at": body.CreatedAt,
		"amount_paid": body.AmountPaid, "items": body.Items,
	})
	if existing, ok, mismatch := s.existingHistoryCorrectionResponse(body.IdemKey, hash); mismatch {
		writeError(w, http.StatusConflict, idemPayloadMismatchMsg)
		return
	} else if ok {
		writeJSON(w, http.StatusOK, existing)
		return
	}
	cfg := s.taxConfig()
	actor := currentUser(r)

	tx, err := s.DB.Begin()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "gagal memulai transaksi")
		return
	}
	defer tx.Rollback()

	before, err := s.loadHistoryRecordTx(tx, historyID)
	if err != nil {
		if he, ok := err.(*httpError); ok {
			writeError(w, he.status, he.msg)
		} else {
			writeError(w, http.StatusInternalServerError, "gagal membaca history")
		}
		return
	}
	newCreatedAt, err := correctedTimestamp(body.Date, body.CreatedAt, before.createdAt)
	if err != nil {
		if he, ok := err.(*httpError); ok {
			writeError(w, he.status, he.msg)
		} else {
			writeError(w, http.StatusBadRequest, err.Error())
		}
		return
	}

	// Normalisasi item sesudah koreksi.
	afterItems := before.items
	if body.Items != nil {
		afterItems, err = s.normalizeCorrectionItems(tx, before, *body.Items, cfg)
		if err != nil {
			if he, ok := err.(*httpError); ok {
				writeError(w, he.status, he.msg)
			} else {
				writeError(w, http.StatusInternalServerError, "gagal mengoreksi history")
			}
			return
		}
	}
	promoDiscount := applyPromoToNormalized(afterItems)

	// Hitung subtotal/pajak/total sesudah. Tabehodai sendiri tanpa
	// pajak; item lain per kelompok tarif snapshot-nya.
	subtotal := 0
	parts := []db.TaxGroup{}
	for _, it := range afterItems {
		if it.Qty <= 0 {
			continue
		}
		subtotal += it.Subtotal
		if it.Source != "tabehodai" {
			parts = append(parts, db.TaxGroup{RateType: it.TaxRateType, Percent: it.TaxPercent, Subtotal: it.Subtotal})
		}
	}
	groups, taxAmount, taxedTotal := db.CalcTaxGroups(parts, before.taxEnabled, !before.taxIncluded)
	total := taxedTotal
	if before.source == "tabehodai" {
		base := 0
		for _, it := range afterItems {
			if it.Source == "tabehodai" && it.Qty > 0 {
				base += it.Subtotal
			}
		}
		total = base + taxedTotal
	}
	amountPaid := before.amountPaid
	if body.AmountPaid != nil {
		amountPaid = *body.AmountPaid
	}
	if amountPaid < total {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"error": "uang dibayar kurang dari total koreksi, isi amount_paid yang benar",
			"total": total, "shortfall": total - amountPaid,
		})
		return
	}
	change := amountPaid - total

	// Selisih stok menu + produk toko, sekali, atomik.
	if err := applyHistoryStockDelta(tx, before.items, afterItems); err != nil {
		if he, ok := err.(*httpError); ok {
			writeError(w, he.status, he.msg)
		} else {
			writeError(w, http.StatusInternalServerError, "gagal menyesuaikan stok")
		}
		return
	}

	after := *before
	after.createdAt = newCreatedAt
	after.subtotal = subtotal
	after.promoDiscount = promoDiscount
	after.taxAmount = taxAmount
	after.total = total
	after.amountPaid = amountPaid
	after.change = change
	after.items = afterItems
	for _, it := range afterItems {
		if it.Source == "tabehodai" {
			after.people = it.Qty
			after.pricePerPerson = it.Price
		}
	}

	if err := s.persistHistoryCorrection(tx, before, &after, groups, actor, reason, cfg); err != nil {
		if he, ok := err.(*httpError); ok {
			writeError(w, he.status, he.msg)
		} else {
			writeError(w, http.StatusInternalServerError, "gagal menyimpan koreksi history")
		}
		return
	}

	beforeJSON, _ := json.Marshal(before.snapshot())
	afterJSON, _ := json.Marshal(after.snapshot())
	res, err := tx.Exec(
		`INSERT INTO history_corrections(history_id, source, source_id, actor_id, actor_username,
			reason, before_json, after_json, before_total, after_total, delta_total,
			idempotency_key, idempotency_hash, created_at)
		 VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		historyID, before.source, before.sourceID, actor.ID, actor.Username, reason,
		string(beforeJSON), string(afterJSON), before.total, after.total, after.total-before.total,
		body.IdemKey, hash, nowStr())
	if err != nil {
		if isUniqueErr(err) {
			_ = tx.Rollback()
			if existing, ok, mismatch := s.existingHistoryCorrectionResponse(body.IdemKey, hash); mismatch {
				writeError(w, http.StatusConflict, idemPayloadMismatchMsg)
				return
			} else if ok {
				writeJSON(w, http.StatusOK, existing)
				return
			}
		}
		writeError(w, http.StatusInternalServerError, "gagal menyimpan audit koreksi history")
		return
	}
	correctionID, _ := res.LastInsertId()
	resp := map[string]any{
		"corrected": true, "duplicate": false,
		"correction_id": correctionID, "history_id": historyID,
		"source": before.source, "bill_code": before.code,
		"created_at": after.createdAt, "subtotal": after.subtotal,
		"promo_discount": after.promoDiscount, "tax_amount": after.taxAmount,
		"tax_breakdown": groups, "tax_included": after.taxIncluded,
		"total": after.total, "amount_paid": after.amountPaid, "change": after.change,
		"before_total": before.total, "delta_total": after.total - before.total,
		"items": after.items, "reason": reason, "actor_username": actor.Username,
	}
	respJSON, _ := json.Marshal(resp)
	if _, err := tx.Exec("UPDATE history_corrections SET response_json = ? WHERE id = ?", string(respJSON), correctionID); err != nil {
		writeError(w, http.StatusInternalServerError, "gagal menyimpan audit koreksi history")
		return
	}
	if err := tx.Commit(); err != nil {
		writeError(w, http.StatusInternalServerError, "gagal menyimpan koreksi history")
		return
	}
	s.Broker.Publish("history_corrected", resp)
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) normalizeCorrectionItems(tx txQueryer, before *historyRecord, inputs []historyCorrectionItemInput, cfg taxConfig) ([]normalizedHistoryItem, error) {
	existingByKey := map[string]normalizedHistoryItem{}
	for _, it := range before.items {
		existingByKey[fmt.Sprintf("%s/%d", it.Source, it.ID)] = it
	}
	out := []normalizedHistoryItem{}
	seenExisting := map[string]bool{}
	for _, in := range inputs {
		if in.Qty < 0 || in.Qty > 999 {
			return nil, badRequest("qty item harus 0-999")
		}
		if in.Price < 0 {
			return nil, badRequest("harga item tidak boleh negatif")
		}
		source := strings.TrimSpace(in.Source)
		if source == "" {
			if in.ProductID > 0 {
				source = "toko"
			} else if before.source == "toko" {
				source = "toko"
			} else {
				source = "menu"
			}
		}
		if source != "menu" && source != "toko" && source != "tabehodai" {
			return nil, badRequest("source item harus menu, toko, atau tabehodai")
		}
		if before.source == "toko" && source != "toko" {
			return nil, badRequest("history toko hanya bisa berisi item toko")
		}
		if before.source == "tabehodai" && source == "menu" {
			return nil, badRequest("history tabehodai hanya bisa berisi tabehodai dan barang toko")
		}
		it := normalizedHistoryItem{
			ID: in.ID, Source: source, OrderID: in.OrderID, MenuID: in.MenuID,
			ProductID: in.ProductID, Name: strings.TrimSpace(in.Name), Qty: in.Qty,
			Price: in.Price, Note: in.Note,
		}
		if existing, ok := existingByKey[fmt.Sprintf("%s/%d", source, in.ID)]; ok && in.ID > 0 {
			seenExisting[fmt.Sprintf("%s/%d", source, in.ID)] = true
			if it.OrderID == 0 {
				it.OrderID = existing.OrderID
			}
			if it.MenuID == 0 {
				it.MenuID = existing.MenuID
			}
			if it.ProductID == 0 {
				it.ProductID = existing.ProductID
			}
			if it.Name == "" {
				it.Name = existing.Name
			}
			it.TaxRateType = existing.TaxRateType
			it.TaxPercent = existing.TaxPercent
			it.PromoEnabled = existing.PromoEnabled
			it.PromoQty = existing.PromoQty
			it.PromoPrice = existing.PromoPrice
		}
		// Item baru dengan menu_id/product_id: nama/harga/pajak/promo
		// dibaca server dari katalog bila tidak dikirim eksplisit.
		if source == "menu" && it.MenuID > 0 && it.Name == "" {
			var rateType string
			if err := tx.QueryRow("SELECT name, price, tax_rate_type FROM menu_items WHERE id = ?", it.MenuID).
				Scan(&it.Name, &it.Price, &rateType); err != nil {
				return nil, badRequest("menu item koreksi tidak ditemukan")
			}
			it.TaxRateType = rateType
		}
		if source == "toko" && it.ProductID > 0 && it.Name == "" {
			var rateType string
			var promoEnabled int
			if err := tx.QueryRow(
				"SELECT name, price, tax_rate_type, promo_enabled, promo_qty, promo_price FROM shop_products WHERE id = ?",
				it.ProductID).Scan(&it.Name, &it.Price, &rateType, &promoEnabled, &it.PromoQty, &it.PromoPrice); err != nil {
				return nil, badRequest("produk toko item koreksi tidak ditemukan")
			}
			it.TaxRateType = rateType
			it.PromoEnabled = promoEnabled == 1
		}
		if in.TaxRateType != "" {
			rateType, ok := validTaxRateType(in.TaxRateType, "standard")
			if !ok {
				return nil, badRequest("tarif pajak harus standard atau reduced")
			}
			it.TaxRateType = rateType
		}
		if it.TaxRateType == "" {
			if source == "toko" {
				it.TaxRateType = "reduced"
			} else {
				it.TaxRateType = "standard"
			}
		}
		if in.TaxPercent != nil {
			if *in.TaxPercent < 0 || *in.TaxPercent > 100 {
				return nil, badRequest("persen pajak item harus 0-100")
			}
			it.TaxPercent = *in.TaxPercent
		} else if it.TaxPercent == 0 && source != "tabehodai" {
			it.TaxPercent = cfg.percentFor(it.TaxRateType)
		}
		if in.PromoEnabled != nil {
			it.PromoEnabled = *in.PromoEnabled
		}
		if in.PromoQty != nil {
			it.PromoQty = *in.PromoQty
		}
		if in.PromoPrice != nil {
			it.PromoPrice = *in.PromoPrice
		}
		if source == "toko" {
			if msg := validPromoConfig(it.Price, it.PromoEnabled, it.PromoQty, it.PromoPrice); msg != "" {
				return nil, badRequest(msg)
			}
		} else {
			it.PromoEnabled = false
			it.PromoQty = 0
			it.PromoPrice = 0
		}
		if it.Qty > 0 && it.Name == "" {
			return nil, badRequest("nama item koreksi wajib diisi")
		}
		out = append(out, it)
	}
	// Item lama yang tidak dikirim dianggap dihapus dari total
	// (qty 0), kecuali pemanggil mengirim daftar lengkap seperti
	// frontend Admin. Ini membuat penghapusan item eksplisit dan
	// selisih stoknya tetap terhitung.
	for _, existing := range before.items {
		key := fmt.Sprintf("%s/%d", existing.Source, existing.ID)
		if existing.ID > 0 && !seenExisting[key] {
			removed := existing
			removed.Qty = 0
			out = append(out, removed)
		}
		if existing.Source == "tabehodai" && existing.ID == 0 {
			found := false
			for _, it := range out {
				if it.Source == "tabehodai" {
					found = true
				}
			}
			if !found {
				out = append([]normalizedHistoryItem{existing}, out...)
			}
		}
	}
	return out, nil
}

func applyHistoryStockDelta(tx txQueryer, beforeItems, afterItems []normalizedHistoryItem) error {
	menuBefore, menuAfter := map[int64]int{}, map[int64]int{}
	shopBefore, shopAfter := map[int64]int{}, map[int64]int{}
	for _, it := range beforeItems {
		if it.MenuID > 0 {
			menuBefore[it.MenuID] += it.Qty
		}
		if it.ProductID > 0 {
			shopBefore[it.ProductID] += it.Qty
		}
	}
	for _, it := range afterItems {
		if it.MenuID > 0 {
			menuAfter[it.MenuID] += it.Qty
		}
		if it.ProductID > 0 {
			shopAfter[it.ProductID] += it.Qty
		}
	}
	apply := func(table string, beforeQty, afterQty map[int64]int) error {
		ids := map[int64]bool{}
		for id := range beforeQty {
			ids[id] = true
		}
		for id := range afterQty {
			ids[id] = true
		}
		for id := range ids {
			delta := afterQty[id] - beforeQty[id]
			if delta > 0 {
				res, err := tx.Exec(
					"UPDATE "+table+" SET stock = CASE WHEN stock < 0 THEN stock ELSE stock - ? END WHERE id = ? AND (stock < 0 OR stock >= ?)",
					delta, id, delta)
				if err != nil {
					return err
				}
				if n, _ := res.RowsAffected(); n == 0 {
					return conflictErr("stok tidak cukup untuk koreksi history ini")
				}
			} else if delta < 0 {
				if _, err := tx.Exec(
					"UPDATE "+table+" SET stock = stock + ? WHERE id = ? AND stock >= 0",
					-delta, id); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := apply("menu_items", menuBefore, menuAfter); err != nil {
		return err
	}
	return apply("shop_products", shopBefore, shopAfter)
}

func (s *Server) persistHistoryCorrection(tx txQueryer, before, after *historyRecord, groups []db.TaxGroup, actor AuthUser, reason string, cfg taxConfig) error {
	switch before.source {
	case "toko":
		if _, err := tx.Exec("DELETE FROM shop_sale_items WHERE sale_id = ?", before.sourceID); err != nil {
			return err
		}
		for _, it := range after.items {
			if it.Qty <= 0 {
				continue
			}
			if _, err := tx.Exec(
				`INSERT INTO shop_sale_items(sale_id, product_id, name_snapshot, price_snapshot, qty,
					subtotal, gross_subtotal, promo_enabled_snapshot, promo_qty_snapshot,
					promo_price_snapshot, promo_discount, tax_rate_type, tax_percent_snapshot)
				 VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				before.sourceID, it.ProductID, it.Name, it.Price, it.Qty, it.Subtotal,
				it.GrossSubtotal, boolInt(it.PromoEnabled), it.PromoQty, it.PromoPrice,
				it.PromoDiscount, it.TaxRateType, it.TaxPercent); err != nil {
				return err
			}
		}
		_, err := tx.Exec(
			`UPDATE shop_sales SET subtotal = ?, promo_discount = ?, tax_amount = ?, total = ?,
				amount_paid = ?, change_amount = ?, tax_breakdown_json = ?, created_at = ?
			 WHERE id = ?`,
			after.subtotal, after.promoDiscount, after.taxAmount, after.total,
			after.amountPaid, after.change, breakdownJSON(groups), after.createdAt, before.sourceID)
		return err
	case "tabehodai":
		extras := 0
		if _, err := tx.Exec("DELETE FROM tabehodai_items WHERE sale_id = ?", before.sourceID); err != nil {
			return err
		}
		for _, it := range after.items {
			if it.Source != "toko" || it.Qty <= 0 {
				continue
			}
			extras += it.Subtotal
			var productID any
			if it.ProductID > 0 {
				productID = it.ProductID
			}
			if _, err := tx.Exec(
				`INSERT INTO tabehodai_items(sale_id, product_id, name, price, qty, subtotal,
					gross_subtotal, promo_enabled_snapshot, promo_qty_snapshot, promo_price_snapshot,
					promo_discount, tax_rate_type, tax_percent_snapshot)
				 VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				before.sourceID, productID, it.Name, it.Price, it.Qty, it.Subtotal,
				it.GrossSubtotal, boolInt(it.PromoEnabled), it.PromoQty, it.PromoPrice,
				it.PromoDiscount, it.TaxRateType, it.TaxPercent); err != nil {
				return err
			}
		}
		started, _ := time.Parse(time.RFC3339, after.createdAt)
		ends := started.Add(tabehodaiMinutes * time.Minute).Format(time.RFC3339)
		_, err := tx.Exec(
			`UPDATE tabehodai_sales SET people = ?, price_per_person = ?, subtotal = ?,
				extras_subtotal = ?, promo_discount = ?, tax_amount = ?, total = ?,
				amount_paid = ?, change_amount = ?, tax_breakdown_json = ?,
				started_at = ?, ends_at = ?, created_at = ? WHERE id = ?`,
			after.people, after.pricePerPerson, after.subtotal, extras, after.promoDiscount,
			after.taxAmount, after.total, after.amountPaid, after.change,
			breakdownJSON(groups), after.createdAt, ends, after.createdAt, before.sourceID)
		return err
	default: // restoran
		// Item menu: update baris lama, voided bila qty 0, insert baru.
		affectedOrders := map[int64]bool{}
		for _, it := range after.items {
			if it.Source == "menu" {
				orderID := it.OrderID
				if orderID == 0 {
					orderID = before.latestOrderID
				}
				affectedOrders[orderID] = true
				if it.ID > 0 {
					if it.Qty <= 0 {
						if _, err := tx.Exec(
							"UPDATE order_items SET line_status = 'voided' WHERE id = ?", it.ID); err != nil {
							return err
						}
					} else if _, err := tx.Exec(
						`UPDATE order_items SET menu_id = ?, name_snapshot = ?, price_snapshot = ?,
							qty = ?, note = ?, subtotal = ?, tax_rate_type = ?,
							tax_percent_snapshot = ?, line_status = 'active' WHERE id = ?`,
						it.MenuID, it.Name, it.Price, it.Qty, it.Note, it.GrossSubtotal,
						it.TaxRateType, it.TaxPercent, it.ID); err != nil {
						return err
					}
				} else if it.Qty > 0 {
					if _, err := tx.Exec(
						`INSERT INTO order_items(order_id, menu_id, name_snapshot, price_snapshot, qty,
							variants_json, note, subtotal, tax_rate_type, tax_percent_snapshot, line_status)
						 VALUES(?, ?, ?, ?, ?, '[]', ?, ?, ?, ?, 'active')`,
						orderID, it.MenuID, it.Name, it.Price, it.Qty, it.Note,
						it.GrossSubtotal, it.TaxRateType, it.TaxPercent); err != nil {
						return err
					}
				}
			}
			if it.Source == "toko" {
				if it.ID > 0 {
					if it.Qty <= 0 {
						if _, err := tx.Exec(
							`UPDATE bill_shop_items SET status = 'removed', removed_by = ?,
								removed_at = ?, remove_reason = ? WHERE id = ?`,
							actor.ID, nowStr(), "Koreksi History: "+reason, it.ID); err != nil {
							return err
						}
					} else if _, err := tx.Exec(
						`UPDATE bill_shop_items SET product_id = ?, name_snapshot = ?, price_snapshot = ?,
							qty = ?, subtotal = ?, tax_rate_type = ?, tax_percent_snapshot = ?,
							promo_enabled_snapshot = ?, promo_qty_snapshot = ?, promo_price_snapshot = ?,
							status = 'paid' WHERE id = ?`,
						it.ProductID, it.Name, it.Price, it.Qty, it.GrossSubtotal,
						it.TaxRateType, it.TaxPercent, boolInt(it.PromoEnabled),
						it.PromoQty, it.PromoPrice, it.ID); err != nil {
						return err
					}
				} else if it.Qty > 0 {
					if _, err := tx.Exec(
						`INSERT INTO bill_shop_items(table_id, bill_session_id, product_id, name_snapshot,
							price_snapshot, qty, subtotal, tax_rate_type, tax_percent_snapshot,
							tax_enabled, tax_included, promo_enabled_snapshot, promo_qty_snapshot,
							promo_price_snapshot, status, added_by, payment_id, paid_at, created_at)
						 VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'paid', ?, ?, ?, ?)`,
						before.tableID, fmt.Sprintf("koreksi-history-%d", before.sourceID),
						it.ProductID, it.Name, it.Price, it.Qty, it.GrossSubtotal,
						it.TaxRateType, it.TaxPercent, boolInt(before.taxEnabled),
						boolInt(before.taxIncluded), boolInt(it.PromoEnabled), it.PromoQty,
						it.PromoPrice, actor.ID, before.sourceID, after.createdAt, nowStr()); err != nil {
						return err
					}
				}
			}
		}
		// Order-order pembayaran ini dihitung ulang dari item menu
		// aktifnya; tanggal lunas mengikuti tanggal koreksi.
		orderIDs := []int64{}
		rows, err := tx.Query("SELECT id FROM orders WHERE payment_id = ?", before.sourceID)
		if err == nil {
			for rows.Next() {
				var id int64
				if rows.Scan(&id) == nil {
					orderIDs = append(orderIDs, id)
				}
			}
			rows.Close()
		}
		if len(orderIDs) == 0 {
			orderIDs = []int64{before.latestOrderID}
		}
		for _, orderID := range orderIDs {
			affectedOrders[orderID] = true
		}
		// cfg dibaca sebelum transaksi: membaca s.DB di dalam tx
		// akan deadlock karena pool SQLite hanya satu koneksi.
		for orderID := range affectedOrders {
			if err := s.recalcPaidOrderTx(tx, orderID, cfg); err != nil {
				return err
			}
			if _, err := tx.Exec("UPDATE orders SET paid_at = ? WHERE id = ?", after.createdAt, orderID); err != nil {
				return err
			}
		}
		_, err = tx.Exec(
			`UPDATE payments SET subtotal = ?, promo_discount = ?, tax_amount = ?, total = ?,
				amount_paid = ?, change_amount = ?, tax_breakdown_json = ?, created_at = ?
			 WHERE id = ?`,
			after.subtotal, after.promoDiscount, after.taxAmount, after.total,
			after.amountPaid, after.change, breakdownJSON(groups), after.createdAt, before.sourceID)
		return err
	}
}

// recalcPaidOrderTx seperti recalcOrderTx tetapi untuk order lunas
// yang dikoreksi admin lewat History.
func (s *Server) recalcPaidOrderTx(tx txQueryer, orderID int64, cfg taxConfig) error {
	var taxPercent, taxEnabledInt, taxAmount, total, subtotal, taxIncludedInt int
	var breakdownRaw string
	err := tx.QueryRow(
		`SELECT subtotal, tax_percent, tax_enabled, tax_amount, total, tax_breakdown_json, tax_included
		 FROM orders WHERE id = ?`, orderID).
		Scan(&subtotal, &taxPercent, &taxEnabledInt, &taxAmount, &total, &breakdownRaw, &taxIncludedInt)
	if err != nil {
		return err
	}
	included := taxIncludedInt == 1 || (taxAmount > 0 && total == subtotal)
	groups := parseBreakdown(breakdownRaw)
	rows, err := tx.Query(
		`SELECT subtotal, tax_rate_type, tax_percent_snapshot FROM order_items
		 WHERE order_id = ? AND line_status = 'active' ORDER BY id`, orderID)
	if err != nil {
		return err
	}
	parts := []db.TaxGroup{}
	newSubtotal := 0
	for rows.Next() {
		var lineSubtotal, snapshot int
		var rateType string
		if err := rows.Scan(&lineSubtotal, &rateType, &snapshot); err != nil {
			rows.Close()
			return err
		}
		percent := snapshot
		if percent == 0 {
			percent = percentForRateFromBreakdown(groups, rateType)
		}
		if percent == 0 {
			percent = cfg.percentFor(rateType)
		}
		parts = append(parts, db.TaxGroup{RateType: rateType, Percent: percent, Subtotal: lineSubtotal})
		newSubtotal += lineSubtotal
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	newGroups, newTax, newTotal := db.CalcTaxGroups(parts, taxEnabledInt == 1, !included)
	_, err = tx.Exec(
		`UPDATE orders SET subtotal = ?, tax_amount = ?, total = ?, tax_breakdown_json = ?, tax_included = ?
		 WHERE id = ?`,
		newSubtotal, newTax, newTotal, breakdownJSON(newGroups), boolInt(included), orderID)
	return err
}
