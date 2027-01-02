package handlers

import (
	"net/http"
	"testing"
)

// Guard anti salah meja: checkout pelanggan wajib mengirim
// table_number yang sama dengan nomor meja milik table_id, plus
// table_key QR meja itu. Tanpa nomor / nomor beda / kode meja lain
// ditolak dan tidak membuat order. Pesanan manual kasir (staf login)
// tidak wajib table_number.
func TestGuardAntiSalahMejaCheckout(t *testing.T) {
	f := setupBillEditTest(t)
	// Meja nomor 15 dengan id berbeda dari nomornya (id 9 sesudah
	// seed meja 1-8): membuktikan guard mencocokkan nomor, bukan id.
	res, err := f.conn.Exec(
		`INSERT INTO tables(number, name, qr_code, status, created_at)
		 VALUES(15, 'Meja 15', '', 'kosong', ?)`, nowStr())
	if err != nil {
		t.Fatal(err)
	}
	table15ID, _ := res.LastInsertId()
	if table15ID == 15 {
		t.Fatalf("id meja 15 = %d, test ini butuh id != nomor", table15ID)
	}

	checkout := func(body map[string]any) (int, map[string]any) {
		body["items"] = []map[string]any{{"menu_id": f.menuA, "qty": 1}}
		if _, ok := body["idempotency_key"]; !ok {
			body["idempotency_key"] = f.key("guard")
		}
		return f.do(t, f.srv.CreateOrder, nil, body)
	}
	orderCount := func() int {
		var n int
		if err := f.conn.QueryRow("SELECT COUNT(*) FROM orders").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	// Cocok semua: lolos, masuk meja yang benar.
	status, resp := checkout(map[string]any{
		"table_id": 1, "table_number": 1, "table_key": f.srv.tableLinkKey(1),
	})
	mustStatus(t, status, http.StatusCreated, resp)
	if num(resp, "table_number") != 1 {
		t.Fatalf("table_number jawaban %v mau 1", resp["table_number"])
	}

	// Tanpa table_number (tab frontend lama): ditolak, bukan diterima.
	status, resp = checkout(map[string]any{
		"table_id": 1, "table_key": f.srv.tableLinkKey(1),
	})
	mustStatus(t, status, http.StatusBadRequest, resp)

	// table_number beda dari table_id, kode untuk table_id: ditolak.
	status, resp = checkout(map[string]any{
		"table_id": 1, "table_number": 2, "table_key": f.srv.tableLinkKey(1),
	})
	mustStatus(t, status, http.StatusBadRequest, resp)

	// table_number + kode kompak meja 2, tapi table_id meja 1: ditolak.
	status, resp = checkout(map[string]any{
		"table_id": 1, "table_number": 2, "table_key": f.srv.tableLinkKey(2),
	})
	mustStatus(t, status, http.StatusBadRequest, resp)

	// Nomor cocok tapi kode QR meja lain: ditolak seperti link palsu.
	status, resp = checkout(map[string]any{
		"table_id": 1, "table_number": 1, "table_key": f.srv.tableLinkKey(2),
	})
	mustStatus(t, status, http.StatusNotFound, resp)

	// table_id tidak ada: ditolak.
	status, resp = checkout(map[string]any{
		"table_id": 999, "table_number": 999, "table_key": f.srv.tableLinkKey(999),
	})
	mustStatus(t, status, http.StatusNotFound, resp)

	if n := orderCount(); n != 1 {
		t.Fatalf("order sesudah semua penolakan = %d mau 1 (hanya yang cocok)", n)
	}

	// Meja 15: nomor 15 + kode 15 lolos walau id-nya bukan 15;
	// mengirim id sebagai nomor ditolak.
	status, resp = checkout(map[string]any{
		"table_id": table15ID, "table_number": 15, "table_key": f.srv.tableLinkKey(15),
	})
	mustStatus(t, status, http.StatusCreated, resp)
	if num(resp, "table_number") != 15 {
		t.Fatalf("table_number jawaban %v mau 15", resp["table_number"])
	}
	status, resp = checkout(map[string]any{
		"table_id": table15ID, "table_number": table15ID, "table_key": f.srv.tableLinkKey(15),
	})
	mustStatus(t, status, http.StatusBadRequest, resp)

	// Manual kasir tanpa table_number tetap bisa (staf sudah login).
	status, resp = f.do(t, f.srv.CreateManualOrder, nil, map[string]any{
		"table_id":        1,
		"items":           []map[string]any{{"menu_id": f.menuA, "qty": 1}},
		"send_to_kitchen": true,
		"idempotency_key": f.key("guard-manual"),
	})
	mustStatus(t, status, http.StatusCreated, resp)
	if n := orderCount(); n != 3 {
		t.Fatalf("order akhir = %d mau 3 (meja 1, meja 15, manual)", n)
	}
}
