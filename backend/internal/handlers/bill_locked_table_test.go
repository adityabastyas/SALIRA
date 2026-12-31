package handlers

import (
	"net/http"
	"testing"
)

// Kunci dua tingkat: Selesai & Bayar mengunci QR pelanggan, tetapi
// kasir tetap bisa tambah makanan/toko dan edit sebelum lunas tanpa
// unlock. Sesudah lunas semua terkunci.
func TestMejaTerkunciKasirTetapBisaTambahEdit(t *testing.T) {
	f := setupBillEditTest(t)
	order := f.order(t, 1, f.menuA, 1) // ¥1.000 + pajak 10% = ¥1.100
	var catID int64
	if err := f.conn.QueryRow("SELECT category_id FROM menu_items WHERE id = ?", f.menuA).Scan(&catID); err != nil {
		t.Fatal(err)
	}
	res, err := f.conn.Exec(`INSERT INTO menu_items(category_id, name, price, stock, is_active, tax_rate_type, created_at)
		VALUES(?, 'Sosis', 100, -1, 1, 'standard', ?)`, catID, nowStr())
	if err != nil {
		t.Fatal(err)
	}
	sosisID, _ := res.LastInsertId()
	if _, err := f.conn.Exec("UPDATE tables SET finished = 1 WHERE id = 1"); err != nil {
		t.Fatal(err)
	}
	// Pelanggan QR tetap terkunci.
	if _, _, err := f.srv.createOrder(createOrderInput{
		TableID: 1, Items: []orderItemInput{{MenuID: sosisID, Qty: 1}}, IdemKey: f.key("pelanggan-terkunci"),
	}, "customer", true); err == nil {
		t.Fatal("pesanan pelanggan harus ditolak saat meja Selesai")
	}
	// Kasir tambah sosis ¥100 tanpa unlock, tanpa print (source kasir_tambah).
	status, resp := f.do(t, f.srv.AddBillFoodByTable, map[string]string{"id": "1"}, map[string]any{
		"items":           []map[string]any{{"menu_id": sosisID, "qty": 1}},
		"idempotency_key": "tambah-sosis-terkunci",
	})
	mustStatus(t, status, http.StatusCreated, resp)
	if num(resp, "total") != 1210 {
		t.Fatalf("total sesudah sosis %v mau 1210", resp["total"])
	}
	if resp["finished"] != true {
		t.Fatalf("kunci pelanggan harus tetap aktif: %v", resp["finished"])
	}
	if n := f.count(t, "SELECT COUNT(*) FROM orders WHERE table_id = 1 AND suppress_ticket = 1"); n != 1 {
		t.Fatalf("tambahan kasir harus suppress_ticket (tanpa print tiket), dapat %d", n)
	}
	// Saklar dapur OFF: tambahan langsung 'siap', tidak masuk antrian
	// dapur (tidak tampil/bunyi/print), tapi tetap di tagihan+audit.
	if n := f.count(t, "SELECT COUNT(*) FROM orders WHERE table_id = 1 AND suppress_ticket = 1 AND status = 'siap'"); n != 1 {
		t.Fatalf("tambahan kasir harus status siap tanpa dapur, dapat %d", n)
	}
	if n := f.count(t, "SELECT COUNT(*) FROM bill_corrections WHERE action = 'add_menu_item' AND new_name = 'Sosis'"); n != 1 {
		t.Fatalf("audit tambah sosis harus ada, dapat %d", n)
	}
	// Kasir tambah barang toko dan edit item juga bisa.
	status, resp = f.addShop(t, 1, f.prodP, 1, "toko-terkunci")
	mustStatus(t, status, http.StatusCreated, resp)
	status, resp = f.replace(t, 1, order.Items[0].ID, f.menuC, 1, "Salah input", "edit-terkunci")
	mustStatus(t, status, http.StatusCreated, resp)
	if resp["finished"] != true {
		t.Fatal("edit kasir tidak boleh membuka kunci pelanggan")
	}
	// Lunas: terkunci total.
	bill := f.bill(t, 1)
	status, resp = f.pay(t, bill.BillCode, bill.Total, bill.Total, "bayar-terkunci")
	mustStatus(t, status, http.StatusOK, resp)
	status, _ = f.do(t, f.srv.AddBillFoodByTable, map[string]string{"id": "1"}, map[string]any{
		"items":           []map[string]any{{"menu_id": sosisID, "qty": 1}},
		"idempotency_key": "tambah-sesudah-lunas",
	})
	mustStatus(t, status, http.StatusConflict, nil)
	status, _ = f.addShop(t, 1, f.prodP, 1, "toko-sesudah-lunas")
	mustStatus(t, status, http.StatusConflict, nil)
}

// Regresi live: database lama CHECK source hanya customer/kasir_manual
// dan belum punya kolom suppress_ticket, plus bill_code count+1 bentrok
// sesudah order lama dihapus. Tambah Makanan meja terkunci harus tetap
// berhasil, source kasir_manual, suppress_ticket=1, finished tetap.
func TestTambahMakananDBLamaTanpaSuppressDanBillCodeBentrok(t *testing.T) {
	f := setupBillEditTest(t)
	first := f.order(t, 1, f.menuA, 1)
	second := f.order(t, 1, f.menuA, 1)
	// Hapus order pertama seperti History deletion: count turun ke 1,
	// count+1 = kode second yang masih ada (bentrok UNIQUE lama).
	if _, err := f.conn.Exec("DELETE FROM order_items WHERE order_id = ?", first.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.conn.Exec("DELETE FROM orders WHERE id = ?", first.ID); err != nil {
		t.Fatal(err)
	}
	_ = second
	if _, err := f.conn.Exec("ALTER TABLE orders DROP COLUMN suppress_ticket"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.conn.Exec("UPDATE tables SET finished = 1 WHERE id = 1"); err != nil {
		t.Fatal(err)
	}
	status, resp := f.do(t, f.srv.AddBillFoodByTable, map[string]string{"id": "1"}, map[string]any{
		"items":           []map[string]any{{"menu_id": f.menuC, "qty": 1}},
		"idempotency_key": "tambah-db-lama-terkunci",
	})
	mustStatus(t, status, http.StatusCreated, resp)
	if resp["finished"] != true {
		t.Fatalf("kunci pelanggan harus tetap: %v", resp["finished"])
	}
	var source string
	var suppress int
	if err := f.conn.QueryRow(
		"SELECT source, suppress_ticket FROM orders WHERE table_id = 1 ORDER BY id DESC LIMIT 1").
		Scan(&source, &suppress); err != nil {
		t.Fatal(err)
	}
	if source != "kasir_manual" || suppress != 1 {
		t.Fatalf("source/suppress = %s/%d, mau kasir_manual/1", source, suppress)
	}
}
