package handlers

import (
	"fmt"
	"net/http"
	"testing"
)

// Menu uji varian nasi dibuat di kategori sendiri supaya nama/kategori
// pengecualian (bakso/mie/bubur/minuman) bisa diuji apa adanya.
func riceTestMenu(t *testing.T, f *billEditFixture, category, name string, price, active int) int64 {
	t.Helper()
	var catID int64
	err := f.conn.QueryRow("SELECT id FROM categories WHERE name = ?", category).Scan(&catID)
	if err != nil {
		if err := f.conn.QueryRow(
			"INSERT INTO categories(name, sort_order) VALUES(?, 98) RETURNING id", category,
		).Scan(&catID); err != nil {
			t.Fatal(err)
		}
	}
	res, err := f.conn.Exec(
		`INSERT INTO menu_items(category_id, name, price, stock, is_active, tax_rate_type, created_at)
		 VALUES(?, ?, ?, -1, ?, 'standard', ?)`, catID, name, price, active, nowStr())
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return id
}

func riceOptions(t *testing.T, f *billEditFixture, menuID int64) [][3]any {
	t.Helper()
	rows, err := f.conn.Query(
		`SELECT vo.id, vo.name, vo.price_delta FROM variant_options vo
		 JOIN variants v ON v.id = vo.variant_id
		 WHERE v.menu_id = ? AND lower(trim(v.name)) = 'nasi' ORDER BY vo.id`, menuID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := [][3]any{}
	for rows.Next() {
		var id int64
		var name string
		var delta int
		if err := rows.Scan(&id, &name, &delta); err != nil {
			t.Fatal(err)
		}
		out = append(out, [3]any{id, name, delta})
	}
	return out
}

func TestPasangVarianNasiIdempotenPengecualianDanPreservasi(t *testing.T) {
	f := setupBillEditTest(t)
	nasiAyam := riceTestMenu(t, f, "Makanan", "Nasi Ayam Bakar", 1500, 1)
	sate := riceTestMenu(t, f, "Makanan", "Sate Ayam", 1200, 1)
	spesial := riceTestMenu(t, f, "Makanan", "Nasi Rendang Spesial", 1800, 1)
	bakso := riceTestMenu(t, f, "Makanan", "Bakso Gede", 1500, 1)
	mie := riceTestMenu(t, f, "Makanan", "Mie Ayam Bakso", 1500, 1)
	bubur := riceTestMenu(t, f, "Makanan", "Bubur Ayam", 700, 1)
	esTeh := riceTestMenu(t, f, "Minuman", "Es Teh", 300, 1)
	kopi := riceTestMenu(t, f, "Minuman", "Kopi Hitam", 400, 1)
	nonaktif := riceTestMenu(t, f, "Makanan", "Nasi Bebek Goreng", 1700, 0)

	// Grup varian lain yang harus utuh, plus grup Nasi lama yang salah
	// (urutan terbalik, delta salah, ada opsi ekstra) di menu sate.
	if _, err := f.conn.Exec(
		"INSERT INTO variants(menu_id, name) VALUES(?, 'Level Pedas')", nasiAyam); err != nil {
		t.Fatal(err)
	}
	var pedasID int64
	if err := f.conn.QueryRow(
		"SELECT id FROM variants WHERE menu_id = ? AND name = 'Level Pedas'", nasiAyam,
	).Scan(&pedasID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.conn.Exec(
		"INSERT INTO variant_options(variant_id, name, price_delta) VALUES(?, 'Pedas', 0)", pedasID); err != nil {
		t.Fatal(err)
	}
	res, err := f.conn.Exec("INSERT INTO variants(menu_id, name) VALUES(?, 'nasi')", sate)
	if err != nil {
		t.Fatal(err)
	}
	oldRiceID, _ := res.LastInsertId()
	for _, opt := range []struct {
		name  string
		delta int
	}{{"Nasi Uduk", 50}, {"Nasi Merah", 80}, {"Nasi Biasa", 20}} {
		if _, err := f.conn.Exec(
			"INSERT INTO variant_options(variant_id, name, price_delta) VALUES(?, ?, ?)",
			oldRiceID, opt.name, opt.delta); err != nil {
			t.Fatal(err)
		}
	}

	ids := []int64{nasiAyam, sate, spesial, bakso, mie, bubur, esTeh, kopi, nonaktif, 999999, nasiAyam}
	install := func() (int, map[string]any) {
		return f.do(t, f.srv.InstallRiceVariant, nil, map[string]any{"menu_ids": ids})
	}
	status, resp := install()
	mustStatus(t, status, http.StatusOK, resp)
	// Terpasang: nasiAyam + spesial (baru), sate (dirapikan).
	// Dilewati: bakso, mie, bubur, es teh, kopi, nonaktif, tidak ada.
	if num(resp, "applied") != 3 || num(resp, "created") != 2 ||
		num(resp, "updated") != 1 || num(resp, "unchanged") != 0 {
		t.Fatalf("hasil pasang pertama salah: %v", resp)
	}
	if skipped, _ := resp["skipped"].([]any); len(skipped) != 7 {
		t.Fatalf("skipped harus 7, dapat %v", resp["skipped"])
	}
	for _, menuID := range []int64{nasiAyam, sate, spesial} {
		opts := riceOptions(t, f, menuID)
		if len(opts) != 2 || opts[0][1] != "Nasi Biasa" || opts[0][2] != 0 ||
			opts[1][1] != "Nasi Uduk" || opts[1][2] != 100 {
			t.Fatalf("opsi nasi menu %d salah: %v", menuID, opts)
		}
	}
	for _, menuID := range []int64{bakso, mie, bubur, esTeh, kopi, nonaktif} {
		if opts := riceOptions(t, f, menuID); len(opts) != 0 {
			t.Fatalf("menu %d seharusnya dilewati, dapat opsi %v", menuID, opts)
		}
	}
	// Grup lain utuh.
	if n := f.count(t,
		"SELECT COUNT(*) FROM variant_options WHERE variant_id = ? AND name = 'Pedas'", pedasID); n != 1 {
		t.Fatalf("grup Level Pedas berubah")
	}
	// Nama grup lama dirapikan jadi "Nasi".
	var groupName string
	if err := f.conn.QueryRow("SELECT name FROM variants WHERE id = ?", oldRiceID).Scan(&groupName); err != nil {
		t.Fatal(err)
	}
	if groupName != "Nasi" {
		t.Fatalf("nama grup %q mau Nasi", groupName)
	}

	// Idempoten: pasang lagi = semua unchanged, id opsi tidak berubah.
	before := riceOptions(t, f, nasiAyam)
	status, resp = install()
	mustStatus(t, status, http.StatusOK, resp)
	if num(resp, "applied") != 3 || num(resp, "created") != 0 ||
		num(resp, "updated") != 0 || num(resp, "unchanged") != 3 {
		t.Fatalf("pasang kedua harus unchanged semua: %v", resp)
	}
	after := riceOptions(t, f, nasiAyam)
	if fmt.Sprint(before) != fmt.Sprint(after) {
		t.Fatalf("id opsi berubah saat idempoten: %v -> %v", before, after)
	}
	if n := f.count(t,
		"SELECT COUNT(*) FROM variants WHERE menu_id = ? AND lower(trim(name)) = 'nasi'", nasiAyam); n != 1 {
		t.Fatalf("grup Nasi harus tepat satu, dapat %d", n)
	}

	// Body kosong ditolak.
	status, _ = f.do(t, f.srv.InstallRiceVariant, nil, map[string]any{"menu_ids": []int64{}})
	mustStatus(t, status, http.StatusBadRequest, nil)
}

func TestOrderDanTambahMakananVarianNasi(t *testing.T) {
	f := setupBillEditTest(t)
	menuID := riceTestMenu(t, f, "Makanan", "Nasi Ayam Goreng", 1000, 1)
	status, resp := f.do(t, f.srv.InstallRiceVariant, nil,
		map[string]any{"menu_ids": []int64{menuID}})
	mustStatus(t, status, http.StatusOK, resp)
	opts := riceOptions(t, f, menuID)
	biasaID, udukID := opts[0][0].(int64), opts[1][0].(int64)

	// Tanpa pilihan nasi: default Nasi Biasa, harga tetap 1000 (+10%).
	order, dup, err := f.srv.createOrder(createOrderInput{
		TableID: 1,
		Items:   []orderItemInput{{MenuID: menuID, Qty: 1}},
		IdemKey: f.key("nasi-default"),
	}, "customer", true)
	if err != nil || dup {
		t.Fatalf("createOrder default: dup=%v err=%v", dup, err)
	}
	if order.Total != 1100 || len(order.Items) != 1 ||
		len(order.Items[0].Variants) != 1 ||
		order.Items[0].Variants[0].(map[string]any)["option"] != "Nasi Biasa" {
		t.Fatalf("default nasi biasa salah: %+v", order.Items)
	}

	// Nasi Uduk: +100 per porsi.
	order, dup, err = f.srv.createOrder(createOrderInput{
		TableID: 1,
		Items:   []orderItemInput{{MenuID: menuID, Qty: 2, VariantOptionIDs: []int64{udukID}}},
		IdemKey: f.key("nasi-uduk"),
	}, "customer", true)
	if err != nil || dup {
		t.Fatalf("createOrder uduk: dup=%v err=%v", dup, err)
	}
	if order.Items[0].PriceSnapshot != 1100 || order.Items[0].Subtotal != 2200 ||
		order.Items[0].Variants[0].(map[string]any)["option"] != "Nasi Uduk" {
		t.Fatalf("harga uduk salah: %+v", order.Items[0])
	}
	_ = biasaID

	// Tambah Makanan kasir: baris Biasa dan Uduk terpisah, harga beda.
	status, resp = f.do(t, f.srv.AddBillFoodByTable,
		map[string]string{"id": "1"},
		map[string]any{
			"items": []map[string]any{
				{"menu_id": menuID, "qty": 1, "variant_option_ids": []int64{biasaID}},
				{"menu_id": menuID, "qty": 1, "variant_option_ids": []int64{udukID}, "note": "sambal pisah"},
			},
			"idempotency_key": f.key("tambah-nasi"),
		})
	mustStatus(t, status, http.StatusCreated, resp)
	// Subtotal: 1000 + 2200 + (1000+1100) = 5300, pajak 10% = 530.
	if num(resp, "subtotal") != 5300 || num(resp, "total") != 5830 {
		t.Fatalf("total tambah makanan nasi salah: %v", resp)
	}
	if n := f.count(t,
		`SELECT COUNT(*) FROM order_items WHERE menu_id = ? AND variants_json LIKE '%Nasi Uduk%'`,
		menuID); n != 2 {
		t.Fatalf("snapshot Nasi Uduk harus 2 baris, dapat %d", n)
	}
	if n := f.count(t,
		`SELECT COUNT(*) FROM order_items WHERE menu_id = ? AND note = 'sambal pisah'`,
		menuID); n != 1 {
		t.Fatalf("catatan tambah makanan hilang")
	}
	// Opsi dari menu lain ditolak.
	other := riceTestMenu(t, f, "Makanan", "Nasi Ikan Bakar", 1600, 1)
	_, _, err = f.srv.createOrder(createOrderInput{
		TableID: 2,
		Items:   []orderItemInput{{MenuID: other, Qty: 1, VariantOptionIDs: []int64{udukID}}},
		IdemKey: f.key("nasi-salah-menu"),
	}, "customer", true)
	if err == nil {
		t.Fatalf("opsi varian menu lain harus ditolak")
	}
}
