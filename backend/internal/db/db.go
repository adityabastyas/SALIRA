// Package db: buka koneksi SQLite, jalankan migrasi, dan isi data awal (seed).
// Semua SQL ditulis polos di sini / di migrations, tanpa ORM, supaya mudah dibaca.
package db

import (
	"database/sql"
	"fmt"
	"strings"

	_ "modernc.org/sqlite" // driver SQLite murni Go (tanpa CGO)
)

// Open membuka (atau membuat) file SQLite di path, lalu mengaktifkan foreign key.
func Open(path string) (*sql.DB, error) {
	// _pragma: WAL supaya baca/tulis bersamaan lebih aman, busy_timeout supaya
	// tidak langsung gagal kalau databasenya sedang terkunci sebentar.
	dsn := fmt.Sprintf("%s?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)", path)
	conn, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// SQLite file lokal: cukup 1 koneksi tulis agar tidak rebutan.
	conn.SetMaxOpenConns(1)
	if err := conn.Ping(); err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}

// Migrate menjalankan file SQL skema. File dipecah per pernyataan (;) karena
// database/sql tidak selalu menerima banyak pernyataan dalam satu Exec.
// Baris komentar (--) dihapus dulu per pernyataan, supaya pernyataan pertama
// yang diawali blok komentar file tidak ikut terbuang.
func Migrate(conn *sql.DB, schema string) error {
	for _, stmt := range strings.Split(schema, ";") {
		var lines []string
		for _, line := range strings.Split(stmt, "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "--") {
				continue
			}
			lines = append(lines, line)
		}
		stmt = strings.TrimSpace(strings.Join(lines, "\n"))
		if stmt == "" {
			continue
		}
		if _, err := conn.Exec(stmt); err != nil {
			return fmt.Errorf("migrasi gagal pada %q: %w", truncate(stmt, 60), err)
		}
	}
	return nil
}

// EnsureUsersActiveColumn menjalankan migrasi 002 (kolom is_active di
// tabel users) hanya kalau kolom itu belum ada. Database lama yang dibuat
// sebelum kolom ini ada tidak diubah oleh CREATE TABLE IF NOT EXISTS di
// migrasi 001, jadi kolomnya harus ditambah dengan ALTER TABLE sekali.
// PRAGMA table_info dipakai untuk mengecek, supaya fungsi ini aman
// dijalankan setiap kali server start.
func EnsureUsersActiveColumn(conn *sql.DB, alterSQL string) error {
	return ensureColumn(conn, "users", "is_active", alterSQL)
}

// EnsureTablesFinishedColumn menjalankan migrasi 004 (kolom finished di
// tabel tables) hanya kalau kolom itu belum ada, dengan alasan yang sama
// seperti migrasi 002/003.
func EnsureTablesFinishedColumn(conn *sql.DB, alterSQL string) error {
	return ensureColumn(conn, "tables", "finished", alterSQL)
}

// EnsureTablesActiveColumn menjalankan migrasi 003 (kolom is_active di
// tabel tables) hanya kalau kolom itu belum ada. Alasannya sama seperti
// migrasi 002: meja dinonaktifkan, bukan dihapus, supaya history tetap utuh.
func EnsureTablesActiveColumn(conn *sql.DB, alterSQL string) error {
	return ensureColumn(conn, "tables", "is_active", alterSQL)
}

// ensureColumn menambahkan satu kolom dengan ALTER TABLE hanya kalau
// kolom itu belum ada di tabel tersebut. Dipakai migrasi 002 dan 003.
func ensureColumn(conn *sql.DB, table, column, alterSQL string) error {
	rows, err := conn.Query("PRAGMA table_info(" + table + ")")
	if err != nil {
		return err
	}
	hasColumn := false
	for rows.Next() {
		var cid int
		var name, typ string
		var notNull int
		var dflt any
		var pk int
		if err := rows.Scan(&cid, &name, &typ, &notNull, &dflt, &pk); err != nil {
			rows.Close()
			return err
		}
		if name == column {
			hasColumn = true
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if hasColumn {
		return nil
	}
	// Hapus baris komentar (--) dari file migrasi, seperti di Migrate.
	var lines []string
	for _, line := range strings.Split(alterSQL, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "--") {
			continue
		}
		lines = append(lines, line)
	}
	stmt := strings.TrimSpace(strings.TrimSuffix(strings.Join(lines, "\n"), ";"))
	if stmt == "" {
		return nil
	}
	_, err = conn.Exec(stmt)
	// Balapan dua proses/start bersamaan: kolom sudah ditambah pihak
	// lain bukan kegagalan migrasi.
	if err != nil && strings.Contains(strings.ToLower(err.Error()), "duplicate column") {
		return nil
	}
	return err
}

// EnsureSuppressTicketColumn memastikan kolom penanda tanpa-tiket ada
// di database lama. Dipanggil saat start DAN sebelum Tambah Makanan,
// supaya backend yang ter-deploy tanpa restart penuh / database yang
// belum termigrasi tidak gagal insert hanya karena kolom ini belum ada.
func EnsureSuppressTicketColumn(conn *sql.DB) error {
	return ensureColumn(conn, "orders", "suppress_ticket",
		"ALTER TABLE orders ADD COLUMN suppress_ticket INTEGER NOT NULL DEFAULT 0")
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

// GetSetting membaca satu pengaturan dari tabel settings.
// Kalau belum ada, kembalikan nilai default yang diberikan.
func GetSetting(conn *sql.DB, key, def string) string {
	var value string
	err := conn.QueryRow("SELECT value FROM settings WHERE key = ?", key).Scan(&value)
	if err != nil {
		return def
	}
	return value
}

// SetSetting menyimpan (insert atau update) satu pengaturan.
func SetSetting(conn *sql.DB, key, value string) error {
	_, err := conn.Exec(
		`INSERT INTO settings(key, value) VALUES(?, ?)
		 ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}

// CalcTax menghitung pajak yang DITAMBAH di atas harga (harga belum
// termasuk pajak): round(subtotal * persen / 100). Mati = 0.
func CalcTax(subtotal, percent int, enabled bool) int {
	if !enabled || percent <= 0 || subtotal <= 0 {
		return 0
	}
	return int((int64(subtotal)*int64(percent) + 50) / 100)
}

// CalcTaxIncluded menghitung porsi pajak di DALAM harga yang sudah
// termasuk pajak: floor(total * persen / (100 + persen)).
// 内消費税 dibulatkan ke bawah (切り捨て) sekali per tarif per struk.
// Contoh total 3200, 10% -> 290. Total bayar tidak berubah.
func CalcTaxIncluded(total, percent int, enabled bool) int {
	if !enabled || percent <= 0 || total <= 0 {
		return 0
	}
	return int(int64(total) * int64(percent) / int64(100+percent))
}

// CalcTaxTotal: satu pintu hitung pajak dua mode.
// excluded=true  harga belum termasuk pajak, total = subtotal + pajak.
// excluded=false harga sudah termasuk pajak, total = subtotal,
//
//	pajak = porsi di dalam harga (rincian 内消費税).
func CalcTaxTotal(subtotal, percent int, enabled, excluded bool) (taxAmount, total int) {
	if excluded {
		taxAmount = CalcTax(subtotal, percent, enabled)
		return taxAmount, subtotal + taxAmount
	}
	return CalcTaxIncluded(subtotal, percent, enabled), subtotal
}

// TaxGroup adalah rincian pajak satu kelompok tarif (standar/ringan).
// Disimpan sebagai JSON di transaksi supaya cetak ulang History tidak
// menghitung ulang dari pengaturan Admin yang sudah berubah.
type TaxGroup struct {
	RateType    string `json:"rate_type"` // standard | reduced
	Percent     int    `json:"percent"`
	Subtotal    int    `json:"subtotal"`
	TaxAmount   int    `json:"tax_amount"`
	TaxIncluded bool   `json:"tax_included,omitempty"`
}

// CalcTaxGroups menghitung pajak per kelompok tarif. Item dengan
// rate_type+percent sama digabung dulu, pembulatan sekali per
// kelompok: mode ditambah round, mode termasuk floor (内消費税).
// Urutan hasil: standar dulu, lalu ringan.
func CalcTaxGroups(inputs []TaxGroup, enabled, excluded bool) (groups []TaxGroup, taxAmount, total int) {
	merged := map[string]*TaxGroup{}
	order := []string{}
	for _, in := range inputs {
		if in.Subtotal == 0 {
			continue
		}
		if in.RateType != "reduced" {
			in.RateType = "standard"
		}
		key := in.RateType + "/" + fmt.Sprint(in.Percent) + "/" + fmt.Sprint(!excluded)
		if _, ok := merged[key]; !ok {
			g := TaxGroup{RateType: in.RateType, Percent: in.Percent, TaxIncluded: !excluded}
			merged[key] = &g
			order = append(order, key)
		}
		merged[key].Subtotal += in.Subtotal
	}
	groups = []TaxGroup{}
	subtotal := 0
	for _, want := range []string{"standard", "reduced"} {
		for _, key := range order {
			g := merged[key]
			if g.RateType != want {
				continue
			}
			g.TaxAmount, _ = CalcTaxTotal(g.Subtotal, g.Percent, enabled, excluded)
			groups = append(groups, *g)
			taxAmount += g.TaxAmount
			subtotal += g.Subtotal
		}
	}
	total = subtotal
	if excluded {
		total += taxAmount
	}
	return groups, taxAmount, total
}

// EnsureTaxRateColumns menambah kolom dua tarif pajak (migrasi 009)
// ke database lama. Default aman: menu standar, produk toko ringan,
// rincian lama kosong (dibaca sebagai satu tarif lama).
func EnsureTaxRateColumns(conn *sql.DB) error {
	cols := []struct{ table, column, alter string }{
		{"menu_items", "tax_rate_type", "ALTER TABLE menu_items ADD COLUMN tax_rate_type TEXT NOT NULL DEFAULT 'standard'"},
		{"shop_products", "tax_rate_type", "ALTER TABLE shop_products ADD COLUMN tax_rate_type TEXT NOT NULL DEFAULT 'reduced'"},
		{"order_items", "tax_rate_type", "ALTER TABLE order_items ADD COLUMN tax_rate_type TEXT NOT NULL DEFAULT 'standard'"},
		{"order_items", "tax_percent_snapshot", "ALTER TABLE order_items ADD COLUMN tax_percent_snapshot INTEGER NOT NULL DEFAULT 0"},
		{"shop_sale_items", "tax_rate_type", "ALTER TABLE shop_sale_items ADD COLUMN tax_rate_type TEXT NOT NULL DEFAULT 'reduced'"},
		{"shop_sale_items", "tax_percent_snapshot", "ALTER TABLE shop_sale_items ADD COLUMN tax_percent_snapshot INTEGER NOT NULL DEFAULT 0"},
		{"tabehodai_items", "tax_rate_type", "ALTER TABLE tabehodai_items ADD COLUMN tax_rate_type TEXT NOT NULL DEFAULT 'reduced'"},
		{"tabehodai_items", "tax_percent_snapshot", "ALTER TABLE tabehodai_items ADD COLUMN tax_percent_snapshot INTEGER NOT NULL DEFAULT 0"},
		{"orders", "tax_breakdown_json", "ALTER TABLE orders ADD COLUMN tax_breakdown_json TEXT NOT NULL DEFAULT '[]'"},
		{"orders", "tax_included", "ALTER TABLE orders ADD COLUMN tax_included INTEGER NOT NULL DEFAULT 0"},
		{"payments", "tax_breakdown_json", "ALTER TABLE payments ADD COLUMN tax_breakdown_json TEXT NOT NULL DEFAULT '[]'"},
		{"payments", "tax_included", "ALTER TABLE payments ADD COLUMN tax_included INTEGER NOT NULL DEFAULT 0"},
		{"shop_sales", "tax_breakdown_json", "ALTER TABLE shop_sales ADD COLUMN tax_breakdown_json TEXT NOT NULL DEFAULT '[]'"},
		{"shop_sales", "tax_included", "ALTER TABLE shop_sales ADD COLUMN tax_included INTEGER NOT NULL DEFAULT 0"},
		{"tabehodai_sales", "subtotal", "ALTER TABLE tabehodai_sales ADD COLUMN subtotal INTEGER NOT NULL DEFAULT 0"},
		{"tabehodai_sales", "extras_subtotal", "ALTER TABLE tabehodai_sales ADD COLUMN extras_subtotal INTEGER NOT NULL DEFAULT 0"},
		{"tabehodai_sales", "tax_amount", "ALTER TABLE tabehodai_sales ADD COLUMN tax_amount INTEGER NOT NULL DEFAULT 0"},
		{"tabehodai_sales", "tax_percent", "ALTER TABLE tabehodai_sales ADD COLUMN tax_percent INTEGER NOT NULL DEFAULT 0"},
		{"tabehodai_sales", "tax_enabled", "ALTER TABLE tabehodai_sales ADD COLUMN tax_enabled INTEGER NOT NULL DEFAULT 0"},
		{"tabehodai_sales", "tax_included", "ALTER TABLE tabehodai_sales ADD COLUMN tax_included INTEGER NOT NULL DEFAULT 0"},
		{"tabehodai_sales", "tax_breakdown_json", "ALTER TABLE tabehodai_sales ADD COLUMN tax_breakdown_json TEXT NOT NULL DEFAULT '[]'"},
	}
	for _, c := range cols {
		if err := ensureColumn(conn, c.table, c.column, c.alter); err != nil {
			return err
		}
	}
	return nil
}

// EnsureBillEditSchema menjalankan migrasi 010 (Edit Tagihan):
// kolom line_status di order_items, bill_session_id di tables, dan
// kunci anti-dobel + tax_enabled di payments ditambah hanya kalau
// belum ada; tabel bill_shop_items dan bill_corrections dibuat dari
// isi file migrasi 010 (CREATE TABLE IF NOT EXISTS). Aman dijalankan
// setiap start, di database baru maupun live lama. Item lama yang
// ditukar tidak dihapus, hanya line_status-nya menjadi 'voided'.
func EnsureBillEditSchema(conn *sql.DB, migrationSQL string) error {
	cols := []struct{ table, column, alter string }{
		{"order_items", "line_status", "ALTER TABLE order_items ADD COLUMN line_status TEXT NOT NULL DEFAULT 'active' CHECK (line_status IN ('active', 'voided'))"},
		{"tables", "bill_session_id", "ALTER TABLE tables ADD COLUMN bill_session_id TEXT"},
		{"payments", "idempotency_key", "ALTER TABLE payments ADD COLUMN idempotency_key TEXT"},
		{"payments", "idempotency_hash", "ALTER TABLE payments ADD COLUMN idempotency_hash TEXT NOT NULL DEFAULT ''"},
		{"payments", "tax_enabled", "ALTER TABLE payments ADD COLUMN tax_enabled INTEGER NOT NULL DEFAULT 1"},
		{"orders", "payment_id", "ALTER TABLE orders ADD COLUMN payment_id INTEGER REFERENCES payments(id) ON DELETE SET NULL"},
	}
	for _, c := range cols {
		if err := ensureColumn(conn, c.table, c.column, c.alter); err != nil {
			return err
		}
	}
	if _, err := conn.Exec("CREATE UNIQUE INDEX IF NOT EXISTS idx_payments_idem ON payments(idempotency_key) WHERE idempotency_key IS NOT NULL"); err != nil {
		return err
	}
	return Migrate(conn, migrationSQL)
}

// EnsureIdempotencyColumns menambah kolom kunci anti-dobel ke penjualan
// toko, tabehodai, dan order. Aman dijalankan tiap start.
func EnsureIdempotencyColumns(conn *sql.DB) error {
	for _, table := range []string{"shop_sales", "tabehodai_sales", "orders"} {
		if err := ensureColumn(conn, table, "idempotency_key",
			"ALTER TABLE "+table+" ADD COLUMN idempotency_key TEXT"); err != nil {
			return err
		}
		// Hash payload: kunci sama tapi isi transaksi beda harus
		// ditolak, bukan mengembalikan transaksi lama.
		if err := ensureColumn(conn, table, "idempotency_hash",
			"ALTER TABLE "+table+" ADD COLUMN idempotency_hash TEXT NOT NULL DEFAULT ''"); err != nil {
			return err
		}
		if _, err := conn.Exec("CREATE UNIQUE INDEX IF NOT EXISTS idx_" + table +
			"_idem ON " + table + "(idempotency_key) WHERE idempotency_key IS NOT NULL"); err != nil {
			return err
		}
	}
	return nil
}

// EnsurePromoCancelHistorySchema menjalankan migrasi 011: promo paket
// generik produk toko + snapshot promo di semua jalur penjualan,
// promo_discount di pembayaran/penjualan, tabel audit pembatalan
// tagihan dan koreksi History. Aman dijalankan setiap start.
//
// Promo awal Totole Kaldu Jamur dan Royco Bumbu Kuah Bakso
// (beli 3 = ¥1.000, satuan ¥350) hanya dipasang SEKALI lewat penanda
// settings, supaya Admin yang kemudian mengubah/mematikan promo itu
// tidak tertimpa lagi pada start berikutnya.
func EnsurePromoCancelHistorySchema(conn *sql.DB, migrationSQL string) error {
	cols := []struct{ table, column, alter string }{
		{"shop_products", "promo_enabled", "ALTER TABLE shop_products ADD COLUMN promo_enabled INTEGER NOT NULL DEFAULT 0"},
		{"shop_products", "promo_qty", "ALTER TABLE shop_products ADD COLUMN promo_qty INTEGER NOT NULL DEFAULT 0"},
		{"shop_products", "promo_price", "ALTER TABLE shop_products ADD COLUMN promo_price INTEGER NOT NULL DEFAULT 0"},
		{"bill_shop_items", "promo_enabled_snapshot", "ALTER TABLE bill_shop_items ADD COLUMN promo_enabled_snapshot INTEGER NOT NULL DEFAULT 0"},
		{"bill_shop_items", "promo_qty_snapshot", "ALTER TABLE bill_shop_items ADD COLUMN promo_qty_snapshot INTEGER NOT NULL DEFAULT 0"},
		{"bill_shop_items", "promo_price_snapshot", "ALTER TABLE bill_shop_items ADD COLUMN promo_price_snapshot INTEGER NOT NULL DEFAULT 0"},
		{"shop_sale_items", "promo_enabled_snapshot", "ALTER TABLE shop_sale_items ADD COLUMN promo_enabled_snapshot INTEGER NOT NULL DEFAULT 0"},
		{"shop_sale_items", "promo_qty_snapshot", "ALTER TABLE shop_sale_items ADD COLUMN promo_qty_snapshot INTEGER NOT NULL DEFAULT 0"},
		{"shop_sale_items", "promo_price_snapshot", "ALTER TABLE shop_sale_items ADD COLUMN promo_price_snapshot INTEGER NOT NULL DEFAULT 0"},
		{"shop_sale_items", "promo_discount", "ALTER TABLE shop_sale_items ADD COLUMN promo_discount INTEGER NOT NULL DEFAULT 0"},
		{"shop_sale_items", "gross_subtotal", "ALTER TABLE shop_sale_items ADD COLUMN gross_subtotal INTEGER NOT NULL DEFAULT 0"},
		{"tabehodai_items", "promo_enabled_snapshot", "ALTER TABLE tabehodai_items ADD COLUMN promo_enabled_snapshot INTEGER NOT NULL DEFAULT 0"},
		{"tabehodai_items", "promo_qty_snapshot", "ALTER TABLE tabehodai_items ADD COLUMN promo_qty_snapshot INTEGER NOT NULL DEFAULT 0"},
		{"tabehodai_items", "promo_price_snapshot", "ALTER TABLE tabehodai_items ADD COLUMN promo_price_snapshot INTEGER NOT NULL DEFAULT 0"},
		{"tabehodai_items", "promo_discount", "ALTER TABLE tabehodai_items ADD COLUMN promo_discount INTEGER NOT NULL DEFAULT 0"},
		{"tabehodai_items", "gross_subtotal", "ALTER TABLE tabehodai_items ADD COLUMN gross_subtotal INTEGER NOT NULL DEFAULT 0"},
		{"payments", "promo_discount", "ALTER TABLE payments ADD COLUMN promo_discount INTEGER NOT NULL DEFAULT 0"},
		{"shop_sales", "promo_discount", "ALTER TABLE shop_sales ADD COLUMN promo_discount INTEGER NOT NULL DEFAULT 0"},
		{"tabehodai_sales", "promo_discount", "ALTER TABLE tabehodai_sales ADD COLUMN promo_discount INTEGER NOT NULL DEFAULT 0"},
	}
	for _, c := range cols {
		if err := ensureColumn(conn, c.table, c.column, c.alter); err != nil {
			return err
		}
	}
	if err := Migrate(conn, migrationSQL); err != nil {
		return err
	}
	if GetSetting(conn, "promo_awal_26des", "") == "" {
		if _, err := conn.Exec(
			`UPDATE shop_products SET promo_enabled = 1, promo_qty = 3, promo_price = 1000
			 WHERE name IN ('Totole Kaldu Jamur', 'Royco Bumbu Kuah Bakso')`); err != nil {
			return err
		}
		if err := SetSetting(conn, "promo_awal_26des", "1"); err != nil {
			return err
		}
	}
	return nil
}

// EnsureBillFoodDeleteSchema (migrasi 012): melebarkan CHECK action
// bill_corrections untuk 'remove_item' (Hapus item) dan
// 'add_menu_item' (Tambah Makanan). SQLite tidak bisa mengubah CHECK
// di tempat, jadi tabel dibuat ulang dan seluruh baris audit lama
// disalin apa adanya. Aman dijalankan setiap start: kalau definisi
// tabel sudah memuat aksi baru, tidak melakukan apa-apa.
func EnsureBillFoodDeleteSchema(conn *sql.DB) error {
	// Tambah Makanan kasir tidak mencetak tiket dapur. Penanda kolom,
	// bukan source baru, karena CHECK source orders lama hanya
	// menerima customer/kasir_manual.
	if err := EnsureSuppressTicketColumn(conn); err != nil {
		return err
	}
	var definition string
	err := conn.QueryRow(
		"SELECT sql FROM sqlite_master WHERE type = 'table' AND name = 'bill_corrections'").Scan(&definition)
	if err == sql.ErrNoRows {
		return nil // tabel belum ada; migrasi 010 yang membuatnya
	}
	if err != nil {
		return err
	}
	if strings.Contains(definition, "'remove_item'") && strings.Contains(definition, "'add_menu_item'") {
		return nil
	}
	stmts := []string{
		`CREATE TABLE bill_corrections_new (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			table_id INTEGER NOT NULL REFERENCES tables(id),
			bill_session_id TEXT NOT NULL,
			order_id INTEGER REFERENCES orders(id),
			payment_id INTEGER REFERENCES payments(id) ON DELETE SET NULL,
			action TEXT NOT NULL CHECK (action IN ('replace_item', 'add_shop_item', 'remove_shop_item', 'remove_item', 'add_menu_item')),
			actor_id INTEGER REFERENCES users(id),
			actor_username TEXT NOT NULL DEFAULT '',
			reason TEXT NOT NULL DEFAULT '',
			old_order_item_id INTEGER REFERENCES order_items(id),
			new_order_item_id INTEGER REFERENCES order_items(id),
			bill_shop_item_id INTEGER REFERENCES bill_shop_items(id),
			product_id INTEGER REFERENCES shop_products(id),
			old_name TEXT NOT NULL DEFAULT '',
			old_qty INTEGER NOT NULL DEFAULT 0,
			old_price INTEGER NOT NULL DEFAULT 0,
			old_subtotal INTEGER NOT NULL DEFAULT 0,
			new_name TEXT NOT NULL DEFAULT '',
			new_qty INTEGER NOT NULL DEFAULT 0,
			new_price INTEGER NOT NULL DEFAULT 0,
			new_subtotal INTEGER NOT NULL DEFAULT 0,
			delta_subtotal INTEGER NOT NULL DEFAULT 0,
			delta_total INTEGER NOT NULL DEFAULT 0,
			before_subtotal INTEGER NOT NULL DEFAULT 0,
			before_tax_amount INTEGER NOT NULL DEFAULT 0,
			before_total INTEGER NOT NULL DEFAULT 0,
			after_subtotal INTEGER NOT NULL DEFAULT 0,
			after_tax_amount INTEGER NOT NULL DEFAULT 0,
			after_total INTEGER NOT NULL DEFAULT 0,
			idempotency_key TEXT,
			idempotency_hash TEXT NOT NULL DEFAULT '',
			response_json TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL
		)`,
		`INSERT INTO bill_corrections_new SELECT * FROM bill_corrections`,
		`DROP TABLE bill_corrections`,
		`ALTER TABLE bill_corrections_new RENAME TO bill_corrections`,
		`CREATE INDEX IF NOT EXISTS idx_bill_corrections_session ON bill_corrections(bill_session_id)`,
		`CREATE INDEX IF NOT EXISTS idx_bill_corrections_payment ON bill_corrections(payment_id)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_bill_corrections_idem ON bill_corrections(idempotency_key) WHERE idempotency_key IS NOT NULL`,
	}
	tx, err := conn.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, stmt := range stmts {
		if _, err := tx.Exec(stmt); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// EnsureCompanyReceiptSchema menjalankan migrasi 013: tabel audit
// cetak struk perusahaan. Aman dijalankan setiap start.
func EnsureCompanyReceiptSchema(conn *sql.DB, migrationSQL string) error {
	return Migrate(conn, migrationSQL)
}

// EnsureOneBillCodeSchema (migrasi 014): satu kode SLR per kunjungan
// meja. bill_code lama UNIQUE per order, jadi batch kedua semeja
// tidak bisa memakai kode yang sama. SQLite tidak bisa melepas
// UNIQUE di tempat, jadi tabel orders dibuat ulang tanpa UNIQUE dan
// seluruh baris + kolom lama disalin apa adanya (data lama, termasuk
// kunjungan yang masih aktif dengan beberapa kode, tidak diubah;
// batch berikutnya nempel kode aktif pertama). Indeks orders dibuat
// ulang, foreign key diperiksa sebelum commit. Aman tiap start:
// definisi tanpa UNIQUE pada bill_code = tidak melakukan apa-apa.
func EnsureOneBillCodeSchema(conn *sql.DB) error {
	var definition string
	err := conn.QueryRow(
		"SELECT sql FROM sqlite_master WHERE type = 'table' AND name = 'orders'").Scan(&definition)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	if !strings.Contains(definition, "bill_code") || !strings.Contains(strings.ToUpper(definition), "UNIQUE") {
		return nil
	}
	newDefinition := definition
	for _, variant := range []string{
		"bill_code TEXT NOT NULL UNIQUE",
		"bill_code TEXT UNIQUE NOT NULL",
		"bill_code TEXT UNIQUE",
	} {
		newDefinition = strings.Replace(newDefinition, variant,
			strings.Replace(variant, " UNIQUE", "", 1), 1)
	}
	if strings.Contains(strings.ToUpper(newDefinition), "UNIQUE") {
		return fmt.Errorf("definisi orders tidak dikenali untuk migrasi satu kode: %s", truncate(definition, 120))
	}
	newDefinition = strings.Replace(newDefinition, "CREATE TABLE orders", "CREATE TABLE orders_new", 1)
	newDefinition = strings.Replace(newDefinition, "CREATE TABLE IF NOT EXISTS orders", "CREATE TABLE orders_new", 1)

	rows, err := conn.Query("PRAGMA table_info(orders)")
	if err != nil {
		return err
	}
	columns := []string{}
	for rows.Next() {
		var cid int
		var name, typ string
		var notNull, pk int
		var dflt any
		if err := rows.Scan(&cid, &name, &typ, &notNull, &dflt, &pk); err != nil {
			rows.Close()
			return err
		}
		columns = append(columns, name)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if len(columns) == 0 {
		return fmt.Errorf("kolom orders kosong untuk migrasi satu kode")
	}
	// Indeks eksplisit orders (autoindex UNIQUE tidak punya sql dan
	// memang harus hilang bersama UNIQUE-nya).
	idxRows, err := conn.Query(
		"SELECT sql FROM sqlite_master WHERE type = 'index' AND tbl_name = 'orders' AND sql IS NOT NULL")
	if err != nil {
		return err
	}
	indexes := []string{}
	for idxRows.Next() {
		var stmt string
		if err := idxRows.Scan(&stmt); err == nil && stmt != "" {
			indexes = append(indexes, stmt)
		}
	}
	idxRows.Close()
	if err := idxRows.Err(); err != nil {
		return err
	}

	// Prosedur resmi SQLite untuk rebuild tabel yang dirujuk FK:
	// foreign_keys dimatikan SEBELUM transaksi, diperiksa lagi
	// (foreign_key_check) sebelum commit.
	if _, err := conn.Exec("PRAGMA foreign_keys=OFF"); err != nil {
		return err
	}
	defer conn.Exec("PRAGMA foreign_keys=ON")
	tx, err := conn.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	colList := strings.Join(columns, ", ")
	stmts := []string{
		newDefinition,
		"INSERT INTO orders_new(" + colList + ") SELECT " + colList + " FROM orders",
		"DROP TABLE orders",
		"ALTER TABLE orders_new RENAME TO orders",
	}
	stmts = append(stmts, indexes...)
	// Urutan AUTOINCREMENT jangan mundur sesudah rebuild.
	stmts = append(stmts,
		"DELETE FROM sqlite_sequence WHERE name IN ('orders', 'orders_new')",
		"INSERT INTO sqlite_sequence(name, seq) SELECT 'orders', COALESCE(MAX(id), 0) FROM orders")
	for _, stmt := range stmts {
		if _, err := tx.Exec(stmt); err != nil {
			return err
		}
	}
	fkRows, err := tx.Query("PRAGMA foreign_key_check")
	if err != nil {
		return err
	}
	violations := 0
	for fkRows.Next() {
		violations++
	}
	fkRows.Close()
	if err := fkRows.Err(); err != nil {
		return err
	}
	if violations > 0 {
		return fmt.Errorf("migrasi satu kode dibatalkan: %d pelanggaran foreign key", violations)
	}
	return tx.Commit()
}
