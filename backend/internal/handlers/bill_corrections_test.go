package handlers

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"salira-backend/internal/db"
	"salira-backend/internal/sse"
)

type billEditFixture struct {
	srv      *Server
	conn     *sql.DB
	menuA    int64 // 1000 standar, stok tidak dilacak
	menuB    int64 // 1500 standar
	menuC    int64 // 800 standar
	menuOff  int64 // 2000 standar, tidak disajikan
	menuE    int64 // 1200 standar, stok 5
	menuF    int64 // 1300 standar, stok 1
	menuG    int64 // 1100 standar (mode included)
	menuH    int64 // 2200 standar (mode included)
	prodP    int64 // 500 ringan, stok 5
	prodQ    int64 // 1080 ringan, stok tidak dilacak
	keySeq   int
	tableSeq int64
}

func setupBillEditTest(t *testing.T) *billEditFixture {
	t.Helper()
	conn, err := db.Open(filepath.Join(t.TempDir(), "salira-test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	migrate := func(name string) string {
		raw, err := os.ReadFile(filepath.Join("..", "..", "migrations", name))
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	for _, name := range []string{"001_schema.sql", "005_shop.sql", "006_tabehodai.sql", "007_tabehodai_items.sql"} {
		if err := db.Migrate(conn, migrate(name)); err != nil {
			t.Fatalf("migrasi %s: %v", name, err)
		}
	}
	if err := db.EnsureTaxRateColumns(conn); err != nil {
		t.Fatal(err)
	}
	if err := db.EnsureIdempotencyColumns(conn); err != nil {
		t.Fatal(err)
	}
	// Migrasi 010 harus aman dijalankan berulang (setiap start).
	for i := 0; i < 2; i++ {
		if err := db.EnsureBillEditSchema(conn, migrate("010_edit_tagihan.sql")); err != nil {
			t.Fatalf("EnsureBillEditSchema ke-%d: %v", i+1, err)
		}
	}
	// Migrasi 011 juga aman berulang dan memasang promo awal sekali.
	for i := 0; i < 2; i++ {
		if err := db.EnsurePromoCancelHistorySchema(conn, migrate("011_promo_batal_edit_history.sql")); err != nil {
			t.Fatalf("EnsurePromoCancelHistorySchema ke-%d: %v", i+1, err)
		}
	}
	// Migrasi 012 juga aman berulang (CHECK action dilebarkan).
	for i := 0; i < 2; i++ {
		if err := db.EnsureBillFoodDeleteSchema(conn); err != nil {
			t.Fatalf("EnsureBillFoodDeleteSchema ke-%d: %v", i+1, err)
		}
	}
	// Migrasi 013 audit struk perusahaan, aman berulang.
	for i := 0; i < 2; i++ {
		if err := db.EnsureCompanyReceiptSchema(conn, migrate("013_struk_perusahaan.sql")); err != nil {
			t.Fatalf("EnsureCompanyReceiptSchema ke-%d: %v", i+1, err)
		}
	}
	// Migrasi 014 satu kode per kunjungan, aman berulang.
	for i := 0; i < 2; i++ {
		if err := db.EnsureOneBillCodeSchema(conn); err != nil {
			t.Fatalf("EnsureOneBillCodeSchema ke-%d: %v", i+1, err)
		}
	}
	if err := db.Seed(conn); err != nil {
		t.Fatal(err)
	}
	if err := db.SeedShop(conn); err != nil {
		t.Fatal(err)
	}

	f := &billEditFixture{conn: conn}
	f.srv = &Server{
		DB: conn, Broker: sse.NewBroker(),
		JWTSecret: strings.Repeat("s", 32), TableLinkSecret: strings.Repeat("t", 32),
		CustomerBaseURL: "http://localhost:5173", UploadDir: t.TempDir(),
	}
	var catID int64
	if err := conn.QueryRow("INSERT INTO categories(name, sort_order) VALUES('Tes', 99) RETURNING id").Scan(&catID); err != nil {
		t.Fatal(err)
	}
	menu := func(name string, price, stock, active int) int64 {
		res, err := conn.Exec(
			`INSERT INTO menu_items(category_id, name, price, stock, is_active, tax_rate_type, created_at)
			 VALUES(?, ?, ?, ?, ?, 'standard', ?)`, catID, name, price, stock, active, nowStr())
		if err != nil {
			t.Fatal(err)
		}
		id, _ := res.LastInsertId()
		return id
	}
	f.menuA = menu("Menu A", 1000, -1, 1)
	f.menuB = menu("Menu B", 1500, -1, 1)
	f.menuC = menu("Menu C", 800, -1, 1)
	f.menuOff = menu("Menu Mati", 2000, -1, 0)
	f.menuE = menu("Menu E", 1200, 5, 1)
	f.menuF = menu("Menu F", 1300, 1, 1)
	f.menuG = menu("Menu G", 1100, -1, 1)
	f.menuH = menu("Menu H", 2200, -1, 1)

	var shopCatID int64
	if err := conn.QueryRow("INSERT INTO shop_categories(name, sort_order) VALUES('Tes Toko', 99) RETURNING id").Scan(&shopCatID); err != nil {
		t.Fatal(err)
	}
	product := func(name string, price, stock int) int64 {
		res, err := conn.Exec(
			`INSERT INTO shop_products(category_id, name, price, stock, is_active, tax_rate_type, created_at)
			 VALUES(?, ?, ?, ?, 1, 'reduced', ?)`, shopCatID, name, price, stock, nowStr())
		if err != nil {
			t.Fatal(err)
		}
		id, _ := res.LastInsertId()
		return id
	}
	f.prodP = product("Produk P", 500, 5)
	f.prodQ = product("Produk Q", 1080, -1)
	return f
}

func (f *billEditFixture) key(prefix string) string {
	f.keySeq++
	return fmt.Sprintf("%s-%d", prefix, f.keySeq)
}

// do memanggil handler sebagai kasir login, mengembalikan status + JSON.
func (f *billEditFixture) do(t *testing.T, handler http.HandlerFunc, pathValues map[string]string, body any) (int, map[string]any) {
	t.Helper()
	raw, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, "/api/test", strings.NewReader(string(raw)))
	for k, v := range pathValues {
		req.SetPathValue(k, v)
	}
	ctx := context.WithValue(req.Context(), userKey{}, AuthUser{ID: 2, Username: "kasir", Role: "kasir"})
	req = req.WithContext(ctx)
	rec := httptest.NewRecorder()
	handler(rec, req)
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("jawaban bukan JSON (%d): %s", rec.Code, rec.Body.String())
	}
	return rec.Code, out
}

func num(m map[string]any, key string) int {
	v, _ := m[key].(float64)
	return int(v)
}

func (f *billEditFixture) order(t *testing.T, tableID, menuID int64, qty int) *Order {
	t.Helper()
	order, dup, err := f.srv.createOrder(createOrderInput{
		TableID: tableID,
		Items:   []orderItemInput{{MenuID: menuID, Qty: qty}},
		IdemKey: f.key("order"),
	}, "customer", true)
	if err != nil || dup {
		t.Fatalf("createOrder: dup=%v err=%v", dup, err)
	}
	return order
}

func (f *billEditFixture) bill(t *testing.T, tableID int64) *Bill {
	t.Helper()
	bill, err := f.srv.computeBill(tableID)
	if err != nil {
		t.Fatalf("computeBill meja %d: %v", tableID, err)
	}
	return bill
}

func (f *billEditFixture) replace(t *testing.T, tableID, itemID, newMenuID int64, qty int, reason, key string) (int, map[string]any) {
	t.Helper()
	return f.do(t, f.srv.ReplaceBillItemByTable,
		map[string]string{"id": fmt.Sprint(tableID)},
		map[string]any{"order_item_id": itemID, "new_menu_id": newMenuID, "qty": qty, "reason": reason, "idempotency_key": key})
}

func (f *billEditFixture) addShop(t *testing.T, tableID, productID int64, qty int, key string) (int, map[string]any) {
	t.Helper()
	return f.do(t, f.srv.AddBillShopItemByTable,
		map[string]string{"id": fmt.Sprint(tableID)},
		map[string]any{"product_id": productID, "qty": qty, "idempotency_key": key})
}

func (f *billEditFixture) addShopBatch(t *testing.T, tableID int64, items []map[string]any, key string) (int, map[string]any) {
	t.Helper()
	return f.do(t, f.srv.AddBillShopItemByTable,
		map[string]string{"id": fmt.Sprint(tableID)},
		map[string]any{"items": items, "idempotency_key": key})
}

func (f *billEditFixture) removeShop(t *testing.T, tableID, itemID int64, reason, key string) (int, map[string]any) {
	t.Helper()
	return f.do(t, f.srv.RemoveBillShopItemByTable,
		map[string]string{"id": fmt.Sprint(tableID), "item_id": fmt.Sprint(itemID)},
		map[string]any{"reason": reason, "idempotency_key": key})
}

func (f *billEditFixture) pay(t *testing.T, billCode string, amountPaid, expectedTotal int, key string) (int, map[string]any) {
	t.Helper()
	body := map[string]any{"amount_paid": amountPaid, "expected_total": expectedTotal, "method": "tunai"}
	if key != "" {
		body["idempotency_key"] = key
	}
	return f.do(t, f.srv.PayByBillCode, map[string]string{"bill_code": billCode}, body)
}

func (f *billEditFixture) stock(t *testing.T, table string, id int64) int {
	t.Helper()
	var stock int
	if err := f.conn.QueryRow("SELECT stock FROM "+table+" WHERE id = ?", id).Scan(&stock); err != nil {
		t.Fatal(err)
	}
	return stock
}

func (f *billEditFixture) count(t *testing.T, query string, args ...any) int {
	t.Helper()
	var n int
	if err := f.conn.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func mustStatus(t *testing.T, got, want int, resp map[string]any) {
	t.Helper()
	if got != want {
		t.Fatalf("status %d mau %d, jawaban: %v", got, want, resp)
	}
}

func TestTukarNaikTurunDanAudit(t *testing.T) {
	f := setupBillEditTest(t)
	order := f.order(t, 1, f.menuA, 1) // 1000 + pajak 10% = 1100
	if order.Total != 1100 {
		t.Fatalf("total awal %d mau 1100", order.Total)
	}
	itemA := order.Items[0].ID

	// Naik: A(1000) -> B(1500), total 1100 -> 1650.
	status, resp := f.replace(t, 1, itemA, f.menuB, 1, "salah catat, yang disajikan Menu B", "tukar-naik")
	mustStatus(t, status, http.StatusCreated, resp)
	if num(resp, "total") != 1650 || num(resp, "table_number") != 1 {
		t.Fatalf("respons koreksi harus Bill di level atas: %v", resp)
	}
	corr, _ := resp["correction"].(map[string]any)
	if corr["action"] != "replace_item" || corr["actor_username"] != "kasir" || corr["actor_name"] != "kasir" ||
		corr["reason"] != "salah catat, yang disajikan Menu B" ||
		num(corr, "before_total") != 1100 || num(corr, "after_total") != 1650 ||
		num(corr, "delta_total") != 550 || num(corr, "old_subtotal") != 1000 ||
		num(corr, "new_subtotal") != 1500 {
		t.Fatalf("audit koreksi naik salah: %v", corr)
	}
	bill := f.bill(t, 1)
	if bill.Subtotal != 1500 || bill.TaxAmount != 150 || bill.Total != 1650 {
		t.Fatalf("tagihan sesudah tukar naik: %+v", bill)
	}
	if len(bill.Corrections) != 1 || len(bill.ShopItems) != 0 {
		t.Fatalf("bill corrections/shop_items: %d/%d", len(bill.Corrections), len(bill.ShopItems))
	}
	got, err := f.srv.getOrder(order.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Total != 1650 || len(got.Items) != 2 ||
		got.Items[0].LineStatus != "voided" || got.Items[1].LineStatus != "active" ||
		got.Items[1].Name != "Menu B" {
		t.Fatalf("order sesudah tukar: total=%d items=%+v", got.Total, got.Items)
	}
	itemB := got.Items[1].ID

	// Turun: B(1500) -> C(800), total 1650 -> 880.
	status, resp = f.replace(t, 1, itemB, f.menuC, 1, "ternyata Menu C", "tukar-turun")
	mustStatus(t, status, http.StatusCreated, resp)
	corr, _ = resp["correction"].(map[string]any)
	if num(corr, "delta_total") != -770 || num(corr, "after_total") != 880 {
		t.Fatalf("audit koreksi turun salah: %v", corr)
	}
	got, _ = f.srv.getOrder(order.ID)
	if got.Subtotal != 800 || got.TaxAmount != 80 || got.Total != 880 {
		t.Fatalf("order sesudah tukar turun: %+v", got)
	}
	voided := 0
	for _, it := range got.Items {
		if it.LineStatus == "voided" {
			voided++
		}
	}
	if len(got.Items) != 3 || voided != 2 {
		t.Fatalf("item voided harus tetap ada bertanda: %+v", got.Items)
	}
	// Item voided tidak bisa ditukar lagi.
	status, resp = f.replace(t, 1, itemA, f.menuB, 1, "lagi", "tukar-voided")
	mustStatus(t, status, http.StatusConflict, resp)
}

func TestTukarStokMenuAtomik(t *testing.T) {
	f := setupBillEditTest(t)
	order := f.order(t, 1, f.menuE, 1) // stok E 5 -> 4
	if s := f.stock(t, "menu_items", f.menuE); s != 4 {
		t.Fatalf("stok E %d mau 4", s)
	}
	status, resp := f.replace(t, 1, order.Items[0].ID, f.menuF, 1, "tukar ke F", "tukar-stok")
	mustStatus(t, status, http.StatusCreated, resp)
	if s := f.stock(t, "menu_items", f.menuE); s != 5 {
		t.Fatalf("stok E sesudah tukar %d mau 5 (kembali)", s)
	}
	if s := f.stock(t, "menu_items", f.menuF); s != 0 {
		t.Fatalf("stok F sesudah tukar %d mau 0", s)
	}
	// Qty melebihi stok pengganti: ditolak utuh, item tetap aktif.
	got, _ := f.srv.getOrder(order.ID)
	activeID := got.Items[1].ID
	status, resp = f.replace(t, 1, activeID, f.menuE, 6, "qty kebanyakan", "tukar-stok-kurang")
	mustStatus(t, status, http.StatusBadRequest, resp)
	got, _ = f.srv.getOrder(order.ID)
	if got.Items[1].LineStatus != "active" || got.Total != 1430 { // 1300 + 130
		t.Fatalf("tukar gagal tidak boleh mengubah order: %+v", got)
	}
	if s := f.stock(t, "menu_items", f.menuE); s != 5 {
		t.Fatalf("stok E sesudah tukar gagal %d mau 5", s)
	}
}

func TestTukarSiapPaidBatalAlasanKosongMenuMati(t *testing.T) {
	f := setupBillEditTest(t)
	order := f.order(t, 2, f.menuA, 1)
	if _, err := f.conn.Exec("UPDATE orders SET status = 'siap' WHERE id = ?", order.ID); err != nil {
		t.Fatal(err)
	}
	itemID := order.Items[0].ID

	// Alasan kosong ditolak, item tetap aktif.
	status, resp := f.replace(t, 2, itemID, f.menuB, 1, "   ", "alasan-kosong")
	mustStatus(t, status, http.StatusBadRequest, resp)
	// Menu tidak disajikan ditolak.
	status, resp = f.replace(t, 2, itemID, f.menuOff, 1, "ke menu mati", "menu-mati")
	mustStatus(t, status, http.StatusBadRequest, resp)
	// Status siap tetap boleh ditukar.
	status, resp = f.replace(t, 2, itemID, f.menuB, 1, "sudah disajikan Menu B", "tukar-siap")
	mustStatus(t, status, http.StatusCreated, resp)

	// Lunas terkunci untuk koreksi dan tambah toko.
	status, resp = f.pay(t, order.BillCode, 1650, 1650, "bayar-siap")
	mustStatus(t, status, http.StatusOK, resp)
	got, _ := f.srv.getOrder(order.ID)
	activeID := got.Items[1].ID
	status, resp = f.replace(t, 2, activeID, f.menuC, 1, "sesudah lunas", "tukar-paid")
	mustStatus(t, status, http.StatusConflict, resp)
	status, resp = f.addShop(t, 2, f.prodP, 1, "tambah-paid")
	mustStatus(t, status, http.StatusConflict, resp)

	// Batal terkunci juga.
	orderBatal := f.order(t, 3, f.menuA, 1)
	status, resp = f.do(t, f.srv.CancelOrder, map[string]string{"id": fmt.Sprint(orderBatal.ID)}, map[string]any{})
	mustStatus(t, status, http.StatusOK, resp)
	status, resp = f.replace(t, 3, orderBatal.Items[0].ID, f.menuB, 1, "sesudah batal", "tukar-batal")
	mustStatus(t, status, http.StatusConflict, resp)
}

func TestGabungTokoStokSaatBayarExcluded(t *testing.T) {
	f := setupBillEditTest(t)
	order := f.order(t, 1, f.menuA, 1) // 1000 standar 10% -> 1100

	status, resp := f.addShop(t, 1, f.prodP, 2, "tambah-toko")
	mustStatus(t, status, http.StatusCreated, resp)
	// Stok TIDAK berkurang saat tambah, hanya saat bayar.
	if s := f.stock(t, "shop_products", f.prodP); s != 5 {
		t.Fatalf("stok toko sesudah tambah %d mau 5", s)
	}
	bill := f.bill(t, 1)
	// Gabungan: subtotal 2000, pajak standar 100 + ringan 80, total 2180.
	if bill.Subtotal != 2000 || bill.TaxAmount != 180 || bill.Total != 2180 || bill.TaxIncluded {
		t.Fatalf("tagihan gabungan salah: subtotal=%d pajak=%d total=%d included=%v",
			bill.Subtotal, bill.TaxAmount, bill.Total, bill.TaxIncluded)
	}
	if len(bill.TaxBreakdown) != 2 ||
		bill.TaxBreakdown[0].RateType != "standard" || bill.TaxBreakdown[0].Subtotal != 1000 || bill.TaxBreakdown[0].TaxAmount != 100 ||
		bill.TaxBreakdown[1].RateType != "reduced" || bill.TaxBreakdown[1].Subtotal != 1000 || bill.TaxBreakdown[1].TaxAmount != 80 {
		t.Fatalf("rincian dua tarif salah: %+v", bill.TaxBreakdown)
	}
	if len(bill.ShopItems) != 1 || bill.ShopItems[0].Status != "active" || bill.ShopItems[0].Qty != 2 {
		t.Fatalf("bill.shop_items salah: %+v", bill.ShopItems)
	}
	if len(bill.Corrections) != 1 || bill.Corrections[0].Action != "add_shop_item" ||
		bill.Corrections[0].DeltaTotal != 1080 {
		t.Fatalf("audit tambah toko salah: %+v", bill.Corrections)
	}

	// Satu payment, struk membawa shop_items, stok berkurang sekarang.
	status, resp = f.pay(t, order.BillCode, 3000, 2180, "bayar-gabung")
	mustStatus(t, status, http.StatusOK, resp)
	if num(resp, "total") != 2180 || num(resp, "change") != 820 {
		t.Fatalf("jawaban bayar salah: %v", resp)
	}
	shopItems, _ := resp["shop_items"].([]any)
	if len(shopItems) != 1 {
		t.Fatalf("payment shop_items: %v", resp["shop_items"])
	}
	if si, _ := shopItems[0].(map[string]any); si["status"] != "paid" || num(si, "qty") != 2 {
		t.Fatalf("payment shop item salah: %v", si)
	}
	if s := f.stock(t, "shop_products", f.prodP); s != 3 {
		t.Fatalf("stok toko sesudah bayar %d mau 3", s)
	}
	if n := f.count(t, "SELECT COUNT(*) FROM payments"); n != 1 {
		t.Fatalf("payments %d mau 1", n)
	}
	if _, err := f.srv.computeBill(1); err != sql.ErrNoRows {
		t.Fatalf("tagihan sesudah lunas harus kosong, err=%v", err)
	}
}

func TestTambahBanyakBarangTokoSekaliAtomik(t *testing.T) {
	f := setupBillEditTest(t)
	order := f.order(t, 1, f.menuA, 1) // 1000 standar 10% -> 1100

	// Pilih banyak barang sekaligus. Produk P sengaja dikirim dua
	// baris (2 + 1) dan harus digabung menjadi qty 3, Q qty 1.
	items := []map[string]any{
		{"product_id": f.prodQ, "qty": 1},
		{"product_id": f.prodP, "qty": 2},
		{"product_id": f.prodP, "qty": 1},
	}
	status, resp := f.addShopBatch(t, 1, items, "tambah-banyak")
	mustStatus(t, status, http.StatusCreated, resp)
	if resp["duplicate"] != false {
		t.Fatalf("batch pertama tidak boleh duplicate: %v", resp)
	}
	if added, _ := resp["corrections_added"].([]any); len(added) != 2 {
		t.Fatalf("corrections_added harus 2 audit barang: %v", resp["corrections_added"])
	}
	// Stok belum berkurang saat tambah, hanya saat bayar.
	if s := f.stock(t, "shop_products", f.prodP); s != 5 {
		t.Fatalf("stok P sesudah batch %d mau 5", s)
	}
	bill := f.bill(t, 1)
	// Menu 1000 + P 3x500 + Q 1080 = 3580. Pajak standar 100 +
	// ringan round(2580 x 8%) 206 = 306. Total 3886.
	if bill.Subtotal != 3580 || bill.TaxAmount != 306 || bill.Total != 3886 {
		t.Fatalf("tagihan batch salah: subtotal=%d pajak=%d total=%d", bill.Subtotal, bill.TaxAmount, bill.Total)
	}
	if len(bill.ShopItems) != 2 || bill.ShopItems[0].ProductID != f.prodP || bill.ShopItems[0].Qty != 3 ||
		bill.ShopItems[1].ProductID != f.prodQ || bill.ShopItems[1].Qty != 1 {
		t.Fatalf("shop_items batch salah: %+v", bill.ShopItems)
	}
	if len(bill.Corrections) != 2 {
		t.Fatalf("audit batch harus 2 baris: %+v", bill.Corrections)
	}
	// Audit berurutan: P menaikkan 1100 -> 2720, Q 2720 -> 3886.
	if bill.Corrections[0].NewName != "Produk P" || bill.Corrections[0].BeforeTotal != 1100 ||
		bill.Corrections[0].AfterTotal != 2720 || bill.Corrections[0].DeltaTotal != 1620 ||
		bill.Corrections[1].NewName != "Produk Q" || bill.Corrections[1].BeforeTotal != 2720 ||
		bill.Corrections[1].AfterTotal != 3886 || bill.Corrections[1].DeltaTotal != 1166 {
		t.Fatalf("audit before/after batch salah: %+v", bill.Corrections)
	}

	// Replay batch yang sama (urutan klik beda) tidak menambah lagi.
	status, resp = f.addShopBatch(t, 1, []map[string]any{
		{"product_id": f.prodP, "qty": 3},
		{"product_id": f.prodQ, "qty": 1},
	}, "tambah-banyak")
	mustStatus(t, status, http.StatusCreated, resp)
	if resp["duplicate"] != true {
		t.Fatalf("replay batch harus duplicate: %v", resp)
	}
	if n := f.count(t, "SELECT COUNT(*) FROM bill_shop_items WHERE status = 'active'"); n != 2 {
		t.Fatalf("bill_shop_items aktif sesudah replay %d mau 2", n)
	}
	if n := f.count(t, "SELECT COUNT(*) FROM bill_corrections WHERE action = 'add_shop_item'"); n != 2 {
		t.Fatalf("audit add sesudah replay %d mau 2", n)
	}
	// Kunci sama, isi batch beda -> 409.
	status, resp = f.addShopBatch(t, 1, []map[string]any{
		{"product_id": f.prodP, "qty": 3},
		{"product_id": f.prodQ, "qty": 2},
	}, "tambah-banyak")
	mustStatus(t, status, http.StatusConflict, resp)

	// Batch gagal harus atomik: satu barang tidak ditemukan atau
	// stok kurang berarti barang lain tidak ikut masuk.
	f.order(t, 2, f.menuA, 1)
	status, resp = f.addShopBatch(t, 2, []map[string]any{
		{"product_id": f.prodP, "qty": 1},
		{"product_id": int64(999999), "qty": 1},
	}, "batch-gagal-produk")
	mustStatus(t, status, http.StatusBadRequest, resp)
	status, resp = f.addShopBatch(t, 2, []map[string]any{
		{"product_id": f.prodQ, "qty": 1},
		{"product_id": f.prodP, "qty": 6},
	}, "batch-gagal-stok")
	mustStatus(t, status, http.StatusBadRequest, resp)
	bill2 := f.bill(t, 2)
	if len(bill2.ShopItems) != 0 || len(bill2.Corrections) != 0 || bill2.Total != 1100 {
		t.Fatalf("batch gagal tidak boleh meninggalkan barang/audit: %+v", bill2)
	}

	// Bayar sekali: kedua barang lunas, stok P berkurang sekali.
	status, resp = f.pay(t, order.BillCode, 3886, 3886, "bayar-batch")
	mustStatus(t, status, http.StatusOK, resp)
	if shopItems, _ := resp["shop_items"].([]any); len(shopItems) != 2 {
		t.Fatalf("payment shop_items batch harus 2: %v", resp["shop_items"])
	}
	if s := f.stock(t, "shop_products", f.prodP); s != 2 {
		t.Fatalf("stok P sesudah bayar batch %d mau 2", s)
	}
	if n := f.count(t, "SELECT COUNT(*) FROM payments"); n != 1 {
		t.Fatalf("payments %d mau 1", n)
	}
}

func TestHapusTokoSebelumBayar(t *testing.T) {
	f := setupBillEditTest(t)
	order := f.order(t, 1, f.menuA, 1) // 1100
	_, resp := f.addShop(t, 1, f.prodP, 1, "tambah-p")
	shopP := f.bill(t, 1).ShopItems[0].ID
	_ = resp
	status, resp := f.addShop(t, 1, f.prodQ, 1, "tambah-q")
	mustStatus(t, status, http.StatusCreated, resp)

	status, resp = f.removeShop(t, 1, shopP, "tamu batal ambil", "hapus-p")
	mustStatus(t, status, http.StatusOK, resp)
	bill := f.bill(t, 1)
	// Sisa: menu 1100 + Q 1080+86 pajak ringan = 2266.
	if bill.Subtotal != 2080 || bill.TaxAmount != 186 || bill.Total != 2266 {
		t.Fatalf("tagihan sesudah hapus toko: subtotal=%d pajak=%d total=%d", bill.Subtotal, bill.TaxAmount, bill.Total)
	}
	// bill.shop_items hanya aktif; yang removed ada di corrections.
	if len(bill.ShopItems) != 1 || bill.ShopItems[0].Status != "active" || bill.ShopItems[0].Name != "Produk Q" {
		t.Fatalf("shop_items harus hanya aktif: %+v", bill.ShopItems)
	}
	removedAudit := false
	for _, c := range bill.Corrections {
		if c.Action == "remove_shop_item" && c.ActorUsername == "kasir" && c.Reason == "tamu batal ambil" {
			removedAudit = true
		}
	}
	if !removedAudit {
		t.Fatalf("audit hapus toko tidak ada: %+v", bill.Corrections)
	}
	if s := f.stock(t, "shop_products", f.prodP); s != 5 {
		t.Fatalf("stok P %d mau 5 (belum pernah berkurang)", s)
	}
	// Hapus lagi dengan kunci baru: konflik. Kunci sama: replay.
	status, resp = f.removeShop(t, 1, shopP, "hapus lagi", "hapus-p-baru")
	mustStatus(t, status, http.StatusConflict, resp)
	status, resp = f.removeShop(t, 1, shopP, "tamu batal ambil", "hapus-p")
	mustStatus(t, status, http.StatusOK, resp)
	if resp["duplicate"] != true {
		t.Fatalf("replay hapus harus duplicate: %v", resp)
	}
	if n := f.count(t, "SELECT COUNT(*) FROM bill_corrections WHERE action = 'remove_shop_item'"); n != 1 {
		t.Fatalf("audit hapus %d mau 1", n)
	}

	status, resp = f.pay(t, order.BillCode, 2266, 2266, "bayar-hapus")
	mustStatus(t, status, http.StatusOK, resp)
	if s := f.stock(t, "shop_products", f.prodP); s != 5 {
		t.Fatalf("stok P sesudah bayar %d mau 5 (removed tidak mengurangi stok)", s)
	}
	// History: removed tetap tampil bertanda, tidak masuk shop_items struk.
	paymentID := int64(num(resp, "payment_id"))
	status, detail := f.do(t, f.srv.HistoryDetail, map[string]string{"id": fmt.Sprint(paymentID)}, map[string]any{})
	mustStatus(t, status, http.StatusOK, detail)
	items, _ := detail["items"].([]any)
	statuses := map[string]bool{}
	for _, raw := range items {
		it, _ := raw.(map[string]any)
		statuses[fmt.Sprint(it["source"], ":", it["status"])] = true
	}
	if !statuses["menu:active"] || !statuses["toko:removed"] || !statuses["toko:paid"] {
		t.Fatalf("history items harus memuat menu aktif + toko removed/paid: %v", items)
	}
	if corrections, _ := detail["corrections"].([]any); len(corrections) != 3 {
		t.Fatalf("history corrections %d mau 3", len(corrections))
	}
}

func TestDobelCorrectionAddBayarDanKonflikPayload(t *testing.T) {
	f := setupBillEditTest(t)
	order := f.order(t, 1, f.menuA, 1)
	itemA := order.Items[0].ID

	// Dobel correction: kunci+payload sama -> jawaban lama.
	status, resp := f.replace(t, 1, itemA, f.menuB, 1, "tukar B", "dobel-tukar")
	mustStatus(t, status, http.StatusCreated, resp)
	status, resp = f.replace(t, 1, itemA, f.menuB, 1, "tukar B", "dobel-tukar")
	mustStatus(t, status, http.StatusCreated, resp)
	if resp["duplicate"] != true {
		t.Fatalf("replay correction harus duplicate: %v", resp)
	}
	if n := f.count(t, "SELECT COUNT(*) FROM bill_corrections WHERE action = 'replace_item'"); n != 1 {
		t.Fatalf("corrections tukar %d mau 1", n)
	}
	if n := f.count(t, "SELECT COUNT(*) FROM order_items WHERE order_id = ?", order.ID); n != 2 {
		t.Fatalf("order_items %d mau 2 (tidak dobel)", n)
	}
	// Kunci sama, payload beda -> 409.
	status, resp = f.replace(t, 1, itemA, f.menuB, 2, "tukar B", "dobel-tukar")
	mustStatus(t, status, http.StatusConflict, resp)

	// Dobel add toko.
	status, resp = f.addShop(t, 1, f.prodP, 1, "dobel-tambah")
	mustStatus(t, status, http.StatusCreated, resp)
	status, resp = f.addShop(t, 1, f.prodP, 1, "dobel-tambah")
	mustStatus(t, status, http.StatusCreated, resp)
	if resp["duplicate"] != true {
		t.Fatalf("replay add harus duplicate: %v", resp)
	}
	if n := f.count(t, "SELECT COUNT(*) FROM bill_shop_items WHERE status = 'active'"); n != 1 {
		t.Fatalf("bill_shop_items aktif %d mau 1", n)
	}
	status, resp = f.addShop(t, 1, f.prodP, 2, "dobel-tambah")
	mustStatus(t, status, http.StatusConflict, resp)

	// Total: B 1650 + P 500+40 = 2190. Dobel bayar kunci sama.
	status, resp = f.pay(t, order.BillCode, 2190, 2190, "dobel-bayar")
	mustStatus(t, status, http.StatusOK, resp)
	paymentID := num(resp, "payment_id")
	status, resp = f.pay(t, order.BillCode, 2190, 2190, "dobel-bayar")
	mustStatus(t, status, http.StatusOK, resp)
	if resp["duplicate"] != true || num(resp, "payment_id") != paymentID {
		t.Fatalf("replay bayar harus payment yang sama duplicate: %v", resp)
	}
	if n := f.count(t, "SELECT COUNT(*) FROM payments"); n != 1 {
		t.Fatalf("payments %d mau 1", n)
	}
	if s := f.stock(t, "shop_products", f.prodP); s != 4 {
		t.Fatalf("stok P %d mau 4 (berkurang sekali)", s)
	}
	// Kunci bayar sama, payload beda -> 409.
	status, resp = f.pay(t, order.BillCode, 3000, 2190, "dobel-bayar")
	mustStatus(t, status, http.StatusConflict, resp)
	// Replay correction sesudah lunas tetap dijawab, bukan terkunci.
	status, resp = f.replace(t, 1, itemA, f.menuB, 1, "tukar B", "dobel-tukar")
	mustStatus(t, status, http.StatusCreated, resp)
	if resp["duplicate"] != true {
		t.Fatalf("replay correction sesudah lunas harus duplicate: %v", resp)
	}
	// Bayar lagi tanpa kunci: perilaku lama (404 kode / 409 order).
	status, resp = f.pay(t, order.BillCode, 2190, 2190, "")
	mustStatus(t, status, http.StatusNotFound, resp)
	status, resp = f.do(t, f.srv.PayByOrder, map[string]string{"id": fmt.Sprint(order.ID)},
		map[string]any{"amount_paid": 2190, "expected_total": 2190})
	mustStatus(t, status, http.StatusConflict, resp)

	// Kode lama tidak boleh melunasi tagihan tamu berikutnya.
	guest2 := f.order(t, 1, f.menuC, 1) // 880
	status, resp = f.pay(t, order.BillCode, 880, 880, "bayar-kode-basi")
	mustStatus(t, status, http.StatusNotFound, resp)
	got, _ := f.srv.getOrder(guest2.ID)
	if got.Status == "lunas" {
		t.Fatal("order tamu berikutnya ikut lunas oleh kode basi")
	}
	bill := f.bill(t, 1)
	if len(bill.ShopItems) != 0 || len(bill.Corrections) != 0 {
		t.Fatalf("sesi tamu baru harus bersih: shop=%v corrections=%v", bill.ShopItems, bill.Corrections)
	}
}

func TestGabungTokoIncludedDuaTarif(t *testing.T) {
	f := setupBillEditTest(t)
	if err := db.SetSetting(f.conn, "tax_excluded", "0"); err != nil {
		t.Fatal(err)
	}
	order := f.order(t, 1, f.menuG, 1) // 1100 termasuk pajak 10% (100)
	if order.Total != 1100 || order.TaxAmount != 100 || !order.TaxIncluded {
		t.Fatalf("order included salah: %+v", order)
	}
	status, resp := f.addShop(t, 1, f.prodQ, 1, "tambah-included") // 1080 termasuk 8% (80)
	mustStatus(t, status, http.StatusCreated, resp)
	bill := f.bill(t, 1)
	if bill.Subtotal != 2180 || bill.TaxAmount != 180 || bill.Total != 2180 || !bill.TaxIncluded {
		t.Fatalf("gabungan included salah: subtotal=%d pajak=%d total=%d included=%v",
			bill.Subtotal, bill.TaxAmount, bill.Total, bill.TaxIncluded)
	}
	if len(bill.TaxBreakdown) != 2 || !bill.TaxBreakdown[0].TaxIncluded || !bill.TaxBreakdown[1].TaxIncluded ||
		bill.TaxBreakdown[0].TaxAmount != 100 || bill.TaxBreakdown[1].TaxAmount != 80 {
		t.Fatalf("rincian included salah: %+v", bill.TaxBreakdown)
	}
	// Tukar di mode included: G 1100 -> H 2200 (pajak di dalam 200).
	status, resp = f.replace(t, 1, order.Items[0].ID, f.menuH, 1, "yang disajikan H", "tukar-included")
	mustStatus(t, status, http.StatusCreated, resp)
	bill = f.bill(t, 1)
	if bill.Subtotal != 3280 || bill.TaxAmount != 280 || bill.Total != 3280 {
		t.Fatalf("sesudah tukar included: subtotal=%d pajak=%d total=%d", bill.Subtotal, bill.TaxAmount, bill.Total)
	}
	status, resp = f.pay(t, order.BillCode, 3280, 3280, "bayar-included")
	mustStatus(t, status, http.StatusOK, resp)
	if resp["tax_included"] != true || num(resp, "tax_amount") != 280 {
		t.Fatalf("jawaban bayar included salah: %v", resp)
	}
}

func TestStokTokoKurangSaatBayarAtomik(t *testing.T) {
	f := setupBillEditTest(t)
	if _, err := f.conn.Exec("UPDATE shop_products SET stock = 1 WHERE id = ?", f.prodP); err != nil {
		t.Fatal(err)
	}
	order1 := f.order(t, 1, f.menuA, 1)
	order2 := f.order(t, 2, f.menuA, 1)
	// Dua meja sama-sama menambah barang terakhir: tambah tidak
	// mengurangi stok, jadi dua-duanya lolos di tahap tambah.
	status, resp := f.addShop(t, 1, f.prodP, 1, "tambah-meja1")
	mustStatus(t, status, http.StatusCreated, resp)
	status, resp = f.addShop(t, 2, f.prodP, 1, "tambah-meja2")
	mustStatus(t, status, http.StatusCreated, resp)

	status, resp = f.pay(t, order1.BillCode, 1640, 1640, "bayar-meja1") // 1100 + 540
	mustStatus(t, status, http.StatusOK, resp)
	if s := f.stock(t, "shop_products", f.prodP); s != 0 {
		t.Fatalf("stok P %d mau 0", s)
	}
	// Meja 2: stok habis saat bayar -> pembayaran batal utuh.
	status, resp = f.pay(t, order2.BillCode, 1640, 1640, "bayar-meja2")
	mustStatus(t, status, http.StatusConflict, resp)
	got, _ := f.srv.getOrder(order2.ID)
	if got.Status == "lunas" {
		t.Fatal("order meja 2 lunas padahal pembayaran gagal stok")
	}
	if n := f.count(t, "SELECT COUNT(*) FROM payments"); n != 1 {
		t.Fatalf("payments %d mau 1", n)
	}
	bill := f.bill(t, 2)
	if len(bill.ShopItems) != 1 || bill.ShopItems[0].Status != "active" {
		t.Fatalf("barang toko meja 2 harus tetap aktif: %+v", bill.ShopItems)
	}
	// Kasir menghapus barang toko, lalu bayar menu saja.
	status, resp = f.removeShop(t, 2, bill.ShopItems[0].ID, "stok habis", "hapus-meja2")
	mustStatus(t, status, http.StatusOK, resp)
	status, resp = f.pay(t, order2.BillCode, 1100, 1100, "bayar-meja2-menu")
	mustStatus(t, status, http.StatusOK, resp)
}

func TestHistoryDetailVoidedShopCorrections(t *testing.T) {
	f := setupBillEditTest(t)
	order := f.order(t, 1, f.menuA, 1)
	status, resp := f.replace(t, 1, order.Items[0].ID, f.menuB, 1, "tukar B", "hist-tukar")
	mustStatus(t, status, http.StatusCreated, resp)
	status, resp = f.addShop(t, 1, f.prodP, 1, "hist-tambah-p")
	mustStatus(t, status, http.StatusCreated, resp)
	status, resp = f.addShop(t, 1, f.prodQ, 1, "hist-tambah-q")
	mustStatus(t, status, http.StatusCreated, resp)
	bill := f.bill(t, 1)
	status, resp = f.removeShop(t, 1, bill.ShopItems[1].ID, "batal Q", "hist-hapus-q")
	mustStatus(t, status, http.StatusOK, resp)

	// B 1650 + P 540 = 2190.
	status, resp = f.pay(t, order.BillCode, 2190, 2190, "hist-bayar")
	mustStatus(t, status, http.StatusOK, resp)
	paymentID := int64(num(resp, "payment_id"))

	status, detail := f.do(t, f.srv.HistoryDetail, map[string]string{"id": fmt.Sprint(paymentID)}, map[string]any{})
	mustStatus(t, status, http.StatusOK, detail)
	items, _ := detail["items"].([]any)
	if len(items) != 4 {
		t.Fatalf("history items %d mau 4 (A voided, B, P paid, Q removed): %v", len(items), items)
	}
	seen := map[string]bool{}
	for _, raw := range items {
		it, _ := raw.(map[string]any)
		seen[fmt.Sprint(it["name"], ":", it["status"])] = true
	}
	for _, want := range []string{"Menu A:voided", "Menu B:active", "Produk P:paid", "Produk Q:removed"} {
		if !seen[want] {
			t.Fatalf("history items tidak memuat %s: %v", want, items)
		}
	}
	shopItems, _ := detail["shop_items"].([]any)
	if len(shopItems) != 2 {
		t.Fatalf("history shop_items %d mau 2", len(shopItems))
	}
	corrections, _ := detail["corrections"].([]any)
	if len(corrections) != 4 {
		t.Fatalf("history corrections %d mau 4", len(corrections))
	}
	actions := []string{}
	for _, raw := range corrections {
		c, _ := raw.(map[string]any)
		actions = append(actions, fmt.Sprint(c["action"]))
		if c["actor_username"] != "kasir" {
			t.Fatalf("audit aktor salah: %v", c)
		}
	}
	want := "replace_item,add_shop_item,add_shop_item,remove_shop_item"
	if strings.Join(actions, ",") != want {
		t.Fatalf("urutan audit %v mau %s", actions, want)
	}
}

func TestRouteKasirCorrectDanDeleteShopItem(t *testing.T) {
	f := setupBillEditTest(t)
	order := f.order(t, 1, f.menuA, 1)

	// Bentuk route layar Kasir: POST /api/orders/{id}/items/{item_id}/correct.
	status, resp := f.do(t, f.srv.CorrectOrderItem,
		map[string]string{"id": fmt.Sprint(order.ID), "item_id": fmt.Sprint(order.Items[0].ID)},
		map[string]any{"new_menu_id": f.menuB, "qty": 1, "reason": "tukar lewat kasir", "idempotency_key": "route-kasir"})
	mustStatus(t, status, http.StatusCreated, resp)
	if num(resp, "total") != 1650 {
		t.Fatalf("respons route kasir harus Bill total 1650: %v", resp)
	}
	// Item dari order lain ditolak.
	other := f.order(t, 2, f.menuA, 1)
	status, resp = f.do(t, f.srv.CorrectOrderItem,
		map[string]string{"id": fmt.Sprint(order.ID), "item_id": fmt.Sprint(other.Items[0].ID)},
		map[string]any{"new_menu_id": f.menuB, "qty": 1, "reason": "item order lain", "idempotency_key": "route-kasir-salah"})
	mustStatus(t, status, http.StatusNotFound, resp)

	// DELETE shop item: alasan wajib.
	status, resp = f.addShop(t, 1, f.prodP, 1, "route-tambah")
	mustStatus(t, status, http.StatusCreated, resp)
	shopID := f.bill(t, 1).ShopItems[0].ID
	status, resp = f.removeShop(t, 1, shopID, "", "route-hapus-tanpa-alasan")
	mustStatus(t, status, http.StatusBadRequest, resp)
	status, resp = f.removeShop(t, 1, shopID, "batal ambil", "route-hapus")
	mustStatus(t, status, http.StatusOK, resp)
	if num(resp, "total") != 1650 {
		t.Fatalf("respons hapus harus Bill total 1650: %v", resp)
	}
}

func TestHistoryDuaPembayaranMejaSamaTidakTercampur(t *testing.T) {
	f := setupBillEditTest(t)
	first := f.order(t, 1, f.menuA, 1)
	status, resp := f.pay(t, first.BillCode, 1100, 1100, "hist-pertama")
	mustStatus(t, status, http.StatusOK, resp)
	firstPayment := int64(num(resp, "payment_id"))

	second := f.order(t, 1, f.menuC, 1)
	status, resp = f.pay(t, second.BillCode, 880, 880, "hist-kedua")
	mustStatus(t, status, http.StatusOK, resp)
	secondPayment := int64(num(resp, "payment_id"))

	for paymentID, wantName := range map[int64]string{firstPayment: "Menu A", secondPayment: "Menu C"} {
		status, detail := f.do(t, f.srv.HistoryDetail, map[string]string{"id": fmt.Sprint(paymentID)}, map[string]any{})
		mustStatus(t, status, http.StatusOK, detail)
		items, _ := detail["items"].([]any)
		if len(items) != 1 {
			t.Fatalf("payment %d items %d mau 1: %v", paymentID, len(items), items)
		}
		if it, _ := items[0].(map[string]any); it["name"] != wantName {
			t.Fatalf("payment %d item %v mau %s", paymentID, it["name"], wantName)
		}
	}
}
