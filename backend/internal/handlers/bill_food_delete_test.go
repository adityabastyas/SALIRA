package handlers

import (
	"fmt"
	"net/http"
	"testing"
)

func TestHapusItemVoidAuditAntiDobel(t *testing.T) {
	f := setupBillEditTest(t)
	order := f.order(t, 1, f.menuA, 1)  // 1000 + 10% = 1100
	order2 := f.order(t, 1, f.menuB, 1) // 1500 + 10% = 1650
	_ = order2
	itemA := order.Items[0].ID
	del := func(reason, key string) (int, map[string]any) {
		return f.do(t, f.srv.DeleteOrderItem,
			map[string]string{"id": fmt.Sprint(order.ID), "item_id": fmt.Sprint(itemA)},
			map[string]any{"reason": reason, "idempotency_key": key})
	}
	// Alasan wajib.
	status, _ := del("", "hapus-tanpa-alasan")
	mustStatus(t, status, http.StatusBadRequest, nil)
	// Hapus: total 2750 -> 1650, item voided bukan hilang, audit ada.
	status, resp := del("Tamu batal", "hapus-1")
	mustStatus(t, status, http.StatusOK, resp)
	if num(resp, "total") != 1650 {
		t.Fatalf("total sesudah hapus %v mau 1650", resp["total"])
	}
	if n := f.count(t, "SELECT COUNT(*) FROM order_items WHERE id = ? AND line_status = 'voided'", itemA); n != 1 {
		t.Fatalf("item harus voided, bukan hard delete")
	}
	corr, _ := resp["correction"].(map[string]any)
	if corr["action"] != "remove_item" || corr["reason"] != "Tamu batal" ||
		num(corr, "before_total") != 2750 || num(corr, "after_total") != 1650 {
		t.Fatalf("audit hapus salah: %v", corr)
	}
	// Replay kunci sama: duplicate, tidak menghapus lagi.
	status, resp = del("Tamu batal", "hapus-1")
	mustStatus(t, status, http.StatusOK, resp)
	if resp["duplicate"] != true || num(resp, "total") != 1650 {
		t.Fatalf("replay harus duplicate: %v", resp)
	}
	// Kunci baru untuk item yang sudah voided: konflik.
	status, _ = del("Tamu batal", "hapus-2")
	mustStatus(t, status, http.StatusConflict, nil)
}

func TestTambahMakananMultiAuditAntiDobelDanKunciLunas(t *testing.T) {
	f := setupBillEditTest(t)
	order := f.order(t, 1, f.menuA, 1) // 1100
	add := func(key string) (int, map[string]any) {
		return f.do(t, f.srv.AddBillFoodByTable,
			map[string]string{"id": "1"},
			map[string]any{
				"items": []map[string]any{
					{"menu_id": f.menuB, "qty": 2}, // 3000
					{"menu_id": f.menuC, "qty": 1}, // 800
				},
				"idempotency_key": key,
			})
	}
	status, resp := add("makanan-1")
	mustStatus(t, status, http.StatusCreated, resp)
	// Subtotal 1000+3800=4800, pajak standar 10% per order: 100+380=480.
	if num(resp, "subtotal") != 4800 || num(resp, "tax_amount") != 480 || num(resp, "total") != 5280 {
		t.Fatalf("total tambah makanan salah: subtotal=%v pajak=%v total=%v", resp["subtotal"], resp["tax_amount"], resp["total"])
	}
	orders, _ := resp["orders"].([]any)
	if len(orders) != 2 {
		t.Fatalf("makanan tambahan harus order baru untuk dapur, orders=%d", len(orders))
	}
	added, _ := resp["corrections_added"].([]any)
	if len(added) != 2 {
		t.Fatalf("audit per makanan harus 2 baris, dapat %d", len(added))
	}
	// Replay: duplicate, total tidak naik lagi.
	status, resp = add("makanan-1")
	mustStatus(t, status, http.StatusCreated, resp)
	if resp["duplicate"] != true || num(resp, "total") != 5280 {
		t.Fatalf("replay tambah makanan harus duplicate: %v", resp)
	}
	if n := f.count(t, "SELECT COUNT(*) FROM orders WHERE table_id = 1 AND status IN ('baru','dimasak','siap')"); n != 2 {
		t.Fatalf("order aktif harus tetap 2, dapat %d", n)
	}
	// Bayar lunas, lalu tambah/hapus ditolak.
	bill := f.bill(t, 1)
	status, resp = f.pay(t, bill.BillCode, bill.Total, bill.Total, "bayar-makanan")
	mustStatus(t, status, http.StatusOK, resp)
	status, _ = add("makanan-sesudah-lunas")
	mustStatus(t, status, http.StatusConflict, nil)
	itemA := order.Items[0].ID
	status, _ = f.do(t, f.srv.DeleteOrderItem,
		map[string]string{"id": fmt.Sprint(order.ID), "item_id": fmt.Sprint(itemA)},
		map[string]any{"reason": "Tamu batal", "idempotency_key": "hapus-sesudah-lunas"})
	mustStatus(t, status, http.StatusConflict, nil)
}
