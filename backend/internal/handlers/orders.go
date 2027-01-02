package handlers

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"salira-backend/internal/db"
)

// Model pesanan.

type OrderItem struct {
	ID            int64  `json:"id"`
	MenuID        int64  `json:"menu_id"`
	Name          string `json:"name"`
	PriceSnapshot int    `json:"price_snapshot"`
	Qty           int    `json:"qty"`
	Variants      []any  `json:"variants"`
	Note          string `json:"note"`
	Subtotal      int    `json:"subtotal"`
	TaxRateType   string `json:"tax_rate_type"`
	TaxPercent    int    `json:"tax_percent"`
	// LineStatus: active | voided. Item voided hasil tukar Edit
	// Tagihan tetap dikirim bertanda (pelanggan/dapur/kasir melihat
	// coretannya), tapi total order tidak menghitungnya.
	LineStatus string `json:"line_status"`
}

type Order struct {
	ID             int64         `json:"id"`
	BillCode       string        `json:"bill_code"`
	TableID        int64         `json:"table_id"`
	TableNumber    int           `json:"table_number"`
	Source         string        `json:"source"`
	Status         string        `json:"status"`
	Subtotal       int           `json:"subtotal"`
	TaxPercent     int           `json:"tax_percent"`
	TaxEnabled     bool          `json:"tax_enabled"`
	TaxAmount      int           `json:"tax_amount"`
	TaxIncluded    bool          `json:"tax_included"`
	TaxBreakdown   []db.TaxGroup `json:"tax_breakdown"`
	Total          int           `json:"total"`
	Note           string        `json:"note"`
	CreatedAt      string        `json:"created_at"`
	PaidAt         *string       `json:"paid_at"`
	RoutingMode    string        `json:"routing_mode"`
	SuppressTicket bool          `json:"suppress_ticket"`
	Items          []OrderItem   `json:"items"`
}

// Input item pesanan dari pelanggan/kasir.
// variants bisa dikirim sebagai daftar id opsi: "variant_option_ids": [3, 7]
// atau sebagai daftar objek: "variants": [{"option_id": 3}]
type orderItemInput struct {
	MenuID           int64   `json:"menu_id"`
	Qty              int     `json:"qty"`
	Note             string  `json:"note"`
	VariantOptionIDs []int64 `json:"variant_option_ids"`
	Variants         []struct {
		OptionID int64 `json:"option_id"`
	} `json:"variants"`
}

func (in orderItemInput) optionIDs() []int64 {
	ids := append([]int64{}, in.VariantOptionIDs...)
	for _, v := range in.Variants {
		if v.OptionID != 0 {
			ids = append(ids, v.OptionID)
		}
	}
	return ids
}

type createOrderInput struct {
	TableID int64 `json:"table_id"`
	// TableNumber wajib untuk checkout pelanggan (guard anti salah
	// meja, lihat checkCustomerTable): nomor meja yang dilihat
	// pelanggan di URL/popup kirim. Pesanan manual kasir tidak
	// memakainya (staf sudah login dan memilih meja dari daftar).
	TableNumber int              `json:"table_number"`
	TableKey    string           `json:"table_key"`
	Items       []orderItemInput `json:"items"`
	Note        string           `json:"note"`
	TaxPercent  *int             `json:"tax_percent"`
	TaxEnabled  *bool            `json:"tax_enabled"`
	IdemKey     string           `json:"idempotency_key"`
}

// POST /api/orders — PUBLIK (tanpa login, pelanggan dari QR meja).
// Satu checkout = satu order. Satu meja boleh punya banyak order (pesan berkali-kali).
// Sesudah checkout pelanggan bisa batal gratis 60 detik selagi status
// masih "baru" (CustomerCancelOrder); sesudah itu lewat staf (CancelOrder).
// Pesanan pelanggan WAJIB membawa table_key dari QR meja; tanpa kode yang
// cocok untuk meja itu, pesanan ditolak — mengubah nomor meja di URL saja
// tidak cukup untuk memesan ke meja lain. Checkout juga WAJIB membawa
// table_number (nomor meja yang ditampilkan ke pelanggan) dan nomor itu
// harus sama dengan nomor meja dari table_id: tab lama / URL yang berubah
// di tengah jalan tidak bisa mengirim pesanan ke meja yang berbeda dari
// yang dilihat pelanggan (guard anti salah meja).
func (s *Server) CreateOrder(w http.ResponseWriter, r *http.Request) {
	var body createOrderInput
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.checkCustomerTable(body.TableID, body.TableNumber, body.TableKey); err != nil {
		status, msg := orderErr(err)
		writeError(w, status, msg)
		return
	}
	if db.GetSetting(s.DB, "maintenance_mode", "0") == "1" {
		writeError(w, http.StatusServiceUnavailable, "aplikasi masih dalam perbaikan, belum bisa memesan")
		return
	}
	// Rem spam: checkout publik dibatasi per meja dan per meja+IP.
	// Retry dengan kunci anti-dobel yang sama TIDAK dihitung (itu
	// pesanan yang sama, bukan pesanan baru), jadi jaringan putus
	// lalu coba lagi tidak pernah kena rem.
	if !s.isDuplicateOrder(body) && !s.allowPublicOrder(body.TableID, clientIP(r)) {
		writeError(w, http.StatusTooManyRequests, "terlalu banyak pesanan dalam waktu singkat, tunggu sebentar lalu coba lagi")
		return
	}
	order, duplicate, err := s.createOrder(body, "customer", true)
	if err != nil {
		status, msg := orderErr(err)
		writeError(w, status, msg)
		return
	}
	if !duplicate {
		s.Broker.Publish("order_created", order)
	}
	writeJSON(w, http.StatusCreated, order)
}

// Batas rem pesanan publik: dalam 5 menit, satu meja maks 40
// checkout dan satu meja+IP maks 20 checkout. Rombongan besar yang
// pesan berkali-kali dari banyak HP (sering satu IP WiFi yang sama)
// masih jauh di bawah batas ini; spam satu QR sah berhenti di sini
// dan tidak membanjiri dapur/kasir tanpa batas.
const (
	publicOrderWindow     = 5 * time.Minute
	publicOrderPerTable   = 40
	publicOrderPerTableIP = 20
)

// isDuplicateOrder: kunci anti-dobel ini sudah tercatat (payload sama
// atau beda — dua-duanya ditangani createOrder, bukan pesanan baru).
func (s *Server) isDuplicateOrder(body createOrderInput) bool {
	if body.IdemKey == "" {
		return false
	}
	_, dup, err := s.existingOrderByKey(body.IdemKey, orderPayloadHash(body, "customer", true))
	return dup || err != nil
}

// allowPublicOrder mencatat satu percobaan checkout publik dan
// mengembalikan false kalau batas meja atau meja+IP terlampaui.
func (s *Server) allowPublicOrder(tableID int64, ip string) bool {
	now := time.Now()
	cutoff := now.Add(-publicOrderWindow)
	s.orderMu.Lock()
	defer s.orderMu.Unlock()
	if s.orderTimes == nil {
		s.orderTimes = map[string][]time.Time{}
	}
	// Bersihkan kunci lama sesekali supaya map tidak tumbuh terus.
	if len(s.orderTimes) > 1000 {
		for k, times := range s.orderTimes {
			kept := times[:0]
			for _, at := range times {
				if at.After(cutoff) {
					kept = append(kept, at)
				}
			}
			if len(kept) == 0 {
				delete(s.orderTimes, k)
			} else {
				s.orderTimes[k] = kept
			}
		}
	}
	tableKey := "meja:" + strconv.FormatInt(tableID, 10)
	ipKey := tableKey + "|ip:" + ip
	prune := func(key string) []time.Time {
		kept := s.orderTimes[key][:0]
		for _, at := range s.orderTimes[key] {
			if at.After(cutoff) {
				kept = append(kept, at)
			}
		}
		s.orderTimes[key] = kept
		return kept
	}
	if len(prune(tableKey)) >= publicOrderPerTable || len(prune(ipKey)) >= publicOrderPerTableIP {
		return false
	}
	s.orderTimes[tableKey] = append(s.orderTimes[tableKey], now)
	s.orderTimes[ipKey] = append(s.orderTimes[ipKey], now)
	return true
}

// POST /api/orders/manual — kasir. Body sama + send_to_kitchen.
// Kalau send_to_kitchen=false (pesanan dari buku sudah diantar), order dibuat
// dengan status "siap" supaya tidak muncul di layar dapur, dan siap dibayar.
func (s *Server) CreateManualOrder(w http.ResponseWriter, r *http.Request) {
	var body struct {
		createOrderInput
		SendToKitchen bool `json:"send_to_kitchen"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	order, duplicate, err := s.createOrder(body.createOrderInput, "kasir_manual", body.SendToKitchen)
	if err != nil {
		status, msg := orderErr(err)
		writeError(w, status, msg)
		return
	}
	if !duplicate {
		if body.SendToKitchen {
			s.Broker.Publish("order_created", order)
		} else {
			// Tidak ke dapur: cukup segarkan tagihan kasir, jangan
			// picu jalur pesanan baru/tiket dapur.
			s.Broker.Publish("bill_updated", order)
		}
	}
	writeJSON(w, http.StatusCreated, order)
}

// checkCustomerTable adalah guard anti salah meja untuk checkout
// pelanggan: table_number WAJIB dikirim dan harus sama persis dengan
// nomor meja milik table_id, dan table_key harus kode QR meja itu.
// Tab versi lama yang belum mengirim table_number ditolak dengan
// pesan refresh (sesudah refresh, frontend baru mengirimnya), bukan
// diam-diam diterima ke meja mana pun.
func (s *Server) checkCustomerTable(tableID int64, tableNumber int, key string) error {
	if tableID == 0 {
		return fmt.Errorf("meja tidak ditemukan")
	}
	var number int
	if err := s.DB.QueryRow("SELECT number FROM tables WHERE id = ?", tableID).Scan(&number); err == sql.ErrNoRows {
		return fmt.Errorf("meja tidak ditemukan")
	} else if err != nil {
		return err
	}
	if tableNumber != number {
		return fmt.Errorf("nomor meja tidak cocok, refresh halaman lalu scan QR di meja")
	}
	if !s.validTableLinkKey(number, key) {
		return fmt.Errorf("link meja tidak valid, scan QR di meja")
	}
	return nil
}

// checkTableKey memeriksa kode QR untuk meja (berdasarkan id meja).
// Dipakai untuk Selesai & Bayar pelanggan; pesanan manual kasir sudah
// melewati login staf, jadi tidak perlu kode QR.
func (s *Server) checkTableKey(tableID int64, key string) error {
	if tableID == 0 {
		return fmt.Errorf("meja tidak ditemukan")
	}
	var number int
	if err := s.DB.QueryRow("SELECT number FROM tables WHERE id = ?", tableID).Scan(&number); err == sql.ErrNoRows {
		return fmt.Errorf("meja tidak ditemukan")
	} else if err != nil {
		return err
	}
	if !s.validTableLinkKey(number, key) {
		return fmt.Errorf("link meja tidak valid, scan QR di meja")
	}
	return nil
}

// orderErr memetakan error pembuatan order ke status HTTP.
func orderErr(err error) (int, string) {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "kunci anti-dobel sudah dipakai"):
		return http.StatusConflict, msg
	case strings.Contains(msg, "meja tidak ditemukan"), strings.Contains(msg, "link meja tidak valid"):
		return http.StatusNotFound, msg
	case strings.Contains(msg, "stok"), strings.Contains(msg, "menu tidak"),
		strings.Contains(msg, "tidak aktif"), strings.Contains(msg, "dinonaktifkan"),
		strings.Contains(msg, "sudah selesai"),
		strings.Contains(msg, "varian"),
		strings.Contains(msg, "item kosong"), strings.Contains(msg, "qty"),
		strings.Contains(msg, "catatan"),
		strings.Contains(msg, "nomor meja tidak cocok"),
		strings.Contains(msg, "refresh halaman"):
		return http.StatusBadRequest, msg
	default:
		return http.StatusInternalServerError, msg
	}
}

// createOrder adalah inti pembuatan pesanan, dipakai pelanggan & kasir manual.
// sendToKitchen=false hanya untuk pesanan manual yang langsung siap dibayar.
// orderPayloadHash mengikat kunci anti-dobel ke isi pesanan.
func orderPayloadHash(body createOrderInput, source string, sendToKitchen bool) string {
	type item struct {
		MenuID  int64   `json:"menu_id"`
		Qty     int     `json:"qty"`
		Note    string  `json:"note"`
		Options []int64 `json:"options"`
	}
	items := []item{}
	for _, it := range body.Items {
		opts := it.optionIDs()
		sort.Slice(opts, func(i, j int) bool { return opts[i] < opts[j] })
		items = append(items, item{it.MenuID, it.Qty, it.Note, opts})
	}
	return payloadHash(map[string]any{
		"table_id": body.TableID, "source": source,
		"send_to_kitchen": sendToKitchen, "note": body.Note, "items": items,
	})
}

// existingOrderByKey: order lama untuk kunci ini, atau error 409
// kalau kunci yang sama dipakai payload berbeda. Hash kosong =
// baris lama sebelum hash ada, diterima sebagai duplikat.
func (s *Server) existingOrderByKey(key, hash string) (*Order, bool, error) {
	var eid int64
	var storedHash string
	err := s.DB.QueryRow("SELECT id, idempotency_hash FROM orders WHERE idempotency_key = ?", key).Scan(&eid, &storedHash)
	if err == sql.ErrNoRows {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if storedHash != "" && storedHash != hash {
		return nil, false, fmt.Errorf("%s", idemPayloadMismatchMsg)
	}
	order, err := s.getOrder(eid)
	return order, true, err
}

func (s *Server) createOrder(body createOrderInput, source string, sendToKitchen bool) (*Order, bool, error) {
	if body.IdemKey == "" {
		return nil, false, fmt.Errorf("%s", idemKeyRequiredMsg)
	}
	hash := orderPayloadHash(body, source, sendToKitchen)
	if order, dup, err := s.existingOrderByKey(body.IdemKey, hash); err != nil || dup {
		return order, dup, err
	}
	if body.TableID == 0 || len(body.Items) == 0 {
		return nil, false, fmt.Errorf("table_id dan item kosong tidak boleh: isi meja dan minimal 1 menu")
	}
	if len(body.Items) > 100 {
		return nil, false, fmt.Errorf("qty item terlalu banyak dalam satu pesanan")
	}
	// Batas catatan: catatan raksasa tidak boleh lolos ke tiket
	// dapur/struk. 200 karakter cukup untuk "tidak pakai bawang,
	// pedas sedang, dipisah" dan sejenisnya.
	if utf8.RuneCountInString(body.Note) > 200 {
		return nil, false, fmt.Errorf("catatan pesanan terlalu panjang, maks 200 karakter")
	}
	for _, item := range body.Items {
		if utf8.RuneCountInString(item.Note) > 200 {
			return nil, false, fmt.Errorf("catatan item terlalu panjang, maks 200 karakter")
		}
	}

	// Pajak hanya dari pengaturan Admin; override di request
	// (pelanggan/kasir/tab lama) DIABAIKAN.
	_ = body.TaxEnabled
	_ = body.TaxPercent
	cfg := s.taxConfig()

	// Ulangi sampai bill_code unik (jarang bentrok, tapi aman untuk demo).
	for attempt := 0; attempt < 5; attempt++ {
		order, err := s.createOrderOnce(body, source, sendToKitchen, cfg, hash)
		if err != nil && isUniqueErr(err) {
			// Bentrok bisa dari kunci anti-dobel (request bersamaan
			// yang sama): kembalikan order yang sudah tercatat,
			// atau 409 kalau payload-nya berbeda.
			if existing, dup, qerr := s.existingOrderByKey(body.IdemKey, hash); qerr != nil || dup {
				return existing, dup, qerr
			}
			continue // bentrok bill_code: coba nomor berikutnya
		}
		return order, false, err
	}
	return nil, false, fmt.Errorf("gagal membuat bill_code unik, coba lagi")
}

// nextBillCodeTx mencari bill_code SLR-<meja>-NNN yang belum dipakai.
// COUNT(*)+1 saja tidak cukup: sesudah baris History dihapus, hitungan
// turun dan kode berikutnya bentrok UNIQUE dengan order yang masih ada
// (gagal generik di kasir). Mulai dari count+1 lalu maju sampai bebas.
func nextBillCodeTx(tx txQueryer, tableID int64, tableNumber int) (string, error) {
	var count int
	if err := tx.QueryRow("SELECT COUNT(*) FROM orders WHERE table_id = ?", tableID).Scan(&count); err != nil {
		return "", err
	}
	for n := count + 1; n < count+10000; n++ {
		code := fmt.Sprintf("SLR-%d-%03d", tableNumber, n)
		var exists int
		if err := tx.QueryRow("SELECT COUNT(*) FROM orders WHERE bill_code = ?", code).Scan(&exists); err != nil {
			return "", err
		}
		if exists == 0 {
			return code, nil
		}
	}
	return "", fmt.Errorf("gagal membuat bill_code unik, coba lagi")
}

// visitBillCodeTx: satu kode SLR per kunjungan meja (gaya Saizeria).
// Selama masih ada order aktif (belum lunas/batal semua) di meja itu,
// checkout berikutnya dari HP mana pun, manual kasir, dan Tambah
// Makanan nempel kode yang sama. Kode baru hanya dibuat kalau tidak
// ada order aktif: kunjungan sebelumnya sudah lunas atau batal semua.
// Batch order tetap baris terpisah (dapur, batal 60 detik, edit/hapus
// per batch tidak berubah), yang disatukan hanya kodenya.
func visitBillCodeTx(tx txQueryer, tableID int64, tableNumber int) (string, error) {
	var code string
	err := tx.QueryRow(
		"SELECT bill_code FROM orders WHERE table_id = ? AND status IN ('baru','dimasak','siap') ORDER BY id ASC LIMIT 1",
		tableID).Scan(&code)
	if err == nil {
		return code, nil
	}
	if err != sql.ErrNoRows {
		return "", err
	}
	return nextBillCodeTx(tx, tableID, tableNumber)
}

func (s *Server) createOrderOnce(body createOrderInput, source string, sendToKitchen bool, cfg taxConfig, hash string) (*Order, error) {
	tx, err := s.DB.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	// 1. Meja harus ada dan aktif. Meja yang dinonaktifkan admin tidak
	// bisa menerima pesanan baru, walau QR lamanya masih tersimpan.
	var tableNumber int
	var tableActive, tableFinished int
	if err := tx.QueryRow("SELECT number, is_active, finished FROM tables WHERE id = ?", body.TableID).Scan(&tableNumber, &tableActive, &tableFinished); err == sql.ErrNoRows {
		return nil, fmt.Errorf("meja tidak ditemukan")
	} else if err != nil {
		return nil, err
	}
	if tableActive != 1 {
		return nil, fmt.Errorf("meja sudah dinonaktifkan, pilih meja aktif")
	}
	// Kunci dua tingkat: meja Selesai terkunci untuk pelanggan QR,
	// tetapi kasir/admin tetap boleh menambah/mengoreksi selama belum
	// lunas TANPA membuka kunci pelanggan.
	if tableFinished == 1 && source == "customer" {
		return nil, fmt.Errorf("meja sudah selesai, bayar di kasir dulu untuk memesan lagi")
	}

	// 2. Kode kunjungan meja: nempel kode aktif, atau kode baru
	// SLR-<nomor meja>-NNN kalau kunjungan sebelumnya sudah tutup.
	billCode, err := visitBillCodeTx(tx, body.TableID, tableNumber)
	if err != nil {
		return nil, err
	}

	// 3. Hitung harga tiap item + cek stok + validasi varian.
	type preparedItem struct {
		input     orderItemInput
		name      string
		unitPrice int
		subtotal  int
		variants  []map[string]any
		rateType  string
	}
	prepared := []preparedItem{}
	subtotal := 0
	qtyByMenu := map[int64]int{}
	for _, item := range body.Items {
		qtyByMenu[item.MenuID] += item.Qty
	}
	for _, item := range body.Items {
		if item.Qty <= 0 || item.Qty > 99 {
			return nil, fmt.Errorf("qty harus 1-99 per item")
		}
		var menu struct {
			Name     string
			Price    int
			Stock    int
			Active   int
			RateType string
		}
		err := tx.QueryRow("SELECT name, price, stock, is_active, tax_rate_type FROM menu_items WHERE id = ?",
			item.MenuID).Scan(&menu.Name, &menu.Price, &menu.Stock, &menu.Active, &menu.RateType)
		if err == sql.ErrNoRows {
			return nil, fmt.Errorf("menu tidak ditemukan (id %d)", item.MenuID)
		} else if err != nil {
			return nil, err
		}
		if menu.Active == 0 {
			return nil, fmt.Errorf("menu %s sudah tidak aktif", menu.Name)
		}
		// Stok: hanya dicek kalau dilacak (stock >= 0). stock 0 = habis.
		if menu.Stock >= 0 {
			if menu.Stock == 0 {
				return nil, fmt.Errorf("stok %s habis", menu.Name)
			}
			if qtyByMenu[item.MenuID] > menu.Stock {
				return nil, fmt.Errorf("stok %s hanya sisa %d", menu.Name, menu.Stock)
			}
		}

		// Varian: validasi + delta + snapshot, termasuk default
		// Nasi Biasa bila grup Nasi ada tapi tidak dipilih (lihat
		// resolveVariantOptionsTx). Nasi Uduk menambah ¥100.
		delta, variantList, err := resolveVariantOptionsTx(tx, item.MenuID, menu.Name, item.optionIDs())
		if err != nil {
			return nil, err
		}
		unitPrice := menu.Price + delta
		if unitPrice < 0 {
			return nil, fmt.Errorf("varian membuat harga %s negatif", menu.Name)
		}
		itemSubtotal := unitPrice * item.Qty
		subtotal += itemSubtotal
		prepared = append(prepared, preparedItem{
			input: item, name: menu.Name, unitPrice: unitPrice,
			subtotal: itemSubtotal, variants: variantList, rateType: menu.RateType,
		})
	}

	parts := []db.TaxGroup{}
	for _, pr := range prepared {
		parts = append(parts, db.TaxGroup{RateType: pr.rateType, Percent: cfg.percentFor(pr.rateType), Subtotal: pr.subtotal})
	}
	groups, taxAmount, total := db.CalcTaxGroups(parts, cfg.Enabled, cfg.Excluded)
	taxEnabledInt := 0
	if cfg.Enabled {
		taxEnabledInt = 1
	}
	taxIncludedInt := 0
	if !cfg.Excluded {
		taxIncludedInt = 1
	}
	status := "baru"
	suppressTicket := 0
	if source == "kasir_manual" && !sendToKitchen {
		status = "siap" // sudah diantar (dari buku), langsung siap dibayar
		suppressTicket = 1
	}

	now := nowStr()
	res, err := tx.Exec(
		`INSERT INTO orders(bill_code, table_id, source, status, subtotal, tax_percent, tax_enabled, tax_amount, total, note, created_at, idempotency_key, tax_breakdown_json, tax_included, idempotency_hash, suppress_ticket)
		 VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		billCode, body.TableID, source, status, subtotal, cfg.Percent, taxEnabledInt, taxAmount, total, body.Note, now, nullStr(body.IdemKey), breakdownJSON(groups), taxIncludedInt, hash, suppressTicket)
	if err != nil {
		return nil, err
	}
	orderID, _ := res.LastInsertId()

	// 4. Simpan item + kurangi stok (hanya yang dilacak).
	for _, p := range prepared {
		variantsJSON, _ := json.Marshal(p.variants)
		if _, err := tx.Exec(
			`INSERT INTO order_items(order_id, menu_id, name_snapshot, price_snapshot, qty, variants_json, note, subtotal, tax_rate_type, tax_percent_snapshot)
			 VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			orderID, p.input.MenuID, p.name, p.unitPrice, p.input.Qty, string(variantsJSON), p.input.Note, p.subtotal, p.rateType, cfg.percentFor(p.rateType)); err != nil {
			return nil, err
		}
		res, err := tx.Exec(
			"UPDATE menu_items SET stock = CASE WHEN stock < 0 THEN stock ELSE stock - ? END WHERE id = ? AND (stock < 0 OR stock >= ?)",
			p.input.Qty, p.input.MenuID, p.input.Qty)
		if err != nil {
			return nil, err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return nil, fmt.Errorf("stok %s tidak cukup", p.name)
		}
	}

	// 5. Meja jadi terisi. Tambahan kasir pada tagihan berjalan tidak
	// membuka kunci Selesai pelanggan; hanya tagihan yang benar-benar
	// baru memulai keadaan tidak terkunci.
	// Tagihan yang benar-benar baru (tidak ada order aktif dan tidak
	// ada barang toko aktif) memulai sesi tagihan bersih, supaya
	// koreksi/barang toko tamu sebelumnya tidak ikut terbawa.
	var activeOrders, activeShopItems int
	_ = tx.QueryRow("SELECT COUNT(*) FROM orders WHERE table_id = ? AND status IN ('baru','dimasak','siap')", body.TableID).Scan(&activeOrders)
	_ = tx.QueryRow("SELECT COUNT(*) FROM bill_shop_items WHERE table_id = ? AND status = 'active'", body.TableID).Scan(&activeShopItems)
	if activeOrders <= 1 && activeShopItems == 0 {
		if _, err := tx.Exec("UPDATE tables SET bill_session_id = NULL WHERE id = ?", body.TableID); err != nil {
			return nil, err
		}
	}
	finished := tableFinished
	if activeOrders <= 1 && activeShopItems == 0 {
		finished = 0
	}
	if _, err := tx.Exec("UPDATE tables SET status = 'terisi', finished = ? WHERE id = ?", finished, body.TableID); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}

	order, err := s.getOrder(orderID)
	if err != nil {
		return nil, err
	}
	order.RoutingMode = s.routingMode()
	return order, nil
}

// queryer: *sql.DB atau *sql.Tx, supaya hitung tagihan bisa jalan
// di dalam transaksi pembayaran yang sama.
type queryer interface {
	QueryRow(query string, args ...any) *sql.Row
	Query(query string, args ...any) (*sql.Rows, error)
}

// getOrder mengambil satu order lengkap dengan item-itemnya.
func (s *Server) getOrder(id int64) (*Order, error) { return s.getOrderQ(s.DB, id) }

func (s *Server) getOrderQ(q queryer, id int64) (*Order, error) {
	var o Order
	var taxEnabledInt, taxIncludedInt, suppressTicketInt int
	var breakdownRaw string
	err := q.QueryRow(
		`SELECT o.id, o.bill_code, o.table_id, t.number, o.source, o.status, o.subtotal,
		        o.tax_percent, o.tax_enabled, o.tax_amount, o.total, o.note, o.created_at, o.paid_at, o.tax_breakdown_json, o.tax_included, o.suppress_ticket
		 FROM orders o JOIN tables t ON t.id = o.table_id WHERE o.id = ?`, id,
	).Scan(&o.ID, &o.BillCode, &o.TableID, &o.TableNumber, &o.Source, &o.Status,
		&o.Subtotal, &o.TaxPercent, &taxEnabledInt, &o.TaxAmount, &o.Total, &o.Note, &o.CreatedAt, &o.PaidAt, &breakdownRaw, &taxIncludedInt, &suppressTicketInt)
	if err != nil {
		return nil, err
	}
	o.TaxEnabled = taxEnabledInt == 1
	o.SuppressTicket = suppressTicketInt != 0
	// Mode tersimpan terbaca dari angka: pajak ada tapi total =
	// subtotal berarti harga sudah termasuk pajak.
	o.TaxIncluded = taxIncludedInt == 1 || (o.TaxAmount > 0 && o.Total == o.Subtotal)
	o.TaxBreakdown = parseBreakdown(breakdownRaw)
	if len(o.TaxBreakdown) == 0 && o.Subtotal > 0 {
		// Order lama sebelum dua tarif: satu kelompok tarif lama.
		o.TaxBreakdown = []db.TaxGroup{{RateType: "standard", Percent: o.TaxPercent, Subtotal: o.Subtotal, TaxAmount: o.TaxAmount}}
	}
	o.Items = s.loadOrderItemsQ(q, id)
	return &o, nil
}

func (s *Server) loadOrderItems(orderID int64) []OrderItem {
	return s.loadOrderItemsQ(s.DB, orderID)
}

func (s *Server) loadOrderItemsQ(q queryer, orderID int64) []OrderItem {
	rows, err := q.Query(
		"SELECT id, menu_id, name_snapshot, price_snapshot, qty, variants_json, note, subtotal, tax_rate_type, tax_percent_snapshot, line_status FROM order_items WHERE order_id = ? ORDER BY id",
		orderID)
	if err != nil {
		return []OrderItem{}
	}
	defer rows.Close()
	items := []OrderItem{}
	for rows.Next() {
		var it OrderItem
		var variantsJSON string
		if err := rows.Scan(&it.ID, &it.MenuID, &it.Name, &it.PriceSnapshot, &it.Qty, &variantsJSON, &it.Note, &it.Subtotal, &it.TaxRateType, &it.TaxPercent, &it.LineStatus); err != nil {
			continue
		}
		if it.LineStatus == "" {
			it.LineStatus = "active"
		}
		_ = json.Unmarshal([]byte(variantsJSON), &it.Variants)
		if it.Variants == nil {
			it.Variants = []any{}
		}
		items = append(items, it)
	}
	return items
}

// GET /api/orders?status=&table_id= — staf (admin/kasir).
// Tanpa filter status: hanya pesanan aktif (baru/dimasak/siap).
func (s *Server) ListOrders(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	query := `SELECT o.id FROM orders o WHERE 1=1`
	args := []any{}
	if q.Get("status") != "" {
		query += " AND o.status = ?"
		args = append(args, q.Get("status"))
	} else {
		query += " AND o.status IN ('baru','dimasak','siap')"
	}
	if q.Get("table_id") != "" {
		query += " AND o.table_id = ?"
		args = append(args, q.Get("table_id"))
	}
	query += " ORDER BY o.created_at ASC"
	rows, err := s.DB.Query(query, args...)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "gagal membaca pesanan")
		return
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	orders := []*Order{}
	for _, id := range ids {
		if o, err := s.getOrder(id); err == nil {
			orders = append(orders, o)
		}
	}
	writeJSON(w, http.StatusOK, orders)
}

// GET /api/tables/{id}/orders?key=K — publik, untuk HP pelanggan.
// HP pelanggan hanya menyimpan salinan jawaban checkout di sessionStorage,
// jadi tanpa endpoint ini ia tidak pernah tahu kalau dapur membatalkan
// pesanannya. Endpoint ini mengembalikan pesanan meja itu (termasuk yang
// "batal", supaya HP bisa menampilkannya dicoret dan mengeluarkannya dari
// total), tapi hanya kalau key QR-nya cocok untuk meja itu — sama seperti
// VerifyTable dan CreateOrder. Dibatasi 50 pesanan terbaru supaya jawaban
// tetap kecil; polling tiap 20 detik dari satu HP tidak memberatkan backend.
func (s *Server) ListTableOrders(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "id meja tidak valid")
		return
	}
	var number, active int
	if err := s.DB.QueryRow("SELECT number, is_active FROM tables WHERE id = ?", id).Scan(&number, &active); err == sql.ErrNoRows {
		writeError(w, http.StatusNotFound, "meja tidak ditemukan")
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, "gagal membaca meja")
		return
	}
	if active != 1 {
		writeError(w, http.StatusNotFound, "meja sudah dinonaktifkan")
		return
	}
	if !s.validTableLinkKey(number, r.URL.Query().Get("key")) {
		writeError(w, http.StatusNotFound, "link meja tidak valid, scan QR di meja")
		return
	}
	rows, err := s.DB.Query(
		"SELECT id FROM orders WHERE table_id = ? ORDER BY created_at DESC, id DESC LIMIT 50", id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "gagal membaca pesanan")
		return
	}
	var ids []int64
	for rows.Next() {
		var oid int64
		if err := rows.Scan(&oid); err == nil {
			ids = append(ids, oid)
		}
	}
	rows.Close()
	// Balikkan supaya urutannya tertua dulu, seperti daftar pesanan staf.
	orders := []*Order{}
	for i := len(ids) - 1; i >= 0; i-- {
		if o, err := s.getOrder(ids[i]); err == nil {
			o.RoutingMode = s.routingMode()
			orders = append(orders, o)
		}
	}
	writeJSON(w, http.StatusOK, orders)
}

// GET /api/orders/{id} — staf.
func (s *Server) GetOrder(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "id pesanan tidak valid")
		return
	}
	o, err := s.getOrder(id)
	if err == sql.ErrNoRows {
		writeError(w, http.StatusNotFound, "pesanan tidak ditemukan")
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, "gagal membaca pesanan")
		return
	}
	writeJSON(w, http.StatusOK, o)
}

// PATCH /api/orders/{id}/status — staf/dapur. Body: {status: dimasak|siap}
// Transisi yang diizinkan: baru->dimasak, baru->siap, dimasak->siap.
// Saat status jadi "siap", dapur tidak lagi menampilkannya (layar kosong).
func (s *Server) UpdateOrderStatus(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "id pesanan tidak valid")
		return
	}
	var body struct {
		Status string `json:"status"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if body.Status != "dimasak" && body.Status != "siap" {
		writeError(w, http.StatusBadRequest, "status harus dimasak atau siap")
		return
	}
	var current string
	err = s.DB.QueryRow("SELECT status FROM orders WHERE id = ?", id).Scan(&current)
	if err == sql.ErrNoRows {
		writeError(w, http.StatusNotFound, "pesanan tidak ditemukan")
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, "gagal membaca pesanan")
		return
	}
	allowed := map[string][]string{
		"baru":    {"dimasak", "siap"},
		"dimasak": {"siap"},
	}
	ok := false
	for _, next := range allowed[current] {
		if next == body.Status {
			ok = true
		}
	}
	if !ok {
		writeError(w, http.StatusBadRequest, "tidak bisa mengubah status dari "+current+" ke "+body.Status)
		return
	}
	// Update bersyarat status awal: order yang barusan lunas/batal
	// tidak boleh hidup lagi karena klik dapur yang bersamaan.
	res, err := s.DB.Exec("UPDATE orders SET status = ? WHERE id = ? AND status = ?", body.Status, id, current)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "gagal mengubah status")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		writeError(w, http.StatusConflict, "status pesanan sudah berubah, muat ulang lalu coba lagi")
		return
	}
	o, _ := s.getOrder(id)
	s.Broker.Publish("order_status", o)
	writeJSON(w, http.StatusOK, o)
}

// POST /api/orders/{id}/cancel — admin/kasir, hanya selagi status "baru".
// Stok yang sudah dikurangi dikembalikan.
func (s *Server) CancelOrder(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "id pesanan tidak valid")
		return
	}
	s.cancelOrder(w, id)
}

// Hak pelanggan: batal gratis 60 detik sesudah kirim, selagi dapur
// belum mulai masak (status "baru"). Lewat itu / sudah dimasak: tanya
// staf, staf yang membatalkan lewat CancelOrder.
const customerCancelWindow = 60 * time.Second

// POST /api/orders/{id}/customer-cancel — publik dengan table_key QR.
// Hanya pesanan pelanggan dari meja itu sendiri; kunci meja lain ditolak.
func (s *Server) CustomerCancelOrder(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "id pesanan tidak valid")
		return
	}
	var body struct {
		TableKey string `json:"table_key"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var tableNumber int
	var source, status, createdAt string
	err = s.DB.QueryRow(`SELECT t.number, o.source, o.status, o.created_at
		FROM orders o JOIN tables t ON t.id = o.table_id WHERE o.id = ?`, id).
		Scan(&tableNumber, &source, &status, &createdAt)
	if err == sql.ErrNoRows {
		writeError(w, http.StatusNotFound, "pesanan tidak ditemukan")
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, "gagal membaca pesanan")
		return
	}
	if !s.validTableLinkKey(tableNumber, body.TableKey) {
		writeError(w, http.StatusNotFound, "link meja tidak valid, scan QR di meja")
		return
	}
	if source != "customer" {
		writeError(w, http.StatusConflict, "pesanan ini hanya bisa dibatalkan lewat staf, tanya staf ya")
		return
	}
	if status != "baru" {
		writeError(w, http.StatusConflict, "pesanan sudah diproses dapur, mau batal tanya staf ya")
		return
	}
	created, perr := time.Parse(time.RFC3339, createdAt)
	if perr != nil || time.Since(created) > customerCancelWindow {
		writeError(w, http.StatusConflict, "waktu batal 60 detik sudah lewat, mau batal tanya staf ya")
		return
	}
	s.cancelOrder(w, id)
}

func (s *Server) cancelOrder(w http.ResponseWriter, id int64) {
	tx, err := s.DB.Begin()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "gagal memulai transaksi")
		return
	}
	defer tx.Rollback()
	var status string
	var tableID int64
	if err := tx.QueryRow("SELECT status, table_id FROM orders WHERE id = ?", id).Scan(&status, &tableID); err == sql.ErrNoRows {
		writeError(w, http.StatusNotFound, "pesanan tidak ditemukan")
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, "gagal membaca pesanan")
		return
	}
	if status != "baru" {
		writeError(w, http.StatusBadRequest, "hanya pesanan baru yang bisa dibatalkan (status sekarang: "+status+")")
		return
	}
	// Barang toko aktif di tagihan meja tidak boleh yatim: kalau ini
	// order aktif terakhir, barang toko harus dihapus dari tagihan
	// (atau tagihan dibayar) dulu sebelum order dibatalkan.
	var activeBefore, activeShopItems int
	_ = tx.QueryRow("SELECT COUNT(*) FROM orders WHERE table_id = ? AND status IN ('baru','dimasak','siap')", tableID).Scan(&activeBefore)
	_ = tx.QueryRow("SELECT COUNT(*) FROM bill_shop_items WHERE table_id = ? AND status = 'active'", tableID).Scan(&activeShopItems)
	if activeBefore <= 1 && activeShopItems > 0 {
		writeError(w, http.StatusConflict, "tagihan masih punya barang toko aktif, hapus barang toko dari tagihan dulu atau bayar tagihannya")
		return
	}
	// Kembalikan stok item AKTIF saja: stok item voided hasil tukar
	// sudah dikembalikan saat koreksi, tidak boleh kembali dua kali.
	items, err := tx.Query("SELECT menu_id, qty FROM order_items WHERE order_id = ? AND line_status = 'active'", id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "gagal membaca item")
		return
	}
	type it struct{ menuID, qty int64 }
	var list []it
	for items.Next() {
		var x it
		_ = items.Scan(&x.menuID, &x.qty)
		list = append(list, x)
	}
	items.Close()
	for _, x := range list {
		_, _ = tx.Exec("UPDATE menu_items SET stock = stock + ? WHERE id = ? AND stock >= 0", x.qty, x.menuID)
	}
	res, err := tx.Exec("UPDATE orders SET status = 'batal' WHERE id = ? AND status = 'baru'", id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "gagal membatalkan")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		writeError(w, http.StatusConflict, "status pesanan sudah berubah, muat ulang lalu coba lagi")
		return
	}
	// Kalau tidak ada lagi pesanan aktif di meja itu, meja kembali
	// kosong dan sesi tagihannya ditutup.
	var active int
	_ = tx.QueryRow("SELECT COUNT(*) FROM orders WHERE table_id = ? AND status IN ('baru','dimasak','siap')", tableID).Scan(&active)
	if active == 0 {
		_, _ = tx.Exec("UPDATE tables SET status = 'kosong', finished = 0, bill_session_id = NULL WHERE id = ?", tableID)
	}
	if err := tx.Commit(); err != nil {
		writeError(w, http.StatusInternalServerError, "gagal membatalkan")
		return
	}
	o, _ := s.getOrder(id)
	s.Broker.Publish("order_status", o)
	writeJSON(w, http.StatusOK, o)
}
