package handlers

import (
	"fmt"
	"net/http"
	"testing"
	"time"
)

// Hak pelanggan: batal gratis 60 detik sesudah kirim selagi status
// "baru", hanya dengan kunci QR meja itu. Lewat 60 detik, sudah
// dimasak, atau kunci meja lain: ditolak, tanya staf.
func TestBatalPelanggan60Detik(t *testing.T) {
	f := setupBillEditTest(t)
	key1 := f.srv.tableLinkKey(1)

	// Dalam 60 detik: bisa batal, stok kembali, meja kosong lagi.
	order := f.order(t, 1, f.menuE, 2) // stok 5 -> 3
	status, resp := f.do(t, f.srv.CustomerCancelOrder,
		map[string]string{"id": fmt.Sprint(order.ID)},
		map[string]any{"table_key": key1})
	mustStatus(t, status, http.StatusOK, resp)
	if resp["status"] != "batal" {
		t.Fatalf("status %v mau batal", resp["status"])
	}
	if n := f.count(t, "SELECT stock FROM menu_items WHERE id = ?", f.menuE); n != 5 {
		t.Fatalf("stok sesudah batal %d mau 5", n)
	}

	// Kunci meja lain ditolak.
	order2 := f.order(t, 1, f.menuA, 1)
	status, _ = f.do(t, f.srv.CustomerCancelOrder,
		map[string]string{"id": fmt.Sprint(order2.ID)},
		map[string]any{"table_key": f.srv.tableLinkKey(2)})
	mustStatus(t, status, http.StatusNotFound, nil)

	// Lewat 60 detik ditolak (tanya staf), pesanan tetap baru.
	old := time.Now().UTC().Add(-61 * time.Second).Format(time.RFC3339)
	if _, err := f.conn.Exec("UPDATE orders SET created_at = ? WHERE id = ?", old, order2.ID); err != nil {
		t.Fatal(err)
	}
	status, _ = f.do(t, f.srv.CustomerCancelOrder,
		map[string]string{"id": fmt.Sprint(order2.ID)},
		map[string]any{"table_key": key1})
	mustStatus(t, status, http.StatusConflict, nil)
	if n := f.count(t, "SELECT COUNT(*) FROM orders WHERE id = ? AND status = 'baru'", order2.ID); n != 1 {
		t.Fatal("pesanan lewat 60 detik harus tetap baru")
	}

	// Sudah dimasak walau belum 60 detik: ditolak, tanya staf.
	order3 := f.order(t, 1, f.menuA, 1)
	if _, err := f.conn.Exec("UPDATE orders SET status = 'dimasak' WHERE id = ?", order3.ID); err != nil {
		t.Fatal(err)
	}
	status, _ = f.do(t, f.srv.CustomerCancelOrder,
		map[string]string{"id": fmt.Sprint(order3.ID)},
		map[string]any{"table_key": key1})
	mustStatus(t, status, http.StatusConflict, nil)
}
