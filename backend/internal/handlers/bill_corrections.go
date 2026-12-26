package handlers

// Edit Tagihan kasir/admin (tanpa PIN), migrasi 010.
//
// Tiga aksi, semuanya hanya untuk tagihan meja yang belum lunas
// (order baru/dimasak/siap), semuanya tercatat di bill_corrections
// (siapa/kapan/alasan/old/new/delta/before-after) dan semuanya
// anti-dobel dengan idempotency_key + hash payload:
//   - replace_item:     tukar order_item aktif ke menu yang disajikan.
//                       Item lama line_status='voided' (tidak dihapus),
//                       item baru aktif, total order dihitung ulang dari
//                       item aktif saja. Alasan wajib.
//   - add_shop_item:    tambah barang toko ke tagihan meja aktif.
//                       Stok toko TIDAK berkurang di sini; stok hanya
//                       berkurang atomik saat PayBill.
//   - remove_shop_item: hapus barang toko sebelum bayar, status
//                       'removed' + audit aktor, tidak dihapus.
//
// Sesi tagihan: tables.bill_session_id menandai tagihan meja yang
// sedang berjalan, supaya barang toko/koreksi tamu sebelumnya tidak
// bocor ke tagihan tamu berikutnya di meja yang sama. Sesi dibuat
// malas (lazy) pada aksi edit pertama, dibersihkan saat lunas atau
// saat order aktif terakhir dibatalkan. Saat lunas, payment_id
// distempel ke bill_shop_items dan bill_corrections sesi itu,
// supaya HistoryDetail bisa menampilkannya lagi.

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"unicode/utf8"

	"salira-backend/internal/db"
)

// BillShopItem adalah barang toko yang digabung ke tagihan meja.
type BillShopItem struct {
	ID                int64   `json:"id"`
	TableID           int64   `json:"table_id"`
	ProductID         int64   `json:"product_id"`
	Name              string  `json:"name"`
	Price             int     `json:"price"`
	Qty               int     `json:"qty"`
	Subtotal          int     `json:"subtotal"`
	TaxRateType       string  `json:"tax_rate_type"`
	TaxPercent        int     `json:"tax_percent"`
	TaxEnabled        bool    `json:"tax_enabled"`
	TaxIncluded       bool    `json:"tax_included"`
	PromoEnabled      bool    `json:"promo_enabled"`
	PromoQty          int     `json:"promo_qty"`
	PromoPrice        int     `json:"promo_price"`
	Status            string  `json:"status"` // active | removed | paid
	AddedBy           *int64  `json:"added_by"`
	AddedByUsername   string  `json:"added_by_username"`
	RemovedBy         *int64  `json:"removed_by"`
	RemovedByUsername string  `json:"removed_by_username"`
	RemovedAt         *string `json:"removed_at"`
	RemoveReason      string  `json:"remove_reason"`
	PaymentID         *int64  `json:"payment_id"`
	CreatedAt         string  `json:"created_at"`
	PaidAt            *string `json:"paid_at"`
}

// BillCorrection adalah satu baris audit Edit Tagihan.
type BillCorrection struct {
	ID              int64  `json:"id"`
	TableID         int64  `json:"table_id"`
	OrderID         *int64 `json:"order_id"`
	PaymentID       *int64 `json:"payment_id"`
	Action          string `json:"action"` // replace_item | add_shop_item | remove_shop_item
	ActorID         *int64 `json:"actor_id"`
	ActorUsername   string `json:"actor_username"`
	ActorName       string `json:"actor_name"` // alias ActorUsername
	Reason          string `json:"reason"`
	OldOrderItemID  *int64 `json:"old_order_item_id"`
	NewOrderItemID  *int64 `json:"new_order_item_id"`
	BillShopItemID  *int64 `json:"bill_shop_item_id"`
	ProductID       *int64 `json:"product_id"`
	OldName         string `json:"old_name"`
	OldQty          int    `json:"old_qty"`
	OldPrice        int    `json:"old_price"`
	OldSubtotal     int    `json:"old_subtotal"`
	NewName         string `json:"new_name"`
	NewQty          int    `json:"new_qty"`
	NewPrice        int    `json:"new_price"`
	NewSubtotal     int    `json:"new_subtotal"`
	DeltaSubtotal   int    `json:"delta_subtotal"`
	DeltaTotal      int    `json:"delta_total"`
	Delta           int    `json:"delta"` // alias DeltaSubtotal
	BeforeSubtotal  int    `json:"before_subtotal"`
	BeforeTaxAmount int    `json:"before_tax_amount"`
	BeforeTotal     int    `json:"before_total"`
	AfterSubtotal   int    `json:"after_subtotal"`
	AfterTaxAmount  int    `json:"after_tax_amount"`
	AfterTotal      int    `json:"after_total"`
	CreatedAt       string `json:"created_at"`
}

type httpError struct {
	status int
	msg    string
}

func (e *httpError) Error() string { return e.msg }

func badRequest(msg string) error  { return &httpError{http.StatusBadRequest, msg} }
func conflictErr(msg string) error { return &httpError{http.StatusConflict, msg} }
func notFoundErr(msg string) error { return &httpError{http.StatusNotFound, msg} }

// txQueryer: *sql.Tx (baca + tulis di dalam satu transaksi).
type txQueryer interface {
	QueryRow(query string, args ...any) *sql.Row
	Query(query string, args ...any) (*sql.Rows, error)
	Exec(query string, args ...any) (sql.Result, error)
}

const billShopItemCols = `b.id, b.table_id, b.product_id, b.name_snapshot, b.price_snapshot,
	b.qty, b.subtotal, b.tax_rate_type, b.tax_percent_snapshot, b.tax_enabled, b.tax_included,
	b.promo_enabled_snapshot, b.promo_qty_snapshot, b.promo_price_snapshot,
	b.status, b.added_by, COALESCE(au.username, ''), b.removed_by, COALESCE(ru.username, ''),
	b.removed_at, b.remove_reason, b.payment_id, b.created_at, b.paid_at`

const billShopItemFrom = ` FROM bill_shop_items b
	LEFT JOIN users au ON au.id = b.added_by
	LEFT JOIN users ru ON ru.id = b.removed_by`

func scanBillShopItems(rows *sql.Rows) []BillShopItem {
	items := []BillShopItem{}
	for rows.Next() {
		var it BillShopItem
		var enabled, included, promoEnabled int
		if err := rows.Scan(&it.ID, &it.TableID, &it.ProductID, &it.Name, &it.Price,
			&it.Qty, &it.Subtotal, &it.TaxRateType, &it.TaxPercent, &enabled, &included,
			&promoEnabled, &it.PromoQty, &it.PromoPrice,
			&it.Status, &it.AddedBy, &it.AddedByUsername, &it.RemovedBy, &it.RemovedByUsername,
			&it.RemovedAt, &it.RemoveReason, &it.PaymentID, &it.CreatedAt, &it.PaidAt); err != nil {
			continue
		}
		it.TaxEnabled = enabled == 1
		it.TaxIncluded = included == 1
		it.PromoEnabled = promoEnabled == 1
		items = append(items, it)
	}
	return items
}

func loadBillShopItemsQ(q queryer, where string, args ...any) []BillShopItem {
	rows, err := q.Query("SELECT "+billShopItemCols+billShopItemFrom+where+" ORDER BY b.id", args...)
	if err != nil {
		return []BillShopItem{}
	}
	defer rows.Close()
	return scanBillShopItems(rows)
}

const billCorrectionCols = `id, table_id, order_id, payment_id, action, actor_id, actor_username,
	reason, old_order_item_id, new_order_item_id, bill_shop_item_id, product_id,
	old_name, old_qty, old_price, old_subtotal, new_name, new_qty, new_price, new_subtotal,
	delta_subtotal, delta_total, before_subtotal, before_tax_amount, before_total,
	after_subtotal, after_tax_amount, after_total, created_at`

func loadBillCorrectionsQ(q queryer, where string, args ...any) []BillCorrection {
	rows, err := q.Query("SELECT "+billCorrectionCols+" FROM bill_corrections"+where+" ORDER BY id", args...)
	if err != nil {
		return []BillCorrection{}
	}
	defer rows.Close()
	out := []BillCorrection{}
	for rows.Next() {
		var c BillCorrection
		if err := rows.Scan(&c.ID, &c.TableID, &c.OrderID, &c.PaymentID, &c.Action, &c.ActorID,
			&c.ActorUsername, &c.Reason, &c.OldOrderItemID, &c.NewOrderItemID, &c.BillShopItemID,
			&c.ProductID, &c.OldName, &c.OldQty, &c.OldPrice, &c.OldSubtotal, &c.NewName,
			&c.NewQty, &c.NewPrice, &c.NewSubtotal, &c.DeltaSubtotal, &c.DeltaTotal,
			&c.BeforeSubtotal, &c.BeforeTaxAmount, &c.BeforeTotal, &c.AfterSubtotal,
			&c.AfterTaxAmount, &c.AfterTotal, &c.CreatedAt); err != nil {
			continue
		}
		c.ActorName = c.ActorUsername
		c.Delta = c.DeltaSubtotal
		out = append(out, c)
	}
	return out
}

// currentBillSessionQ membaca sesi tagihan meja ("" kalau belum ada).
func currentBillSessionQ(q queryer, tableID int64) string {
	var session sql.NullString
	if err := q.QueryRow("SELECT bill_session_id FROM tables WHERE id = ?", tableID).Scan(&session); err != nil {
		return ""
	}
	return session.String
}

func newBillSessionID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("sesi-%d", len(b))
	}
	return hex.EncodeToString(b)
}

// ensureBillSessionTx membuat sesi tagihan kalau meja belum punya.
// Dipanggil di dalam transaksi aksi edit pertama pada tagihan itu.
func ensureBillSessionTx(tx txQueryer, tableID int64) (string, error) {
	if session := currentBillSessionQ(tx, tableID); session != "" {
		return session, nil
	}
	session := newBillSessionID()
	res, err := tx.Exec("UPDATE tables SET bill_session_id = ? WHERE id = ? AND bill_session_id IS NULL", session, tableID)
	if err != nil {
		return "", err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return currentBillSessionQ(tx, tableID), nil
	}
	return session, nil
}

func activeOrderCountQ(q queryer, tableID int64) int {
	var n int
	_ = q.QueryRow("SELECT COUNT(*) FROM orders WHERE table_id = ? AND status IN ('baru','dimasak','siap')", tableID).Scan(&n)
	return n
}

// percentForRateFromBreakdown mengambil persen snapshot satu jenis
// tarif dari rincian pajak tersimpan; 0 kalau tidak ada di rincian.
func percentForRateFromBreakdown(groups []db.TaxGroup, rateType string) int {
	for _, g := range groups {
		if g.RateType == rateType && g.Percent > 0 {
			return g.Percent
		}
	}
	return 0
}

// recalcOrderTx menghitung ulang subtotal/pajak/total satu order dari
// item AKTIF saja (item voided tidak dihitung), memakai snapshot
// pajak order itu sendiri (persen per tarif, mode, enabled), bukan
// pengaturan Admin saat ini. Dipanggil sesudah tukar item.
func (s *Server) recalcOrderTx(tx txQueryer, orderID int64, cfg taxConfig) error {
	var subtotal, taxPercent, taxEnabledInt, taxAmount, total, taxIncludedInt int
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
	percentFor := func(rateType string, snapshot int) int {
		if snapshot > 0 {
			return snapshot
		}
		if p := percentForRateFromBreakdown(groups, rateType); p > 0 {
			return p
		}
		if rateType == "reduced" {
			return cfg.ReducedPercent
		}
		if taxPercent > 0 {
			return taxPercent
		}
		return cfg.Percent
	}
	rows, err := tx.Query(
		`SELECT subtotal, tax_rate_type, tax_percent_snapshot FROM order_items
		 WHERE order_id = ? AND line_status = 'active' ORDER BY id`, orderID)
	if err != nil {
		return err
	}
	parts := []db.TaxGroup{}
	for rows.Next() {
		var lineSubtotal, snapshot int
		var rateType string
		if err := rows.Scan(&lineSubtotal, &rateType, &snapshot); err != nil {
			rows.Close()
			return err
		}
		parts = append(parts, db.TaxGroup{
			RateType: rateType, Percent: percentFor(rateType, snapshot), Subtotal: lineSubtotal,
		})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	newGroups, newTax, newTotal := db.CalcTaxGroups(parts, taxEnabledInt == 1, !included)
	newSubtotal := 0
	for _, p := range parts {
		newSubtotal += p.Subtotal
	}
	res, err := tx.Exec(
		`UPDATE orders SET subtotal = ?, tax_amount = ?, total = ?, tax_breakdown_json = ?, tax_included = ?
		 WHERE id = ? AND status IN ('baru','dimasak','siap')`,
		newSubtotal, newTax, newTotal, breakdownJSON(newGroups), boolInt(included), orderID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return conflictErr("tagihan sudah lunas atau dibatalkan, tidak bisa diedit")
	}
	return nil
}

// billTotals adalah snapshot angka tagihan untuk audit satu baris.
// Pada tambah banyak barang toko, tiap barang mendapat before/after
// berurutan supaya selisih per barang tetap benar, bukan selisih
// seluruh batch yang diulang di setiap baris audit.
type billTotals struct {
	subtotal  int
	taxAmount int
	total     int
}

func totalsOf(bill *Bill) *billTotals {
	if bill == nil {
		return nil
	}
	return &billTotals{subtotal: bill.Subtotal, taxAmount: bill.TaxAmount, total: bill.Total}
}

// correctionDraft adalah isi audit yang diisi aksi edit; before/after/
// delta diisi kerangka executeBillCorrection dari tagihan meja, kecuali
// aksi batch yang mengisi before/after berurutan per baris.
type correctionDraft struct {
	orderID        *int64
	oldOrderItemID *int64
	newOrderItemID *int64
	billShopItemID *int64
	productID      *int64
	oldName        string
	oldQty         int
	oldPrice       int
	oldSubtotal    int
	newName        string
	newQty         int
	newPrice       int
	newSubtotal    int
	before         *billTotals
	after          *billTotals
}

func ptrID(id int64) *int64 { return &id }

// existingCorrectionResponse mengembalikan jawaban tersimpan untuk
// kunci anti-dobel ini. mismatch=true berarti kunci sama, payload beda.
func (s *Server) existingCorrectionResponse(key, hash string) (map[string]any, bool, bool) {
	var storedHash, responseJSON string
	err := s.DB.QueryRow(
		"SELECT idempotency_hash, response_json FROM bill_corrections WHERE idempotency_key = ?", key).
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

// executeBillCorrection adalah bentuk satu baris dari
// executeBillCorrections (tukar item, hapus barang toko, dan tambah
// satu barang toko lama).
func (s *Server) executeBillCorrection(
	w http.ResponseWriter, r *http.Request, tableID int64, anchorStatus string,
	action, idemKey, hash, reason string, successStatus int,
	apply func(tx txQueryer, session string, before *Bill) (*correctionDraft, error),
) {
	s.executeBillCorrections(w, r, tableID, anchorStatus, action, idemKey, hash, reason, successStatus,
		func(tx txQueryer, session string, before *Bill) ([]*correctionDraft, error) {
			draft, err := apply(tx, session, before)
			if err != nil {
				return nil, err
			}
			return []*correctionDraft{draft}, nil
		})
}

// executeBillCorrections kerangka bersama aksi Edit Tagihan:
// anti-dobel dulu (replay tetap dijawab walau tagihan sudah lunas),
// lalu kunci tagihan lunas/batal, hitung before, jalankan aksi,
// hitung after, tulis audit per baris + snapshot jawaban, commit,
// publish SSE. Semua baris batch berada dalam SATU transaksi: satu
// barang gagal berarti tidak ada barang lain yang ikut masuk.
// anchorStatus adalah status order pemilik bill_code di URL ("" untuk
// route meja): kode lama yang sudah lunas tidak boleh mengedit
// tagihan tamu berikutnya di meja yang sama.
func (s *Server) executeBillCorrections(
	w http.ResponseWriter, r *http.Request, tableID int64, anchorStatus string,
	action, idemKey, hash, reason string, successStatus int,
	apply func(tx txQueryer, session string, before *Bill) ([]*correctionDraft, error),
) {
	if existing, ok, mismatch := s.existingCorrectionResponse(idemKey, hash); mismatch {
		writeError(w, http.StatusConflict, idemPayloadMismatchMsg)
		return
	} else if ok {
		writeJSON(w, successStatus, existing)
		return
	}
	if anchorStatus != "" && anchorStatus != "baru" && anchorStatus != "dimasak" && anchorStatus != "siap" {
		writeError(w, http.StatusConflict, "tagihan sudah lunas atau dibatalkan, tidak bisa diedit")
		return
	}

	tx, err := s.DB.Begin()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "gagal memulai transaksi")
		return
	}
	defer tx.Rollback()

	if activeOrderCountQ(tx, tableID) == 0 {
		writeError(w, http.StatusConflict, "tagihan sudah lunas atau dibatalkan, tidak bisa diedit")
		return
	}
	session, err := ensureBillSessionTx(tx, tableID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "gagal menyiapkan sesi tagihan")
		return
	}
	before, err := s.computeBillQ(tx, tableID)
	if err != nil {
		writeError(w, http.StatusConflict, "tidak ada tagihan belum dibayar di meja ini")
		return
	}
	drafts, err := apply(tx, session, before)
	if err != nil {
		if he, ok := err.(*httpError); ok {
			writeError(w, he.status, he.msg)
		} else {
			writeError(w, http.StatusInternalServerError, "gagal mengedit tagihan")
		}
		return
	}
	if len(drafts) == 0 {
		writeError(w, http.StatusBadRequest, "tidak ada perubahan tagihan")
		return
	}
	after, err := s.computeBillQ(tx, tableID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "gagal menghitung tagihan")
		return
	}
	actor := currentUser(r)
	correctionIDs := make([]int64, 0, len(drafts))
	for i, draft := range drafts {
		rowBefore := draft.before
		if rowBefore == nil {
			rowBefore = totalsOf(before)
		}
		rowAfter := draft.after
		if rowAfter == nil {
			rowAfter = totalsOf(after)
		}
		// Baris pertama membawa kunci anti-dobel utama + snapshot
		// jawaban. Baris batch berikutnya tidak membawa kunci
		// sendiri: replay dikenali dari baris pertama dan seluruh
		// batch tidak pernah masuk dua kali.
		var rowKey any = idemKey
		if i > 0 {
			rowKey = nil
		}
		res, err := tx.Exec(
			`INSERT INTO bill_corrections(table_id, bill_session_id, order_id, action, actor_id, actor_username,
				reason, old_order_item_id, new_order_item_id, bill_shop_item_id, product_id,
				old_name, old_qty, old_price, old_subtotal, new_name, new_qty, new_price, new_subtotal,
				delta_subtotal, delta_total, before_subtotal, before_tax_amount, before_total,
				after_subtotal, after_tax_amount, after_total, idempotency_key, idempotency_hash, created_at)
			 VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			tableID, session, draft.orderID, action, actor.ID, actor.Username, reason,
			draft.oldOrderItemID, draft.newOrderItemID, draft.billShopItemID, draft.productID,
			draft.oldName, draft.oldQty, draft.oldPrice, draft.oldSubtotal,
			draft.newName, draft.newQty, draft.newPrice, draft.newSubtotal,
			rowAfter.subtotal-rowBefore.subtotal, rowAfter.total-rowBefore.total,
			rowBefore.subtotal, rowBefore.taxAmount, rowBefore.total,
			rowAfter.subtotal, rowAfter.taxAmount, rowAfter.total,
			rowKey, hash, nowStr())
		if err != nil {
			if isUniqueErr(err) {
				// Request bersamaan dengan kunci yang sama sudah
				// tercatat: batalkan transaksi ini, jawab yang lama.
				_ = tx.Rollback()
				if existing, ok, mismatch := s.existingCorrectionResponse(idemKey, hash); mismatch {
					writeError(w, http.StatusConflict, idemPayloadMismatchMsg)
					return
				} else if ok {
					writeJSON(w, successStatus, existing)
					return
				}
			}
			writeError(w, http.StatusInternalServerError, "gagal menyimpan audit koreksi")
			return
		}
		correctionID, _ := res.LastInsertId()
		correctionIDs = append(correctionIDs, correctionID)
	}

	final, err := s.computeBillQ(tx, tableID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "gagal menghitung tagihan")
		return
	}
	correctionsAdded := make([]*BillCorrection, 0, len(correctionIDs))
	for _, correctionID := range correctionIDs {
		for i := range final.Corrections {
			if final.Corrections[i].ID == correctionID {
				correctionsAdded = append(correctionsAdded, &final.Corrections[i])
				break
			}
		}
	}
	var correction *BillCorrection
	if len(correctionsAdded) > 0 {
		correction = correctionsAdded[0]
	}
	billJSON, _ := json.Marshal(final)
	resp := map[string]any{}
	_ = json.Unmarshal(billJSON, &resp)
	resp["correction"] = correction
	resp["corrections_added"] = correctionsAdded
	resp["duplicate"] = false
	snapshot, _ := json.Marshal(resp)
	if _, err := tx.Exec("UPDATE bill_corrections SET response_json = ? WHERE id = ?", string(snapshot), correctionIDs[0]); err != nil {
		writeError(w, http.StatusInternalServerError, "gagal menyimpan audit koreksi")
		return
	}
	if err := tx.Commit(); err != nil {
		writeError(w, http.StatusInternalServerError, "gagal menyimpan koreksi tagihan")
		return
	}
	s.Broker.Publish("bill_updated", final)
	if len(drafts) > 0 && drafts[0].orderID != nil {
		if o, err := s.getOrder(*drafts[0].orderID); err == nil {
			o.RoutingMode = s.routingMode()
			if action == "add_menu_item" {
				// Makanan tambahan = order baru: dapur/kasir menerima
				// seperti pesanan masuk (bunyi + tiket antrean kasir).
				s.Broker.Publish("order_created", o)
			} else if action == "replace_item" || action == "remove_item" {
				// Dapur diberi tahu item ditukar/dihapus (void).
				s.Broker.Publish("order_status", o)
			}
		}
	}
	writeJSON(w, successStatus, resp)
}

// resolveBillTableCode mencari meja + status order pemilik bill_code,
// termasuk yang sudah lunas (untuk replay anti-dobel sesudah bayar).
func (s *Server) resolveBillTableCode(w http.ResponseWriter, r *http.Request) (int64, string, bool) {
	code := r.PathValue("bill_code")
	var tableID int64
	var status string
	err := s.DB.QueryRow("SELECT table_id, status FROM orders WHERE bill_code = ?", code).Scan(&tableID, &status)
	if err == sql.ErrNoRows {
		writeError(w, http.StatusNotFound, "kode tagihan tidak ditemukan")
		return 0, "", false
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, "gagal membaca tagihan")
		return 0, "", false
	}
	return tableID, status, true
}

func (s *Server) resolveBillTableID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := pathID(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "id meja tidak valid")
		return 0, false
	}
	var exists int
	if err := s.DB.QueryRow("SELECT COUNT(*) FROM tables WHERE id = ?", id).Scan(&exists); err != nil || exists == 0 {
		writeError(w, http.StatusNotFound, "meja tidak ditemukan")
		return 0, false
	}
	return id, true
}

func validReason(reason string, required bool) (string, string) {
	reason = strings.TrimSpace(reason)
	if required && reason == "" {
		return "", "alasan koreksi wajib diisi"
	}
	if utf8.RuneCountInString(reason) > 500 {
		return "", "alasan koreksi terlalu panjang, maks 500 karakter"
	}
	return reason, ""
}

// --- Tukar item menu ---

type replaceBillItemBody struct {
	OrderItemID      int64   `json:"order_item_id"`
	NewMenuID        int64   `json:"new_menu_id"`
	Qty              int     `json:"qty"`
	Reason           string  `json:"reason"`
	Note             *string `json:"note"`
	VariantOptionIDs []int64 `json:"variant_option_ids"`
	Variants         []struct {
		OptionID int64 `json:"option_id"`
	} `json:"variants"`
	IdemKey string `json:"idempotency_key"`
}

func (b replaceBillItemBody) optionIDs() []int64 {
	ids := append([]int64{}, b.VariantOptionIDs...)
	for _, v := range b.Variants {
		if v.OptionID != 0 {
			ids = append(ids, v.OptionID)
		}
	}
	return ids
}

// POST /api/tables/{id}/bill/corrections — staf.
// POST /api/bills/{bill_code}/corrections — staf.
// Body: {order_item_id, new_menu_id, qty, reason, idempotency_key,
// note?, variant_option_ids?}. Tanpa PIN.
func (s *Server) ReplaceBillItemByTable(w http.ResponseWriter, r *http.Request) {
	if tableID, ok := s.resolveBillTableID(w, r); ok {
		s.replaceBillItem(w, r, tableID, "", 0, 0)
	}
}

func (s *Server) ReplaceBillItemByCode(w http.ResponseWriter, r *http.Request) {
	if tableID, status, ok := s.resolveBillTableCode(w, r); ok {
		s.replaceBillItem(w, r, tableID, status, 0, 0)
	}
}

// CorrectOrderItem: POST /api/orders/{id}/items/{item_id}/correct —
// staf. Bentuk route yang dipakai layar Kasir; body sama tanpa
// order_item_id (id item dari URL): {new_menu_id, qty, reason,
// idempotency_key}. Jawaban sama: Bill terbaru di level atas.
func (s *Server) CorrectOrderItem(w http.ResponseWriter, r *http.Request) {
	orderID, err := pathID(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "id pesanan tidak valid")
		return
	}
	itemID, err := pathID(r, "item_id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "id item tidak valid")
		return
	}
	var tableID int64
	var status string
	if err := s.DB.QueryRow("SELECT table_id, status FROM orders WHERE id = ?", orderID).Scan(&tableID, &status); err == sql.ErrNoRows {
		writeError(w, http.StatusNotFound, "pesanan tidak ditemukan")
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, "gagal membaca pesanan")
		return
	}
	s.replaceBillItem(w, r, tableID, status, orderID, itemID)
}

func (s *Server) replaceBillItem(w http.ResponseWriter, r *http.Request, tableID int64, anchorStatus string, pathOrderID, pathItemID int64) {
	var body replaceBillItemBody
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
	if pathItemID > 0 {
		body.OrderItemID = pathItemID
	}
	if body.OrderItemID <= 0 || body.NewMenuID <= 0 {
		writeError(w, http.StatusBadRequest, "order_item_id dan new_menu_id wajib diisi")
		return
	}
	if body.Qty <= 0 || body.Qty > 99 {
		writeError(w, http.StatusBadRequest, "qty harus 1-99")
		return
	}
	if body.Note != nil && utf8.RuneCountInString(*body.Note) > 200 {
		writeError(w, http.StatusBadRequest, "catatan item terlalu panjang, maks 200 karakter")
		return
	}
	optionIDs := body.optionIDs()
	hash := payloadHash(map[string]any{
		"action": "replace_item", "table_id": tableID,
		"order_item_id": body.OrderItemID, "new_menu_id": body.NewMenuID,
		"qty": body.Qty, "reason": reason, "note": body.Note, "options": optionIDs,
	})
	// Pajak dibaca sebelum transaksi (koneksi SQLite hanya satu);
	// hanya dipakai sebagai cadangan persen tarif yang belum ada di
	// snapshot order, bukan mengganti snapshot order.
	cfg := s.taxConfig()

	s.executeBillCorrection(w, r, tableID, anchorStatus, "replace_item", body.IdemKey, hash, reason,
		http.StatusCreated,
		func(tx txQueryer, session string, before *Bill) (*correctionDraft, error) {
			var old struct {
				orderID     int64
				menuID      int64
				name        string
				price       int
				qty         int
				note        string
				subtotal    int
				lineStatus  string
				orderStatus string
				orderTable  int64
				taxPercent  int
				breakdown   string
			}
			err := tx.QueryRow(
				`SELECT oi.order_id, oi.menu_id, oi.name_snapshot, oi.price_snapshot, oi.qty,
					oi.note, oi.subtotal, oi.line_status, o.status, o.table_id, o.tax_percent, o.tax_breakdown_json
				 FROM order_items oi JOIN orders o ON o.id = oi.order_id WHERE oi.id = ?`, body.OrderItemID).
				Scan(&old.orderID, &old.menuID, &old.name, &old.price, &old.qty, &old.note,
					&old.subtotal, &old.lineStatus, &old.orderStatus, &old.orderTable,
					&old.taxPercent, &old.breakdown)
			if err == sql.ErrNoRows || (err == nil && old.orderTable != tableID) ||
				(err == nil && pathOrderID > 0 && old.orderID != pathOrderID) {
				return nil, notFoundErr("item pesanan tidak ditemukan di tagihan meja ini")
			}
			if err != nil {
				return nil, err
			}
			if old.orderStatus != "baru" && old.orderStatus != "dimasak" && old.orderStatus != "siap" {
				return nil, conflictErr("tagihan sudah lunas atau dibatalkan, tidak bisa diedit")
			}
			if old.lineStatus != "active" {
				return nil, conflictErr("item ini sudah dibatalkan/ditukar sebelumnya")
			}

			var menu struct {
				name     string
				price    int
				active   int
				rateType string
			}
			err = tx.QueryRow("SELECT name, price, is_active, tax_rate_type FROM menu_items WHERE id = ?", body.NewMenuID).
				Scan(&menu.name, &menu.price, &menu.active, &menu.rateType)
			if err == sql.ErrNoRows {
				return nil, badRequest("menu pengganti tidak ditemukan")
			}
			if err != nil {
				return nil, err
			}
			if menu.active != 1 {
				return nil, badRequest(fmt.Sprintf("menu %s sedang tidak disajikan", menu.name))
			}

			// Varian menu pengganti: harga satuan = harga menu +
			// delta opsi, validasi sama seperti checkout.
			unitPrice := menu.price
			variantList := []map[string]any{}
			seenOption := map[int64]bool{}
			seenGroup := map[int64]bool{}
			for _, optID := range optionIDs {
				if seenOption[optID] {
					continue
				}
				seenOption[optID] = true
				var opt struct {
					variantID   int64
					variantName string
					optionName  string
					delta       int
					menuID      int64
				}
				err := tx.QueryRow(
					`SELECT v.id, v.name, vo.name, vo.price_delta, v.menu_id
					 FROM variant_options vo JOIN variants v ON v.id = vo.variant_id
					 WHERE vo.id = ?`, optID).
					Scan(&opt.variantID, &opt.variantName, &opt.optionName, &opt.delta, &opt.menuID)
				if err == sql.ErrNoRows {
					return nil, badRequest(fmt.Sprintf("varian tidak ditemukan (option id %d)", optID))
				}
				if err != nil {
					return nil, err
				}
				if opt.menuID != body.NewMenuID {
					return nil, badRequest(fmt.Sprintf("varian %s bukan varian dari %s", opt.optionName, menu.name))
				}
				if seenGroup[opt.variantID] {
					return nil, badRequest(fmt.Sprintf("varian %s hanya boleh dipilih satu", opt.variantName))
				}
				seenGroup[opt.variantID] = true
				unitPrice += opt.delta
				variantList = append(variantList, map[string]any{
					"variant": opt.variantName, "option": opt.optionName, "price_delta": opt.delta,
				})
			}
			if unitPrice < 0 {
				return nil, badRequest(fmt.Sprintf("varian membuat harga %s negatif", menu.name))
			}

			// Stok menu ditukar atomik: stok item lama kembali,
			// stok menu pengganti berkurang (hanya yang dilacak).
			if _, err := tx.Exec(
				"UPDATE menu_items SET stock = stock + ? WHERE id = ? AND stock >= 0",
				old.qty, old.menuID); err != nil {
				return nil, err
			}
			res, err := tx.Exec(
				"UPDATE menu_items SET stock = CASE WHEN stock < 0 THEN stock ELSE stock - ? END WHERE id = ? AND (stock < 0 OR stock >= ?)",
				body.Qty, body.NewMenuID, body.Qty)
			if err != nil {
				return nil, err
			}
			if n, _ := res.RowsAffected(); n == 0 {
				return nil, badRequest(fmt.Sprintf("stok %s tidak cukup untuk qty %d", menu.name, body.Qty))
			}

			// Item lama dibatalkan, tidak dihapus.
			res, err = tx.Exec(
				"UPDATE order_items SET line_status = 'voided' WHERE id = ? AND line_status = 'active'",
				body.OrderItemID)
			if err != nil {
				return nil, err
			}
			if n, _ := res.RowsAffected(); n == 0 {
				return nil, conflictErr("item ini sudah dibatalkan/ditukar sebelumnya")
			}

			note := old.note
			if body.Note != nil {
				note = *body.Note
			}
			percent := percentForRateFromBreakdown(parseBreakdown(old.breakdown), menu.rateType)
			if percent == 0 {
				if menu.rateType == "reduced" {
					percent = cfg.ReducedPercent
				} else if old.taxPercent > 0 {
					percent = old.taxPercent
				} else {
					percent = cfg.Percent
				}
			}
			variantsJSON, _ := json.Marshal(variantList)
			newSubtotal := unitPrice * body.Qty
			res, err = tx.Exec(
				`INSERT INTO order_items(order_id, menu_id, name_snapshot, price_snapshot, qty,
					variants_json, note, subtotal, tax_rate_type, tax_percent_snapshot, line_status)
				 VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'active')`,
				old.orderID, body.NewMenuID, menu.name, unitPrice, body.Qty,
				string(variantsJSON), note, newSubtotal, menu.rateType, percent)
			if err != nil {
				return nil, err
			}
			newItemID, _ := res.LastInsertId()

			if err := s.recalcOrderTx(tx, old.orderID, cfg); err != nil {
				return nil, err
			}
			return &correctionDraft{
				orderID: ptrID(old.orderID), oldOrderItemID: ptrID(body.OrderItemID),
				newOrderItemID: ptrID(newItemID),
				oldName:        old.name, oldQty: old.qty, oldPrice: old.price, oldSubtotal: old.subtotal,
				newName: menu.name, newQty: body.Qty, newPrice: unitPrice, newSubtotal: newSubtotal,
			}, nil
		})
}

// --- Tambah barang toko ke tagihan meja ---

type addBillShopItemLine struct {
	ProductID int64 `json:"product_id"`
	Qty       int   `json:"qty"`
}

type addBillShopItemBody struct {
	// Bentuk lama satu barang tetap diterima.
	ProductID int64 `json:"product_id"`
	Qty       int   `json:"qty"`
	// Bentuk baru: banyak barang dipilih sekaligus, ditambah dalam
	// satu transaksi. Kasir tidak lagi harus menekan Tambah berkali-kali.
	Items   []addBillShopItemLine `json:"items"`
	Reason  string                `json:"reason"`
	IdemKey string                `json:"idempotency_key"`
}

// normalizedLines menggabungkan product_id yang sama, mengurutkan
// menurut product_id (hash anti-dobel stabil walau urutan klik beda),
// dan memvalidasi batas jumlah. Maks 100 jenis barang per batch.
func (b addBillShopItemBody) normalizedLines() ([]addBillShopItemLine, string) {
	raw := b.Items
	if len(raw) == 0 {
		raw = []addBillShopItemLine{{ProductID: b.ProductID, Qty: b.Qty}}
	} else if b.ProductID != 0 || b.Qty != 0 {
		return nil, "gunakan items saja untuk tambah banyak barang"
	}
	if len(raw) > 100 {
		return nil, "maksimal 100 jenis barang toko sekali tambah"
	}
	byProduct := map[int64]int{}
	for _, line := range raw {
		if line.ProductID <= 0 {
			return nil, "product_id wajib diisi"
		}
		if line.Qty <= 0 || line.Qty > 999 {
			return nil, "jumlah produk harus 1-999"
		}
		byProduct[line.ProductID] += line.Qty
		if byProduct[line.ProductID] > 999 {
			return nil, "jumlah produk harus 1-999"
		}
	}
	lines := make([]addBillShopItemLine, 0, len(byProduct))
	for productID, qty := range byProduct {
		lines = append(lines, addBillShopItemLine{ProductID: productID, Qty: qty})
	}
	sort.Slice(lines, func(i, j int) bool { return lines[i].ProductID < lines[j].ProductID })
	return lines, ""
}

// POST /api/tables/{id}/bill/shop-items — staf.
// POST /api/bills/{bill_code}/shop-items — staf.
// Body baru: {items:[{product_id,qty},...], idempotency_key, reason?}.
// Body lama {product_id, qty, idempotency_key, reason?} tetap diterima.
// Tanpa PIN. Semua barang masuk atomik dalam satu transaksi; stok toko
// tidak berkurang di sini, hanya saat PayBill.
func (s *Server) AddBillShopItemByTable(w http.ResponseWriter, r *http.Request) {
	if tableID, ok := s.resolveBillTableID(w, r); ok {
		s.addBillShopItem(w, r, tableID, "")
	}
}

func (s *Server) AddBillShopItemByCode(w http.ResponseWriter, r *http.Request) {
	if tableID, status, ok := s.resolveBillTableCode(w, r); ok {
		s.addBillShopItem(w, r, tableID, status)
	}
}

func (s *Server) addBillShopItem(w http.ResponseWriter, r *http.Request, tableID int64, anchorStatus string) {
	var body addBillShopItemBody
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if body.IdemKey == "" {
		writeError(w, http.StatusBadRequest, idemKeyRequiredMsg)
		return
	}
	reason, msg := validReason(body.Reason, false)
	if msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	lines, msg := body.normalizedLines()
	if msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	var hash string
	if len(lines) == 1 {
		// Hash bentuk lama dipertahankan supaya replay satu barang
		// dari sebelum update tetap dikenali sebagai duplicate.
		hash = payloadHash(map[string]any{
			"action": "add_shop_item", "table_id": tableID,
			"product_id": lines[0].ProductID, "qty": lines[0].Qty, "reason": reason,
		})
	} else {
		hash = payloadHash(map[string]any{
			"action": "add_shop_items", "table_id": tableID,
			"items": lines, "reason": reason,
		})
	}
	cfg := s.taxConfig()
	actor := currentUser(r)

	s.executeBillCorrections(w, r, tableID, anchorStatus, "add_shop_item", body.IdemKey, hash, reason,
		http.StatusCreated,
		func(tx txQueryer, session string, before *Bill) ([]*correctionDraft, error) {
			// Snapshot pajak mengikuti tagihan: mode/enabled dari
			// order terbaru, persen tarif dari rincian order itu
			// kalau ada, selain itu pengaturan Admin saat ini.
			latest := before.Orders[len(before.Orders)-1]
			drafts := make([]*correctionDraft, 0, len(lines))
			rowBefore := totalsOf(before)
			for _, line := range lines {
				var product struct {
					name         string
					price        int
					stock        int
					active       int
					rateType     string
					promoEnabled int
					promoQty     int
					promoPrice   int
				}
				err := tx.QueryRow("SELECT name, price, stock, is_active, tax_rate_type, promo_enabled, promo_qty, promo_price FROM shop_products WHERE id = ?", line.ProductID).
					Scan(&product.name, &product.price, &product.stock, &product.active, &product.rateType, &product.promoEnabled, &product.promoQty, &product.promoPrice)
				if err == sql.ErrNoRows {
					return nil, badRequest("produk toko tidak ditemukan")
				}
				if err != nil {
					return nil, err
				}
				if product.active != 1 {
					return nil, badRequest(fmt.Sprintf("produk %s sedang nonaktif", product.name))
				}
				// Cek stok saat tambah (tanpa mengurangi): total aktif
				// produk ini di tagihan tidak boleh melebihi stok.
				// Pengurangan atomiknya tetap saat PayBill, jadi meja
				// lain yang membayar duluan bisa membuat stok kurang
				// dan pembayaran meja ini ditolak utuh di sana.
				if product.stock >= 0 {
					var already int
					_ = tx.QueryRow(
						`SELECT COALESCE(SUM(qty), 0) FROM bill_shop_items
						 WHERE bill_session_id = ? AND product_id = ? AND status = 'active'`,
						session, line.ProductID).Scan(&already)
					if already+line.Qty > product.stock {
						return nil, badRequest(fmt.Sprintf("stok %s tinggal %d", product.name, product.stock-already))
					}
				}
				percent := percentForRateFromBreakdown(latest.TaxBreakdown, product.rateType)
				if percent == 0 {
					percent = cfg.percentFor(product.rateType)
				}
				subtotal := product.price * line.Qty
				res, err := tx.Exec(
					`INSERT INTO bill_shop_items(table_id, bill_session_id, product_id, name_snapshot,
						price_snapshot, qty, subtotal, tax_rate_type, tax_percent_snapshot,
						tax_enabled, tax_included, promo_enabled_snapshot, promo_qty_snapshot,
						promo_price_snapshot, status, added_by, created_at)
					 VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'active', ?, ?)`,
					tableID, session, line.ProductID, product.name, product.price, line.Qty,
					subtotal, product.rateType, percent, boolInt(latest.TaxEnabled),
					boolInt(latest.TaxIncluded), product.promoEnabled, product.promoQty,
					product.promoPrice, actor.ID, nowStr())
				if err != nil {
					return nil, err
				}
				shopItemID, _ := res.LastInsertId()
				// Hitung ulang di dalam transaksi sesudah tiap barang
				// supaya audit before/after/delta per barang berurutan
				// dan benar, termasuk pembulatan pajak per kelompok.
				current, err := s.computeBillQ(tx, tableID)
				if err != nil {
					return nil, err
				}
				rowAfter := totalsOf(current)
				drafts = append(drafts, &correctionDraft{
					orderID: ptrID(latest.ID), billShopItemID: ptrID(shopItemID),
					productID: ptrID(line.ProductID),
					newName:   product.name, newQty: line.Qty, newPrice: product.price, newSubtotal: subtotal,
					before: rowBefore, after: rowAfter,
				})
				rowBefore = rowAfter
			}
			return drafts, nil
		})
}

// --- Hapus barang toko dari tagihan meja ---

type removeBillShopItemBody struct {
	Reason  string `json:"reason"`
	IdemKey string `json:"idempotency_key"`
}

// DELETE /api/tables/{id}/bill/shop-items/{item_id} — staf.
// POST /api/tables/{id}/bill/shop-items/{item_id}/remove — staf.
// POST /api/bills/{bill_code}/shop-items/{item_id}/remove — staf.
// Body: {idempotency_key, reason} (alasan wajib). Tanpa PIN. Status menjadi
// 'removed' + audit aktor; baris tidak dihapus, stok tidak berubah
// (stok memang belum berkurang sebelum bayar).
func (s *Server) RemoveBillShopItemByTable(w http.ResponseWriter, r *http.Request) {
	if tableID, ok := s.resolveBillTableID(w, r); ok {
		s.removeBillShopItem(w, r, tableID, "")
	}
}

func (s *Server) RemoveBillShopItemByCode(w http.ResponseWriter, r *http.Request) {
	if tableID, status, ok := s.resolveBillTableCode(w, r); ok {
		s.removeBillShopItem(w, r, tableID, status)
	}
}

func (s *Server) removeBillShopItem(w http.ResponseWriter, r *http.Request, tableID int64, anchorStatus string) {
	itemID, err := pathID(r, "item_id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "id barang toko tidak valid")
		return
	}
	var body removeBillShopItemBody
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
	hash := payloadHash(map[string]any{
		"action": "remove_shop_item", "table_id": tableID,
		"bill_shop_item_id": itemID, "reason": reason,
	})
	actor := currentUser(r)

	s.executeBillCorrection(w, r, tableID, anchorStatus, "remove_shop_item", body.IdemKey, hash, reason,
		http.StatusOK,
		func(tx txQueryer, session string, before *Bill) (*correctionDraft, error) {
			var item struct {
				tableID   int64
				session   string
				productID int64
				name      string
				price     int
				qty       int
				subtotal  int
				status    string
			}
			err := tx.QueryRow(
				`SELECT table_id, bill_session_id, product_id, name_snapshot, price_snapshot,
					qty, subtotal, status FROM bill_shop_items WHERE id = ?`, itemID).
				Scan(&item.tableID, &item.session, &item.productID, &item.name,
					&item.price, &item.qty, &item.subtotal, &item.status)
			if err == sql.ErrNoRows || (err == nil && item.tableID != tableID) {
				return nil, notFoundErr("barang toko tidak ditemukan di tagihan meja ini")
			}
			if err != nil {
				return nil, err
			}
			if item.session != session || item.status != "active" {
				return nil, conflictErr("barang toko ini sudah dihapus atau tagihannya sudah lunas")
			}
			res, err := tx.Exec(
				`UPDATE bill_shop_items SET status = 'removed', removed_by = ?, removed_at = ?, remove_reason = ?
				 WHERE id = ? AND status = 'active'`,
				actor.ID, nowStr(), reason, itemID)
			if err != nil {
				return nil, err
			}
			if n, _ := res.RowsAffected(); n == 0 {
				return nil, conflictErr("barang toko ini sudah dihapus atau tagihannya sudah lunas")
			}
			latest := before.Orders[len(before.Orders)-1]
			return &correctionDraft{
				orderID: ptrID(latest.ID), billShopItemID: ptrID(itemID),
				productID: ptrID(item.productID),
				oldName:   item.name, oldQty: item.qty, oldPrice: item.price, oldSubtotal: item.subtotal,
			}, nil
		})
}
