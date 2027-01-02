package handlers

// Detail Tagihan 26 Des: Hapus item menu (void + audit, bukan hard
// delete) dan Tambah Makanan menu restoran ke tagihan meja aktif.
// Keduanya tanpa PIN, anti-dobel idempotency_key + hash payload,
// hanya tagihan belum lunas, dan dapur diberi tahu lewat SSE
// (bill_updated + order_status/order_created dari kerangka koreksi).

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"unicode/utf8"

	"salira-backend/internal/db"
)

// SAKLAR Tambah Makanan kasir -> dapur.
// Default OFF (31 Des 2026): pelanggan yang tambah lewat kasir biasanya
// sudah mau bayar/pulang, jadi tambahan TIDAK diteruskan ke dapur:
// tidak tampil kartu dapur, tidak bunyi, tidak print tiket. Item tetap
// masuk tagihan + audit koreksi. Mau ON lagi nanti: ubah false -> true
// di sini DAN TAMBAH_MAKANAN_KE_DAPUR di frontend/src/api/features.js,
// lalu deploy frontend+backend. Kodingan dapurnya tetap utuh.
const tambahMakananKeDapur = false

// --- Hapus item menu dari tagihan ---

type deleteBillItemBody struct {
	Reason  string `json:"reason"`
	IdemKey string `json:"idempotency_key"`
}

// POST /api/orders/{id}/items/{item_id}/delete — staf.
// Body {reason, idempotency_key}; alasan wajib.
func (s *Server) DeleteOrderItem(w http.ResponseWriter, r *http.Request) {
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
	var body deleteBillItemBody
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
		"action": "remove_item", "table_id": tableID,
		"order_id": orderID, "order_item_id": itemID, "reason": reason,
	})
	cfg := s.taxConfig()
	s.executeBillCorrection(w, r, tableID, status, "remove_item", body.IdemKey, hash, reason,
		http.StatusOK,
		func(tx txQueryer, session string, before *Bill) (*correctionDraft, error) {
			var old struct {
				orderID     int64
				menuID      int64
				name        string
				price       int
				qty         int
				subtotal    int
				lineStatus  string
				orderStatus string
				orderTable  int64
			}
			err := tx.QueryRow(
				`SELECT oi.order_id, oi.menu_id, oi.name_snapshot, oi.price_snapshot, oi.qty,
					oi.subtotal, oi.line_status, o.status, o.table_id
				 FROM order_items oi JOIN orders o ON o.id = oi.order_id WHERE oi.id = ?`, itemID).
				Scan(&old.orderID, &old.menuID, &old.name, &old.price, &old.qty,
					&old.subtotal, &old.lineStatus, &old.orderStatus, &old.orderTable)
			if err == sql.ErrNoRows || (err == nil && (old.orderTable != tableID || old.orderID != orderID)) {
				return nil, notFoundErr("item pesanan tidak ditemukan di tagihan meja ini")
			}
			if err != nil {
				return nil, err
			}
			if old.orderStatus != "baru" && old.orderStatus != "dimasak" && old.orderStatus != "siap" {
				return nil, conflictErr("tagihan sudah lunas atau dibatalkan, tidak bisa diedit")
			}
			if old.lineStatus != "active" {
				return nil, conflictErr("item ini sudah dibatalkan/dihapus sebelumnya")
			}
			// Void, bukan hard delete: baris tetap ada untuk audit.
			res, err := tx.Exec(
				"UPDATE order_items SET line_status = 'voided' WHERE id = ? AND line_status = 'active'", itemID)
			if err != nil {
				return nil, err
			}
			if n, _ := res.RowsAffected(); n == 0 {
				return nil, conflictErr("item ini sudah dibatalkan/dihapus sebelumnya")
			}
			// Stok menu yang dilacak kembali.
			if _, err := tx.Exec(
				"UPDATE menu_items SET stock = stock + ? WHERE id = ? AND stock >= 0",
				old.qty, old.menuID); err != nil {
				return nil, err
			}
			if err := s.recalcOrderTx(tx, old.orderID, cfg); err != nil {
				return nil, err
			}
			return &correctionDraft{
				orderID: ptrID(old.orderID), oldOrderItemID: ptrID(itemID),
				oldName: old.name, oldQty: old.qty, oldPrice: old.price, oldSubtotal: old.subtotal,
			}, nil
		})
}

// --- Tambah makanan menu restoran ke tagihan meja ---

type addBillFoodLine struct {
	MenuID           int64   `json:"menu_id"`
	Qty              int     `json:"qty"`
	Note             string  `json:"note"`
	VariantOptionIDs []int64 `json:"variant_option_ids"`
}

type addBillFoodBody struct {
	Items   []addBillFoodLine `json:"items"`
	Reason  string            `json:"reason"`
	IdemKey string            `json:"idempotency_key"`
}

func (b addBillFoodBody) normalizedLines() ([]addBillFoodLine, string) {
	if len(b.Items) == 0 {
		return nil, "pilih minimal 1 makanan"
	}
	if len(b.Items) > 100 {
		return nil, "maksimal 100 jenis makanan sekali tambah"
	}
	// Baris digabung hanya bila menu + pilihan varian + catatan sama
	// persis: menu yang sama dengan Nasi Biasa dan Nasi Uduk adalah
	// dua baris dapur yang berbeda.
	byKey := map[string]*addBillFoodLine{}
	keys := []string{}
	for _, line := range b.Items {
		if line.MenuID <= 0 {
			return nil, "menu_id wajib diisi"
		}
		if line.Qty <= 0 || line.Qty > 99 {
			return nil, "jumlah makanan harus 1-99"
		}
		note := strings.TrimSpace(line.Note)
		if utf8.RuneCountInString(note) > 200 {
			return nil, "catatan item maksimal 200 karakter"
		}
		seenOpt := map[int64]bool{}
		optionIDs := []int64{}
		for _, id := range line.VariantOptionIDs {
			if id <= 0 {
				return nil, "variant_option_ids tidak valid"
			}
			if !seenOpt[id] {
				seenOpt[id] = true
				optionIDs = append(optionIDs, id)
			}
		}
		sort.Slice(optionIDs, func(i, j int) bool { return optionIDs[i] < optionIDs[j] })
		key := fmt.Sprintf("%d|%v|%s", line.MenuID, optionIDs, note)
		if existing, ok := byKey[key]; ok {
			existing.Qty += line.Qty
			if existing.Qty > 99 {
				return nil, "jumlah makanan harus 1-99"
			}
			continue
		}
		normalized := addBillFoodLine{MenuID: line.MenuID, Qty: line.Qty, Note: note, VariantOptionIDs: optionIDs}
		byKey[key] = &normalized
		keys = append(keys, key)
	}
	lines := make([]addBillFoodLine, 0, len(keys))
	for _, key := range keys {
		lines = append(lines, *byKey[key])
	}
	sort.Slice(lines, func(i, j int) bool {
		if lines[i].MenuID != lines[j].MenuID {
			return lines[i].MenuID < lines[j].MenuID
		}
		return fmt.Sprint(lines[i].VariantOptionIDs) < fmt.Sprint(lines[j].VariantOptionIDs)
	})
	return lines, ""
}

// POST /api/tables/{id}/bill/menu-items — staf.
// Body {items:[{menu_id,qty,note?,variant_option_ids?},...], idempotency_key, reason?}.
// Varian divalidasi seperti pesanan biasa (Nasi Uduk +¥100, tanpa
// pilihan nasi = default Nasi Biasa) dan snapshot-nya masuk dapur.
// Makanan masuk sebagai order tersendiri; saklar tambahMakananKeDapur
// menentukan status 'siap' tanpa dapur (OFF) atau 'baru' ke dapur (ON).
// Pajak standar mengikuti snapshot
// tagihan, stok berkurang atomik, audit per makanan.
func (s *Server) AddBillFoodByTable(w http.ResponseWriter, r *http.Request) {
	if tableID, ok := s.resolveBillTableID(w, r); ok {
		s.addBillFood(w, r, tableID, "")
	}
}

func (s *Server) addBillFood(w http.ResponseWriter, r *http.Request, tableID int64, anchorStatus string) {
	// Database lama: pastikan kolom suppress_ticket ada sebelum insert.
	// Source tetap 'kasir_manual' (CHECK lama hanya customer/kasir_manual);
	// penanda tanpa print adalah kolom ini, bukan source baru.
	if err := db.EnsureSuppressTicketColumn(s.DB); err != nil {
		writeError(w, http.StatusInternalServerError, "gagal menyiapkan database tambah makanan")
		return
	}
	var body addBillFoodBody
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
	hash := payloadHash(map[string]any{
		"action": "add_menu_item", "table_id": tableID, "items": lines, "reason": reason,
	})
	cfg := s.taxConfig()

	s.executeBillCorrections(w, r, tableID, anchorStatus, "add_menu_item", body.IdemKey, hash, reason,
		http.StatusCreated,
		func(tx txQueryer, session string, before *Bill) ([]*correctionDraft, error) {
			latest := before.Orders[len(before.Orders)-1]
			// Pajak standar: persen dari snapshot tagihan bila ada,
			// selain itu pengaturan Admin; mode/enabled ikut tagihan.
			percent := percentForRateFromBreakdown(latest.TaxBreakdown, "standard")
			if percent == 0 {
				percent = cfg.percentFor("standard")
			}
			type prepared struct {
				line     addBillFoodLine
				name     string
				price    int
				subtotal int
				variants []map[string]any
			}
			prep := make([]prepared, 0, len(lines))
			subtotal := 0
			qtyByMenu := map[int64]int{}
			for _, line := range lines {
				qtyByMenu[line.MenuID] += line.Qty
			}
			for _, line := range lines {
				var menu struct {
					name   string
					price  int
					stock  int
					active int
				}
				err := tx.QueryRow("SELECT name, price, stock, is_active FROM menu_items WHERE id = ?", line.MenuID).
					Scan(&menu.name, &menu.price, &menu.stock, &menu.active)
				if err == sql.ErrNoRows {
					return nil, badRequest("menu tidak ditemukan")
				}
				if err != nil {
					return nil, err
				}
				if menu.active != 1 {
					return nil, badRequest(fmt.Sprintf("menu %s sedang tidak disajikan", menu.name))
				}
				if menu.stock >= 0 && qtyByMenu[line.MenuID] > menu.stock {
					return nil, badRequest(fmt.Sprintf("stok %s tinggal %d", menu.name, menu.stock))
				}
				delta, variantList, err := resolveVariantOptionsTx(tx, line.MenuID, menu.name, line.VariantOptionIDs)
				if err != nil {
					return nil, badRequest(err.Error())
				}
				unitPrice := menu.price + delta
				if unitPrice < 0 {
					return nil, badRequest(fmt.Sprintf("varian membuat harga %s negatif", menu.name))
				}
				st := unitPrice * line.Qty
				subtotal += st
				prep = append(prep, prepared{line, menu.name, unitPrice, st, variantList})
			}
			groups, taxAmount, total := db.CalcTaxGroups(
				[]db.TaxGroup{{RateType: "standard", Percent: percent, Subtotal: subtotal}},
				latest.TaxEnabled, !latest.TaxIncluded)
			var tableNumber int
			if err := tx.QueryRow("SELECT number FROM tables WHERE id = ?", tableID).Scan(&tableNumber); err != nil {
				return nil, err
			}
			billCode, err := visitBillCodeTx(tx, tableID, tableNumber)
			if err != nil {
				return nil, err
			}
			// Saklar OFF: langsung 'siap' (tidak masuk antrian dapur)
			// + suppress_ticket. ON: 'baru' seperti pesanan biasa.
			addStatus, suppress := "siap", 1
			if tambahMakananKeDapur {
				addStatus, suppress = "baru", 0
			}
			res, err := tx.Exec(
				`INSERT INTO orders(bill_code, table_id, source, status, subtotal, tax_percent, tax_enabled,
					tax_amount, total, note, created_at, tax_breakdown_json, tax_included, suppress_ticket)
				 VALUES(?, ?, 'kasir_manual', ?, ?, ?, ?, ?, ?, '', ?, ?, ?, ?)`,
				billCode, tableID, addStatus, subtotal, percent, boolInt(latest.TaxEnabled),
				taxAmount, total, nowStr(), breakdownJSON(groups), boolInt(latest.TaxIncluded), suppress)
			if err != nil {
				return nil, err
			}
			orderID, _ := res.LastInsertId()
			// Audit per makanan dengan before/after berurutan: subtotal
			// naik per baris, pajak/total baris terakhir tepat angka
			// tagihan akhir (pembulatan kelompok di baris terakhir).
			drafts := make([]*correctionDraft, 0, len(prep))
			rowBefore := totalsOf(before)
			runningSubtotal := before.Subtotal
			for i, p := range prep {
				variantsJSON, _ := json.Marshal(p.variants)
				res, err := tx.Exec(
					`INSERT INTO order_items(order_id, menu_id, name_snapshot, price_snapshot, qty,
						variants_json, note, subtotal, tax_rate_type, tax_percent_snapshot, line_status)
					 VALUES(?, ?, ?, ?, ?, ?, ?, ?, 'standard', ?, 'active')`,
					orderID, p.line.MenuID, p.name, p.price, p.line.Qty,
					string(variantsJSON), p.line.Note, p.subtotal, percent)
				if err != nil {
					return nil, err
				}
				itemID, _ := res.LastInsertId()
				res, err = tx.Exec(
					"UPDATE menu_items SET stock = CASE WHEN stock < 0 THEN stock ELSE stock - ? END WHERE id = ? AND (stock < 0 OR stock >= ?)",
					p.line.Qty, p.line.MenuID, p.line.Qty)
				if err != nil {
					return nil, err
				}
				if n, _ := res.RowsAffected(); n == 0 {
					return nil, badRequest(fmt.Sprintf("stok %s tidak cukup", p.name))
				}
				runningSubtotal += p.subtotal
				var rowAfter *billTotals
				if i == len(prep)-1 {
					current, err := s.computeBillQ(tx, tableID)
					if err != nil {
						return nil, err
					}
					rowAfter = totalsOf(current)
				} else {
					// Perkiraan berjalan; baris terakhir yang mengikat.
					partTax, _ := db.CalcTaxTotal(runningSubtotal-before.Subtotal, percent, latest.TaxEnabled, !latest.TaxIncluded)
					rowAfter = &billTotals{
						subtotal:  runningSubtotal,
						taxAmount: before.TaxAmount + partTax,
						total:     before.Total + (runningSubtotal - before.Subtotal) + partTax,
					}
					if latest.TaxIncluded {
						rowAfter.total = before.Total + (runningSubtotal - before.Subtotal)
					}
				}
				drafts = append(drafts, &correctionDraft{
					orderID: ptrID(orderID), newOrderItemID: ptrID(itemID),
					newName: p.name, newQty: p.line.Qty, newPrice: p.price, newSubtotal: p.subtotal,
					before: rowBefore, after: rowAfter,
				})
				rowBefore = rowAfter
			}
			// Tambahan kasir tidak membuka kunci Selesai pelanggan:
			// finished dipertahankan sampai lunas/dibuka manual.
			if _, err := tx.Exec("UPDATE tables SET status = 'terisi' WHERE id = ?", tableID); err != nil {
				return nil, err
			}
			return drafts, nil
		})
}
