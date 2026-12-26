package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"salira-backend/internal/db"
)

func (f *billEditFixture) promoProduct(t *testing.T, name string, price, stock int) int64 {
	t.Helper()
	var catID int64
	if err := f.conn.QueryRow("SELECT id FROM shop_categories ORDER BY id LIMIT 1").Scan(&catID); err != nil {
		t.Fatal(err)
	}
	res, err := f.conn.Exec(
		`INSERT INTO shop_products(category_id, name, price, stock, is_active, tax_rate_type,
			promo_enabled, promo_qty, promo_price, created_at)
		 VALUES(?, ?, ?, ?, 1, 'reduced', 1, 3, 1000, ?)`, catID, name, price, stock, nowStr())
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return id
}

func (f *billEditFixture) doAs(t *testing.T, role string, handler http.HandlerFunc, pathValues map[string]string, body any) (int, map[string]any) {
	t.Helper()
	raw, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, "/api/test", strings.NewReader(string(raw)))
	for k, v := range pathValues {
		req.SetPathValue(k, v)
	}
	user := AuthUser{ID: 2, Username: "kasir", Role: "kasir"}
	if role == "admin" {
		user = AuthUser{ID: 1, Username: "admin", Role: "admin"}
	}
	req = req.WithContext(context.WithValue(req.Context(), userKey{}, user))
	rec := httptest.NewRecorder()
	handler(rec, req)
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("jawaban bukan JSON (%d): %s", rec.Code, rec.Body.String())
	}
	return rec.Code, out
}

func TestCalcPromoPaket(t *testing.T) {
	cases := map[int]int{1: 350, 2: 700, 3: 1000, 4: 1350, 5: 1700, 6: 2000, 7: 2350}
	for qty, want := range cases {
		_, discount, gross, effective := calcPromo(qty, 350, true, 3, 1000)
		if effective != want || gross != qty*350 || discount != gross-want {
			t.Fatalf("qty %d: gross %d discount %d effective %d mau %d", qty, gross, discount, effective, want)
		}
	}
	if _, discount, _, effective := calcPromo(3, 350, false, 3, 1000); discount != 0 || effective != 1050 {
		t.Fatalf("promo mati tidak boleh diskon: %d %d", discount, effective)
	}
}

func TestPromoTokoPajakTermasukDitambahDanCampur(t *testing.T) {
	f := setupBillEditTest(t)
	totole := f.promoProduct(t, "Totole Kaldu Jamur", 350, 20)
	royco := f.promoProduct(t, "Royco Bumbu Kuah Bakso", 350, 20)

	// Mode termasuk: beli 4 tetap dibayar 1350, pajak di dalam 100.
	if err := db.SetSetting(f.conn, "tax_excluded", "0"); err != nil {
		t.Fatal(err)
	}
	status, resp := f.do(t, f.srv.CreateShopSale, nil, map[string]any{
		"items":       []map[string]any{{"product_id": totole, "qty": 4}},
		"amount_paid": 1350, "idempotency_key": "promo-included",
	})
	mustStatus(t, status, http.StatusCreated, resp)
	if num(resp, "subtotal") != 1350 || num(resp, "promo_discount") != 50 ||
		num(resp, "tax_amount") != 100 || num(resp, "total") != 1350 {
		t.Fatalf("promo mode termasuk salah: %v", resp)
	}
	// Replay anti-dobel: stok tidak berkurang dua kali.
	status, resp = f.do(t, f.srv.CreateShopSale, nil, map[string]any{
		"items":       []map[string]any{{"product_id": totole, "qty": 4}},
		"amount_paid": 1350, "idempotency_key": "promo-included",
	})
	mustStatus(t, status, http.StatusCreated, resp)
	if resp["duplicate"] != true || f.stock(t, "shop_products", totole) != 16 {
		t.Fatalf("replay promo harus duplicate dan stok sekali: %v stok %d", resp, f.stock(t, "shop_products", totole))
	}

	// Mode ditambah: beli 3 subtotal efektif 1000 + pajak ringan 80.
	if err := db.SetSetting(f.conn, "tax_excluded", "1"); err != nil {
		t.Fatal(err)
	}
	status, resp = f.do(t, f.srv.CreateShopSale, nil, map[string]any{
		"items":       []map[string]any{{"product_id": royco, "qty": 3}},
		"amount_paid": 1080, "idempotency_key": "promo-excluded",
	})
	mustStatus(t, status, http.StatusCreated, resp)
	if num(resp, "subtotal") != 1000 || num(resp, "promo_discount") != 50 ||
		num(resp, "tax_amount") != 80 || num(resp, "total") != 1080 {
		t.Fatalf("promo mode ditambah salah: %v", resp)
	}

	// Campur produk berbeda 2+2 tidak promo.
	status, resp = f.do(t, f.srv.CreateShopSale, nil, map[string]any{
		"items": []map[string]any{
			{"product_id": totole, "qty": 2}, {"product_id": royco, "qty": 2},
		},
		"amount_paid": 2000, "idempotency_key": "promo-campur",
	})
	mustStatus(t, status, http.StatusCreated, resp)
	if num(resp, "subtotal") != 1400 || num(resp, "promo_discount") != 0 {
		t.Fatalf("campur produk tidak boleh promo: %v", resp)
	}
}

func TestPromoGabungTagihanEditNaikTurunDanHistory(t *testing.T) {
	f := setupBillEditTest(t)
	if err := db.SetSetting(f.conn, "tax_excluded", "0"); err != nil {
		t.Fatal(err)
	}
	totole := f.promoProduct(t, "Totole Kaldu Jamur", 350, 20)
	order := f.order(t, 1, f.menuA, 1) // menu 1000 termasuk pajak

	// Tambah 2: belum promo. Tambah 1 lagi produk sama: paket 3.
	status, resp := f.addShop(t, 1, totole, 2, "gabung-promo-2")
	mustStatus(t, status, http.StatusCreated, resp)
	if num(resp, "promo_discount") != 0 || num(resp, "total") != 1700 {
		t.Fatalf("qty 2 belum promo: %v", resp)
	}
	status, resp = f.addShop(t, 1, totole, 1, "gabung-promo-1")
	mustStatus(t, status, http.StatusCreated, resp)
	if num(resp, "subtotal") != 2000 || num(resp, "promo_discount") != 50 || num(resp, "total") != 2000 {
		t.Fatalf("qty 2+1 harus promo paket 3: %v", resp)
	}
	// Edit turun: hapus baris 1 pcs, promo hilang lagi.
	bill := f.bill(t, 1)
	var oneItemID int64
	for _, it := range bill.ShopItems {
		if it.Qty == 1 {
			oneItemID = it.ID
		}
	}
	status, resp = f.removeShop(t, 1, oneItemID, "tamu berubah pikiran", "gabung-promo-hapus")
	mustStatus(t, status, http.StatusOK, resp)
	if num(resp, "promo_discount") != 0 || num(resp, "total") != 1700 {
		t.Fatalf("turun ke qty 2 promo harus hilang: %v", resp)
	}
	// Naik lagi ke 4 total (2 + 2): 1000 menu + 1350 promo.
	status, resp = f.addShop(t, 1, totole, 2, "gabung-promo-4")
	mustStatus(t, status, http.StatusCreated, resp)
	if num(resp, "promo_discount") != 50 || num(resp, "total") != 2350 {
		t.Fatalf("qty 4 di tagihan gabungan: %v", resp)
	}
	status, resp = f.pay(t, order.BillCode, 2350, 2350, "bayar-promo-gabung")
	mustStatus(t, status, http.StatusOK, resp)
	paymentID := int64(num(resp, "payment_id"))
	if num(resp, "promo_discount") != 50 || f.stock(t, "shop_products", totole) != 16 {
		t.Fatalf("bayar promo gabungan/stok: %v stok %d", resp, f.stock(t, "shop_products", totole))
	}
	status, detail := f.do(t, f.srv.HistoryDetail, map[string]string{"id": fmt.Sprint(paymentID)}, map[string]any{})
	mustStatus(t, status, http.StatusOK, detail)
	if num(detail, "promo_discount") != 50 {
		t.Fatalf("history snapshot promo: %v", detail)
	}
	lines, _ := detail["promo_lines"].([]any)
	if len(lines) != 1 {
		t.Fatalf("promo_lines history mau 1: %v", detail["promo_lines"])
	}
}

func TestBatalkanTagihanAuditDobelDanSudahBayar(t *testing.T) {
	f := setupBillEditTest(t)
	totole := f.promoProduct(t, "Totole Kaldu Jamur", 350, 20)
	order := f.order(t, 1, f.menuE, 2) // stok menu 5 -> 3
	if f.stock(t, "menu_items", f.menuE) != 3 {
		t.Fatalf("stok menu awal sesudah order mau 3")
	}
	status, resp := f.addShop(t, 1, totole, 3, "batal-tambah-toko")
	mustStatus(t, status, http.StatusCreated, resp)
	bill := f.bill(t, 1)

	// Alasan wajib.
	status, resp = f.do(t, f.srv.CancelBillByTable, map[string]string{"id": "1"}, map[string]any{
		"reason": "", "idempotency_key": "batal-tanpa-alasan",
	})
	mustStatus(t, status, http.StatusBadRequest, resp)

	status, resp = f.do(t, f.srv.CancelBillByTable, map[string]string{"id": "1"}, map[string]any{
		"reason": "tamu pergi sebelum makan", "idempotency_key": "batal-tagihan-1",
		"expected_total": bill.Total,
	})
	mustStatus(t, status, http.StatusOK, resp)
	if resp["cancelled"] != true || num(resp, "promo_discount") != 50 {
		t.Fatalf("jawaban batal: %v", resp)
	}
	if f.stock(t, "menu_items", f.menuE) != 5 {
		t.Fatalf("stok menu harus kembali sekali ke 5, dapat %d", f.stock(t, "menu_items", f.menuE))
	}
	if f.stock(t, "shop_products", totole) != 20 {
		t.Fatalf("stok toko belum berkurang sebelum bayar, tidak boleh bertambah: %d", f.stock(t, "shop_products", totole))
	}
	var tableStatus string
	var finished int
	var session any
	if err := f.conn.QueryRow("SELECT status, finished, bill_session_id FROM tables WHERE id = 1").
		Scan(&tableStatus, &finished, &session); err != nil {
		t.Fatal(err)
	}
	if tableStatus != "kosong" || finished != 0 || session != nil {
		t.Fatalf("meja harus terbuka: %s %d %v", tableStatus, finished, session)
	}
	// Replay dobel: audit tetap satu, stok tidak kembali dua kali.
	status, resp = f.do(t, f.srv.CancelBillByTable, map[string]string{"id": "1"}, map[string]any{
		"reason": "tamu pergi sebelum makan", "idempotency_key": "batal-tagihan-1",
		"expected_total": bill.Total,
	})
	mustStatus(t, status, http.StatusOK, resp)
	if resp["duplicate"] != true || f.count(t, "SELECT COUNT(*) FROM bill_cancellations") != 1 ||
		f.stock(t, "menu_items", f.menuE) != 5 {
		t.Fatalf("replay batal: %v", resp)
	}
	// History memuat baris batal bernilai nol.
	req := httptest.NewRequest(http.MethodGet, "/api/history?table=1", nil)
	req = req.WithContext(context.WithValue(req.Context(), userKey{}, AuthUser{ID: 2, Username: "kasir", Role: "kasir"}))
	rec := httptest.NewRecorder()
	f.srv.History(rec, req)
	var rows []HistoryRow
	if err := json.Unmarshal(rec.Body.Bytes(), &rows); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, row := range rows {
		if row.Source == "batal" && row.BillCode == order.BillCode && row.Total == 0 {
			found = true
		}
	}
	if !found {
		t.Fatalf("history batal tidak ditemukan: %+v", rows)
	}

	// Tagihan sudah lunas tidak bisa dibatalkan.
	order2 := f.order(t, 2, f.menuA, 1)
	bill2 := f.bill(t, 2)
	status, resp = f.pay(t, order2.BillCode, bill2.Total, bill2.Total, "bayar-sebelum-batal")
	mustStatus(t, status, http.StatusOK, resp)
	status, resp = f.do(t, f.srv.CancelBillByCode, map[string]string{"bill_code": order2.BillCode}, map[string]any{
		"reason": "salah", "idempotency_key": "batal-sudah-bayar",
	})
	mustStatus(t, status, http.StatusConflict, resp)
}

func TestKoreksiHistoryTokoTanggalItemStokPajakDobel(t *testing.T) {
	f := setupBillEditTest(t)
	if err := db.SetSetting(f.conn, "tax_excluded", "0"); err != nil {
		t.Fatal(err)
	}
	totole := f.promoProduct(t, "Totole Kaldu Jamur", 350, 20)
	status, resp := f.do(t, f.srv.CreateShopSale, nil, map[string]any{
		"items":       []map[string]any{{"product_id": totole, "qty": 3}},
		"amount_paid": 1000, "idempotency_key": "koreksi-toko-awal",
	})
	mustStatus(t, status, http.StatusCreated, resp)
	saleID := int64(num(resp, "id"))
	historyID := -saleID
	items, _ := resp["items"].([]any)
	_ = items
	var itemID int64
	if err := f.conn.QueryRow("SELECT id FROM shop_sale_items WHERE sale_id = ?", saleID).Scan(&itemID); err != nil {
		t.Fatal(err)
	}
	yesterday := time.Now().In(jstZone).AddDate(0, 0, -1).Format("2006-01-02")
	body := map[string]any{
		"reason": "qty salah catat, sebenarnya 4", "idempotency_key": "koreksi-toko-1",
		"date": yesterday, "amount_paid": 2000,
		"items": []map[string]any{{
			"id": itemID, "source": "toko", "product_id": totole,
			"name": "Totole Kaldu Jamur", "qty": 4, "price": 350,
			"tax_rate_type": "reduced", "tax_percent": 8,
			"promo_enabled": true, "promo_qty": 3, "promo_price": 1000,
		}},
	}
	status, resp = f.doAs(t, "admin", f.srv.CorrectHistory,
		map[string]string{"id": fmt.Sprint(historyID)}, body)
	mustStatus(t, status, http.StatusOK, resp)
	if num(resp, "before_total") != 1000 || num(resp, "total") != 1350 ||
		num(resp, "promo_discount") != 50 || num(resp, "tax_amount") != 100 ||
		num(resp, "change") != 650 {
		t.Fatalf("koreksi toko salah: %v", resp)
	}
	if f.stock(t, "shop_products", totole) != 16 {
		t.Fatalf("stok sesudah koreksi qty 3->4 mau 16, dapat %d", f.stock(t, "shop_products", totole))
	}
	var createdAt string
	if err := f.conn.QueryRow("SELECT created_at FROM shop_sales WHERE id = ?", saleID).Scan(&createdAt); err != nil {
		t.Fatal(err)
	}
	parsed, _ := time.Parse(time.RFC3339, createdAt)
	if parsed.In(jstZone).Format("2006-01-02") != yesterday {
		t.Fatalf("tanggal koreksi %s mau %s", createdAt, yesterday)
	}
	// Replay: audit satu, stok tidak berubah lagi.
	status, resp = f.doAs(t, "admin", f.srv.CorrectHistory,
		map[string]string{"id": fmt.Sprint(historyID)}, body)
	mustStatus(t, status, http.StatusOK, resp)
	if resp["duplicate"] != true || f.count(t, "SELECT COUNT(*) FROM history_corrections") != 1 ||
		f.stock(t, "shop_products", totole) != 16 {
		t.Fatalf("replay koreksi: %v", resp)
	}
	// Tanggal masa depan ditolak.
	future := time.Now().In(jstZone).AddDate(0, 0, 1).Format("2006-01-02")
	status, resp = f.doAs(t, "admin", f.srv.CorrectHistory,
		map[string]string{"id": fmt.Sprint(historyID)}, map[string]any{
			"reason": "coba masa depan", "idempotency_key": "koreksi-masa-depan", "date": future,
		})
	mustStatus(t, status, http.StatusBadRequest, resp)
	// Detail bertanda terkoreksi dengan sebelum-sesudah.
	status, detail := f.do(t, f.srv.HistoryDetail, map[string]string{"id": fmt.Sprint(historyID)}, map[string]any{})
	mustStatus(t, status, http.StatusOK, detail)
	if detail["corrected"] != true {
		t.Fatalf("detail harus terkoreksi: %v", detail)
	}
	corrections, _ := detail["history_corrections"].([]any)
	if len(corrections) != 1 {
		t.Fatalf("history_corrections mau 1: %v", detail["history_corrections"])
	}
}

func TestKoreksiHistoryRestoranItemHargaStok(t *testing.T) {
	f := setupBillEditTest(t)
	order := f.order(t, 1, f.menuE, 1) // 1200 + pajak 10% ditambah = 1320, stok 5->4
	bill := f.bill(t, 1)
	status, resp := f.pay(t, order.BillCode, bill.Total, bill.Total, "bayar-koreksi-resto")
	mustStatus(t, status, http.StatusOK, resp)
	paymentID := int64(num(resp, "payment_id"))
	itemID := order.Items[0].ID
	// Koreksi qty 1 -> 2 dan harga 1200 -> 1000: subtotal 2000,
	// pajak 200, total 2200. Stok menu berkurang satu lagi.
	status, resp = f.doAs(t, "admin", f.srv.CorrectHistory,
		map[string]string{"id": fmt.Sprint(paymentID)}, map[string]any{
			"reason":          "sebenarnya dua porsi harga promo pemilik",
			"idempotency_key": "koreksi-resto-1", "amount_paid": 2200,
			"items": []map[string]any{{
				"id": itemID, "source": "menu", "order_id": order.ID, "menu_id": f.menuE,
				"name": "Menu E", "qty": 2, "price": 1000,
				"tax_rate_type": "standard", "tax_percent": 10,
			}},
		})
	mustStatus(t, status, http.StatusOK, resp)
	if num(resp, "subtotal") != 2000 || num(resp, "tax_amount") != 200 || num(resp, "total") != 2200 {
		t.Fatalf("koreksi restoran salah: %v", resp)
	}
	if f.stock(t, "menu_items", f.menuE) != 3 {
		t.Fatalf("stok menu sesudah koreksi mau 3, dapat %d", f.stock(t, "menu_items", f.menuE))
	}
	var beforeJSON, afterJSON string
	if err := f.conn.QueryRow("SELECT before_json, after_json FROM history_corrections WHERE history_id = ?", paymentID).
		Scan(&beforeJSON, &afterJSON); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(beforeJSON, `"total":1320`) || !strings.Contains(afterJSON, `"total":2200`) {
		t.Fatalf("snapshot sebelum-sesudah: %s -> %s", beforeJSON, afterJSON)
	}
}

func TestAdminAturPromoGenerikValidasi(t *testing.T) {
	f := setupBillEditTest(t)
	// Paket lebih mahal dari satuan ditolak.
	status, resp := f.doAs(t, "admin", f.srv.UpdateShopProduct,
		map[string]string{"id": fmt.Sprint(f.prodP)}, map[string]any{
			"promo_enabled": true, "promo_qty": 3, "promo_price": 1500,
		})
	mustStatus(t, status, http.StatusBadRequest, resp)
	// Paket valid diterima dan tampil di katalog.
	status, resp = f.doAs(t, "admin", f.srv.UpdateShopProduct,
		map[string]string{"id": fmt.Sprint(f.prodP)}, map[string]any{
			"promo_enabled": true, "promo_qty": 3, "promo_price": 1200,
		})
	mustStatus(t, status, http.StatusOK, resp)
	var enabled, qty, price int
	if err := f.conn.QueryRow("SELECT promo_enabled, promo_qty, promo_price FROM shop_products WHERE id = ?", f.prodP).
		Scan(&enabled, &qty, &price); err != nil {
		t.Fatal(err)
	}
	if enabled != 1 || qty != 3 || price != 1200 {
		t.Fatalf("promo generik tersimpan: %d %d %d", enabled, qty, price)
	}
}
