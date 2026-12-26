package handlers

// Batalkan Tagihan (migrasi 011): kasir/admin, tanpa PIN, hanya
// tagihan meja yang BELUM bayar. Alasan wajib, anti-dobel dengan
// idempotency_key + hash payload, satu transaksi atomik:
//   - semua order aktif meja (baru/dimasak/siap) menjadi 'batal'
//     dengan update bersyarat status, jadi balapan dengan PayBill
//     hanya satu yang menang; yang kalah ditolak 409.
//   - stok menu item AKTIF kembali sekali (item voided hasil tukar
//     sudah kembali saat koreksi, tidak kembali dua kali).
//   - barang toko aktif menjadi 'removed' dengan alasan pembatalan;
//     stok toko memang belum berkurang sebelum bayar, jadi tidak
//     ada stok toko yang dikembalikan (tidak bisa menggelembung).
//   - meja kembali kosong/terbuka, sesi tagihan ditutup.
//   - audit permanen di bill_cancellations (siapa/kapan/alasan/
//     total/snapshot item) dan tampil di History sebagai source
//     'batal' bernilai nol, supaya rekap tidak menghitungnya
//     sebagai penjualan. Audit ini tidak bisa dihapus dari History.
//   - dapur diberi tahu lewat SSE order_status tiap order +
//     bill_cancelled + table_cleared.
// Tagihan yang sudah lunas ditolak: koreksinya lewat Edit History
// admin (koreksi tercatat), bukan tombol batal ini.

import (
	"database/sql"
	"encoding/json"
	"net/http"
)

type BillCancellation struct {
	ID            int64  `json:"id"`
	TableID       int64  `json:"table_id"`
	TableNumber   int    `json:"table_number"`
	BillCode      string `json:"bill_code"`
	ActorID       *int64 `json:"actor_id"`
	ActorUsername string `json:"actor_username"`
	Reason        string `json:"reason"`
	Subtotal      int    `json:"subtotal"`
	PromoDiscount int    `json:"promo_discount"`
	TaxAmount     int    `json:"tax_amount"`
	Total         int    `json:"total"`
	CreatedAt     string `json:"created_at"`
}

func (s *Server) existingCancellationResponse(key, hash string) (map[string]any, bool, bool) {
	var storedHash, responseJSON string
	err := s.DB.QueryRow(
		"SELECT idempotency_hash, response_json FROM bill_cancellations WHERE idempotency_key = ?", key).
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

// POST /api/tables/{id}/bill/cancel — staf.
// POST /api/bills/{bill_code}/cancel — staf.
// Body: {reason, idempotency_key, expected_total?}. Tanpa PIN.
func (s *Server) CancelBillByTable(w http.ResponseWriter, r *http.Request) {
	if tableID, ok := s.resolveBillTableID(w, r); ok {
		s.cancelBill(w, r, tableID, "")
	}
}

func (s *Server) CancelBillByCode(w http.ResponseWriter, r *http.Request) {
	if tableID, status, ok := s.resolveBillTableCode(w, r); ok {
		s.cancelBill(w, r, tableID, status)
	}
}

func (s *Server) cancelBill(w http.ResponseWriter, r *http.Request, tableID int64, anchorStatus string) {
	var body struct {
		Reason        string `json:"reason"`
		IdemKey       string `json:"idempotency_key"`
		ExpectedTotal *int   `json:"expected_total"`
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
	hash := payloadHash(map[string]any{
		"action": "cancel_bill", "table_id": tableID, "reason": reason,
		"expected_total": body.ExpectedTotal,
	})
	// Replay anti-dobel dijawab dulu, walau tagihannya sudah batal.
	if existing, ok, mismatch := s.existingCancellationResponse(body.IdemKey, hash); mismatch {
		writeError(w, http.StatusConflict, idemPayloadMismatchMsg)
		return
	} else if ok {
		writeJSON(w, http.StatusOK, existing)
		return
	}
	if anchorStatus == "lunas" {
		writeError(w, http.StatusConflict, "tagihan sudah lunas, tidak bisa dibatalkan dari sini; koreksi lewat Edit History admin")
		return
	}
	if anchorStatus == "batal" {
		writeError(w, http.StatusConflict, "tagihan ini sudah dibatalkan")
		return
	}

	tx, err := s.DB.Begin()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "gagal memulai transaksi")
		return
	}
	defer tx.Rollback()

	bill, err := s.computeBillQ(tx, tableID)
	if err == sql.ErrNoRows {
		writeError(w, http.StatusConflict, "tidak ada tagihan belum dibayar di meja ini")
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, "gagal membaca tagihan")
		return
	}
	if body.ExpectedTotal != nil && *body.ExpectedTotal != bill.Total {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error": "tagihan berubah sejak dibuka, periksa lagi totalnya", "total": bill.Total,
		})
		return
	}
	session := currentBillSessionQ(tx, tableID)
	actor := currentUser(r)
	now := nowStr()

	// Snapshot audit sebelum apa pun diubah.
	snapshot, _ := json.Marshal(map[string]any{
		"bill_code": bill.BillCode, "table_id": bill.TableID, "table_number": bill.TableNumber,
		"orders": bill.Orders, "shop_items": bill.ShopItems, "corrections": bill.Corrections,
		"subtotal": bill.Subtotal, "subtotal_before_promo": bill.SubtotalBeforePromo,
		"promo_discount": bill.PromoDiscount, "promo_lines": bill.PromoLines,
		"tax_amount": bill.TaxAmount, "tax_breakdown": bill.TaxBreakdown,
		"tax_included": bill.TaxIncluded, "total": bill.Total,
		"reason": reason, "actor_username": actor.Username,
	})

	// Stok menu item aktif kembali sekali, dalam transaksi yang sama.
	for _, o := range bill.Orders {
		for _, it := range o.Items {
			if it.LineStatus == "voided" {
				continue
			}
			if _, err := tx.Exec(
				"UPDATE menu_items SET stock = stock + ? WHERE id = ? AND stock >= 0",
				it.Qty, it.MenuID); err != nil {
				writeError(w, http.StatusInternalServerError, "gagal mengembalikan stok menu")
				return
			}
		}
	}
	// Semua order aktif menjadi batal, bersyarat status belum lunas:
	// kalau pembayaran menang balapan duluan, baris ini 0 dan seluruh
	// transaksi (termasuk stok di atas) ikut batal.
	cancelledOrderIDs := []int64{}
	for _, o := range bill.Orders {
		res, err := tx.Exec(
			"UPDATE orders SET status = 'batal' WHERE id = ? AND status IN ('baru','dimasak','siap')", o.ID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "gagal membatalkan tagihan")
			return
		}
		if n, _ := res.RowsAffected(); n == 0 {
			writeError(w, http.StatusConflict, "tagihan sudah lunas atau dibatalkan, muat ulang lalu coba lagi")
			return
		}
		cancelledOrderIDs = append(cancelledOrderIDs, o.ID)
	}
	// Barang toko aktif ditandai removed; stok toko tidak berubah
	// karena memang belum berkurang sebelum pembayaran.
	if session != "" {
		if _, err := tx.Exec(
			`UPDATE bill_shop_items SET status = 'removed', removed_by = ?, removed_at = ?,
				remove_reason = ? WHERE table_id = ? AND bill_session_id = ? AND status = 'active'`,
			actor.ID, now, "Tagihan dibatalkan: "+reason, tableID, session); err != nil {
			writeError(w, http.StatusInternalServerError, "gagal membatalkan barang toko di tagihan")
			return
		}
	}
	if _, err := tx.Exec(
		"UPDATE tables SET status = 'kosong', finished = 0, bill_session_id = NULL WHERE id = ?", tableID); err != nil {
		writeError(w, http.StatusInternalServerError, "gagal membuka meja")
		return
	}

	res, err := tx.Exec(
		`INSERT INTO bill_cancellations(table_id, table_number, bill_session_id, bill_code,
			actor_id, actor_username, reason, subtotal, promo_discount, tax_amount, total,
			snapshot_json, idempotency_key, idempotency_hash, created_at)
		 VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		tableID, bill.TableNumber, session, bill.BillCode, actor.ID, actor.Username, reason,
		bill.Subtotal, bill.PromoDiscount, bill.TaxAmount, bill.Total,
		string(snapshot), body.IdemKey, hash, now)
	if err != nil {
		if isUniqueErr(err) {
			_ = tx.Rollback()
			if existing, ok, mismatch := s.existingCancellationResponse(body.IdemKey, hash); mismatch {
				writeError(w, http.StatusConflict, idemPayloadMismatchMsg)
				return
			} else if ok {
				writeJSON(w, http.StatusOK, existing)
				return
			}
		}
		writeError(w, http.StatusInternalServerError, "gagal menyimpan audit pembatalan")
		return
	}
	cancellationID, _ := res.LastInsertId()
	resp := map[string]any{
		"cancelled": true, "duplicate": false,
		"cancellation_id": cancellationID,
		"history_id":      -2000000 - cancellationID,
		"table_id":        tableID, "table_number": bill.TableNumber,
		"bill_code": bill.BillCode, "subtotal": bill.Subtotal,
		"promo_discount": bill.PromoDiscount, "tax_amount": bill.TaxAmount,
		"total": bill.Total, "reason": reason,
		"actor_username": actor.Username, "created_at": now,
		"cancelled_order_ids": cancelledOrderIDs,
	}
	respJSON, _ := json.Marshal(resp)
	if _, err := tx.Exec("UPDATE bill_cancellations SET response_json = ? WHERE id = ?", string(respJSON), cancellationID); err != nil {
		writeError(w, http.StatusInternalServerError, "gagal menyimpan audit pembatalan")
		return
	}
	if err := tx.Commit(); err != nil {
		writeError(w, http.StatusInternalServerError, "gagal membatalkan tagihan")
		return
	}

	// Dapur diberi tahu: tiap order berubah status, lalu meja kosong.
	for _, orderID := range cancelledOrderIDs {
		if o, err := s.getOrder(orderID); err == nil {
			s.Broker.Publish("order_status", o)
		}
	}
	s.Broker.Publish("bill_cancelled", resp)
	s.Broker.Publish("table_cleared", map[string]any{"table_id": tableID, "table_number": bill.TableNumber})
	writeJSON(w, http.StatusOK, resp)
}

// cancelledBillDetail menyusun detail History satu pembatalan dari
// snapshot auditnya (item, total asli, siapa/kapan/alasan).
func (s *Server) cancelledBillDetail(cancellationID int64) (map[string]any, error) {
	var c BillCancellation
	var snapshotRaw string
	err := s.DB.QueryRow(
		`SELECT id, table_id, table_number, bill_code, actor_id, actor_username, reason,
			subtotal, promo_discount, tax_amount, total, snapshot_json, created_at
		 FROM bill_cancellations WHERE id = ?`, cancellationID).
		Scan(&c.ID, &c.TableID, &c.TableNumber, &c.BillCode, &c.ActorID, &c.ActorUsername,
			&c.Reason, &c.Subtotal, &c.PromoDiscount, &c.TaxAmount, &c.Total, &snapshotRaw, &c.CreatedAt)
	if err != nil {
		return nil, err
	}
	var snapshot map[string]any
	_ = json.Unmarshal([]byte(snapshotRaw), &snapshot)
	items := []map[string]any{}
	if orders, ok := snapshot["orders"].([]any); ok {
		for _, rawOrder := range orders {
			order, _ := rawOrder.(map[string]any)
			if orderItems, ok := order["items"].([]any); ok {
				for _, rawItem := range orderItems {
					if it, ok := rawItem.(map[string]any); ok {
						it["source"] = "menu"
						if it["status"] == nil {
							it["status"] = it["line_status"]
						}
						items = append(items, it)
					}
				}
			}
		}
	}
	shopItems := []any{}
	if raw, ok := snapshot["shop_items"].([]any); ok {
		shopItems = raw
		for _, rawItem := range raw {
			if it, ok := rawItem.(map[string]any); ok {
				it["source"] = "toko"
				items = append(items, it)
			}
		}
	}
	return map[string]any{
		"payment_id": -2000000 - c.ID, "source": "batal",
		"items": items, "shop_items": shopItems,
		"corrections": snapshot["corrections"], "history_corrections": []any{},
		"corrected": false, "promo_discount": c.PromoDiscount,
		"promo_lines":  snapshot["promo_lines"],
		"cancellation": c, "snapshot": snapshot,
	}, nil
}
