package handlers

import (
	"fmt"
	"net/http"
	"path/filepath"
	"testing"

	"salira-backend/internal/db"
)

// Satu kode SLR per kunjungan meja: checkout berulang, manual kasir,
// Tambah Makanan, dan barang toko nempel kode yang sama; batch tetap
// terpisah. Sesudah lunas atau batal semua, kunjungan berikutnya
// dapat kode baru.
func TestSatuKodePerKunjunganMeja(t *testing.T) {
	f := setupBillEditTest(t)
	o1 := f.order(t, 1, f.menuA, 1) // 1100
	o2 := f.order(t, 1, f.menuB, 1) // HP lain semeja, 1650
	if o2.BillCode != o1.BillCode {
		t.Fatalf("checkout kedua kode %s mau sama %s", o2.BillCode, o1.BillCode)
	}
	manual, dup, err := f.srv.createOrder(createOrderInput{
		TableID: 1, Items: []orderItemInput{{MenuID: f.menuC, Qty: 1}}, IdemKey: f.key("manual"),
	}, "kasir_manual", true)
	if err != nil || dup {
		t.Fatalf("manual dup=%v err=%v", dup, err)
	}
	if manual.BillCode != o1.BillCode {
		t.Fatalf("manual kode %s mau sama %s", manual.BillCode, o1.BillCode)
	}
	// Tambah Makanan kasir + barang toko: kode kunjungan sama.
	status, resp := f.do(t, f.srv.AddBillFoodByTable, map[string]string{"id": "1"}, map[string]any{
		"items":           []map[string]any{{"menu_id": f.menuC, "qty": 1}},
		"idempotency_key": "kode-tambah-makanan",
	})
	mustStatus(t, status, http.StatusCreated, resp)
	if resp["bill_code"] != o1.BillCode {
		t.Fatalf("tambah makanan bill_code %v mau %s", resp["bill_code"], o1.BillCode)
	}
	status, resp = f.addShop(t, 1, f.prodP, 1, "kode-tambah-toko")
	mustStatus(t, status, http.StatusCreated, resp)
	if resp["bill_code"] != o1.BillCode {
		t.Fatalf("tambah toko bill_code %v mau %s", resp["bill_code"], o1.BillCode)
	}
	bill := f.bill(t, 1)
	if bill.BillCode != o1.BillCode || len(bill.Orders) != 4 {
		t.Fatalf("tagihan kode %s orders %d mau %s/4 batch", bill.BillCode, len(bill.Orders), o1.BillCode)
	}
	for _, o := range bill.Orders {
		if o.BillCode != o1.BillCode {
			t.Fatalf("batch %d kode %s mau %s", o.ID, o.BillCode, o1.BillCode)
		}
	}
	// Batal satu batch (60 detik pelanggan) tidak menutup kunjungan
	// dan tidak menghalangi bayar pakai kode yang sama.
	status, resp = f.do(t, f.srv.CustomerCancelOrder,
		map[string]string{"id": fmt.Sprint(o2.ID)},
		map[string]any{"table_key": f.srv.tableLinkKey(1)})
	mustStatus(t, status, http.StatusOK, resp)
	bill = f.bill(t, 1)
	status, resp = f.pay(t, o1.BillCode, bill.Total, bill.Total, "kode-bayar")
	mustStatus(t, status, http.StatusOK, resp)
	if resp["bill_code"] != o1.BillCode {
		t.Fatalf("struk bayar bill_code %v mau %s", resp["bill_code"], o1.BillCode)
	}
	// Kunjungan berikutnya: kode baru.
	o3 := f.order(t, 1, f.menuA, 1)
	if o3.BillCode == o1.BillCode {
		t.Fatalf("sesudah lunas kode harus baru, masih %s", o3.BillCode)
	}
	// Batal semua: kunjungan berikutnya kode baru lagi.
	status, resp = f.do(t, f.srv.CancelBillByCode,
		map[string]string{"bill_code": o3.BillCode},
		map[string]any{"reason": "Tamu pergi", "idempotency_key": "kode-batal-semua"})
	mustStatus(t, status, http.StatusOK, resp)
	o4 := f.order(t, 1, f.menuA, 1)
	if o4.BillCode == o3.BillCode || o4.BillCode == o1.BillCode {
		t.Fatalf("sesudah batal semua kode harus baru, dapat %s", o4.BillCode)
	}
}

// Migrasi 014 di bentuk database lama: orders bill_code UNIQUE,
// baris aktif/lunas/batal dan FK anak tetap utuh, lalu kode yang
// sama bisa dipakai batch berikutnya.
func TestMigrasiSatuKodeDatabaseLama(t *testing.T) {
	conn, err := db.Open(filepath.Join(t.TempDir(), "lama.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	stmts := []string{
		`CREATE TABLE tables (id INTEGER PRIMARY KEY AUTOINCREMENT, number INTEGER NOT NULL UNIQUE)`,
		`CREATE TABLE orders (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			bill_code TEXT NOT NULL UNIQUE,
			table_id INTEGER NOT NULL REFERENCES tables(id),
			source TEXT NOT NULL DEFAULT 'customer' CHECK (source IN ('customer', 'kasir_manual')),
			status TEXT NOT NULL DEFAULT 'baru' CHECK (status IN ('baru', 'dimasak', 'siap', 'lunas', 'batal')),
			subtotal INTEGER NOT NULL DEFAULT 0, total INTEGER NOT NULL DEFAULT 0,
			created_at TEXT NOT NULL, suppress_ticket INTEGER NOT NULL DEFAULT 0)`,
		`CREATE TABLE order_items (id INTEGER PRIMARY KEY AUTOINCREMENT, order_id INTEGER NOT NULL REFERENCES orders(id))`,
		`CREATE INDEX idx_orders_table_status ON orders(table_id, status)`,
		`CREATE INDEX idx_orders_bill_code ON orders(bill_code)`,
		`INSERT INTO tables(number) VALUES(9)`,
		`INSERT INTO orders(bill_code, table_id, status, subtotal, total, created_at) VALUES('SLR-9-001', 1, 'siap', 1000, 1100, '2027-01-02T00:00:00Z')`,
		`INSERT INTO orders(bill_code, table_id, status, subtotal, total, created_at) VALUES('SLR-9-002', 1, 'lunas', 1000, 1100, '2027-01-01T00:00:00Z')`,
		`INSERT INTO order_items(order_id) VALUES(1)`,
	}
	for _, stmt := range stmts {
		if _, err := conn.Exec(stmt); err != nil {
			t.Fatalf("seed lama %q: %v", stmt[:40], err)
		}
	}
	for i := 0; i < 2; i++ { // aman berulang tiap start
		if err := db.EnsureOneBillCodeSchema(conn); err != nil {
			t.Fatalf("migrasi ke-%d: %v", i+1, err)
		}
	}
	var orders, items, fkViolations int
	if err := conn.QueryRow("SELECT COUNT(*) FROM orders").Scan(&orders); err != nil || orders != 2 {
		t.Fatalf("orders sesudah migrasi %d err %v mau 2", orders, err)
	}
	if err := conn.QueryRow("SELECT COUNT(*) FROM order_items oi JOIN orders o ON o.id = oi.order_id").Scan(&items); err != nil || items != 1 {
		t.Fatalf("order_items sesudah migrasi %d err %v mau 1", items, err)
	}
	rows, err := conn.Query("PRAGMA foreign_key_check")
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		fkViolations++
	}
	rows.Close()
	if fkViolations != 0 {
		t.Fatalf("foreign_key_check %d pelanggaran", fkViolations)
	}
	// Batch berikutnya memakai kode kunjungan aktif yang sama.
	if _, err := conn.Exec(
		`INSERT INTO orders(bill_code, table_id, status, subtotal, total, created_at)
		 VALUES('SLR-9-001', 1, 'baru', 500, 550, '2027-01-02T01:00:00Z')`); err != nil {
		t.Fatalf("insert kode sama sesudah migrasi: %v", err)
	}
	var maxID int64
	if err := conn.QueryRow("SELECT MAX(id) FROM orders").Scan(&maxID); err != nil || maxID != 3 {
		t.Fatalf("id sesudah migrasi %d err %v mau 3 (AUTOINCREMENT tidak mundur)", maxID, err)
	}
}
