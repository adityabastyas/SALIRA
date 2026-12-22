// Seed: data awal Salira. Hanya jalan kalau tabel users masih kosong,
// jadi aman dijalankan berulang kali (tidak menduplikasi data).
// Password TIDAK ditulis hash-nya sebagai konstanta: hash bcrypt dibuat
// di sini saat seed, dari password polos di bawah, lalu disimpan hash-nya.
package db

import (
	"database/sql"
	"fmt"
	"time"

	"golang.org/x/crypto/bcrypt"
)

type seedMenu struct {
	Category, Name, Desc string
	Price, Stock         int
	Image                string
}

var seedMenus = []seedMenu{
	{"Makanan Utama", "Nasi Ayam Geprek", "Ayam geprek pedas dengan nasi hangat.", 22000, -1, ""},
	{"Makanan Utama", "Mie Goreng Spesial", "Mie goreng dengan telur dan ayam.", 25000, -1, ""},
	{"Makanan Utama", "Nasi Rendang Sapi", "Rendang sapi empuk dengan nasi.", 35000, -1, ""},
	{"Makanan Utama", "Ayam Bakar Madu", "Ayam bakar olesan madu yang manis gurih.", 32000, 0, ""},
	{"Minuman", "Es Teh Manis", "Teh manis dingin yang menyegarkan.", 8000, -1, ""},
	{"Minuman", "Es Jeruk Segar", "Jeruk peras asli, dingin.", 12000, -1, ""},
	{"Minuman", "Kopi Susu Gula Aren", "Kopi susu dengan gula aren.", 18000, -1, ""},
	{"Minuman", "Jus Alpukat", "Jus alpukat kental, sisa 3 porsi di contoh.", 20000, 3, ""},
	{"Dessert", "Puding Cokelat", "Puding cokelat lembut dan dingin.", 15000, -1, ""},
	{"Dessert", "Es Krim Vanilla", "Es krim vanilla satu scoop.", 16000, -1, ""},
	{"Snack", "Kentang Goreng", "Kentang goreng renyah dengan saus.", 17000, -1, ""},
	{"Snack", "Pisang Goreng Cokelat Keju", "Pisang goreng taburan cokelat dan keju.", 18000, -1, ""},
	{"Snack", "Risoles Mayo", "Risoles isi mayo, digoreng renyah.", 14000, -1, ""},
}

// Seed mengisi data awal. Panggil sekali saat server mulai.
func Seed(conn *sql.DB) error {
	var count int
	if err := conn.QueryRow("SELECT COUNT(*) FROM users").Scan(&count); err != nil {
		return err
	}
	if count > 0 {
		return nil // sudah pernah di-seed, jangan ulangi
	}

	now := time.Now().UTC().Format(time.RFC3339)
	tx, err := conn.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// 1. User: password di-hash di sini, bukan disimpan polos.
	users := []struct{ username, password, role string }{
		{"admin", "admin123", "admin"},
		{"kasir", "kasir123", "kasir"},
	}
	for _, u := range users {
		hash, err := bcrypt.GenerateFromPassword([]byte(u.password), bcrypt.DefaultCost)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(
			"INSERT INTO users(username, password_hash, role, created_at) VALUES(?, ?, ?, ?)",
			u.username, string(hash), u.role, now); err != nil {
			return err
		}
	}

	// 2. Meja 1-8. qr_code diisi URL pesanan pelanggan (lihat handlers).
	for n := 1; n <= 8; n++ {
		if _, err := tx.Exec(
			"INSERT INTO tables(number, name, qr_code, status, created_at) VALUES(?, ?, '', 'kosong', ?)",
			n, fmt.Sprintf("Meja %d", n), now); err != nil {
			return err
		}
	}

	// 3. Kategori.
	catIDs := map[string]int64{}
	categories := []struct {
		name string
		ord  int
	}{
		{"Makanan Utama", 1}, {"Minuman", 2}, {"Dessert", 3}, {"Snack", 4},
	}
	for _, c := range categories {
		res, err := tx.Exec("INSERT INTO categories(name, sort_order) VALUES(?, ?)", c.name, c.ord)
		if err != nil {
			return err
		}
		id, _ := res.LastInsertId()
		catIDs[c.name] = id
	}

	// 4. Menu + 1 contoh varian (Level Pedas & Topping di Nasi Ayam Geprek).
	var geprekID int64
	for _, m := range seedMenus {
		res, err := tx.Exec(
			`INSERT INTO menu_items(category_id, name, description, price, image_url, stock, is_active, created_at)
			 VALUES(?, ?, ?, ?, ?, ?, 1, ?)`,
			catIDs[m.Category], m.Name, m.Desc, m.Price, m.Image, m.Stock, now)
		if err != nil {
			return err
		}
		id, _ := res.LastInsertId()
		if m.Name == "Nasi Ayam Geprek" {
			geprekID = id
		}
	}
	if geprekID != 0 {
		// Varian "Level Pedas": Tidak Pedas (0), Pedas (+0), Sangat Pedas (+2000).
		res, err := tx.Exec("INSERT INTO variants(menu_id, name) VALUES(?, ?)", geprekID, "Level Pedas")
		if err != nil {
			return err
		}
		vid, _ := res.LastInsertId()
		for _, o := range []struct {
			name  string
			delta int
		}{{"Tidak Pedas", 0}, {"Pedas", 0}, {"Sangat Pedas", 2000}} {
			if _, err := tx.Exec("INSERT INTO variant_options(variant_id, name, price_delta) VALUES(?, ?, ?)", vid, o.name, o.delta); err != nil {
				return err
			}
		}
		// Varian "Topping": Keju Leleh (+5000).
		res, err = tx.Exec("INSERT INTO variants(menu_id, name) VALUES(?, ?)", geprekID, "Topping")
		if err != nil {
			return err
		}
		vid, _ = res.LastInsertId()
		if _, err := tx.Exec("INSERT INTO variant_options(variant_id, name, price_delta) VALUES(?, ?, ?)", vid, "Keju Leleh", 5000); err != nil {
			return err
		}
	}

	// 5. Pengaturan: mode kirim pesanan + Tax + printer & laci.
	// Printer kasir default mengikuti hardware yang ada: HS-KH80UL 80mm
	// ESC/POS USB di atas laci uang. Printer dapur belum terpasang.
	settings := map[string]string{
		"routing_mode":               "keduanya", // dapur | kasir | keduanya
		"tax_enabled":                "1",
		"tax_percent":                "10",
		"tax_label":                  "Pajak konsumsi",
		"tax_percent_reduced":        "8",
		"tax_excluded":               "1", // 1 = harga belum termasuk pajak (ditambah di atas)
		"printer_enabled":            "1",
		"printer_mode":               "gabung", // gabung | pisah
		"cashier_printer_enabled":    "1",
		"cashier_printer_model":      "HS-KH80UL",
		"cashier_printer_connection": "usb",
		"cashier_printer_width_mm":   "80",
		"kitchen_printer_enabled":    "0",
		"kitchen_printer_model":      "",
		"kitchen_printer_connection": "usb",
		"kitchen_printer_width_mm":   "80",
		"drawer_enabled":             "1",
		"ticket_print_mode":          "gabung", // dapur | kasir | gabung (satu printer kasir)
	}
	for k, v := range settings {
		if _, err := tx.Exec("INSERT INTO settings(key, value) VALUES(?, ?)", k, v); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// SeedShop mengisi contoh produk supermarket kecil hanya kalau tabel
// produk toko masih kosong. Aman untuk database live: tidak menyentuh
// data restoran. Nama diberi label (contoh) supaya tidak dikira data
// asli pemilik; admin menggantinya dari tab Produk Toko.
func SeedShop(conn *sql.DB) error {
	var count int
	if err := conn.QueryRow("SELECT COUNT(*) FROM shop_products").Scan(&count); err != nil {
		return err
	}
	if count > 0 {
		return nil
	}
	now := time.Now().UTC().Format(time.RFC3339)
	tx, err := conn.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	categories := []string{"Bahan Segar", "Bumbu & Saus", "Sembako"}
	catIDs := map[string]int64{}
	for i, name := range categories {
		res, err := tx.Exec("INSERT INTO shop_categories(name, sort_order) VALUES(?, ?) ON CONFLICT(name) DO NOTHING", name, i+1)
		if err != nil {
			return err
		}
		id, _ := res.LastInsertId()
		if id == 0 {
			if err := tx.QueryRow("SELECT id FROM shop_categories WHERE name = ?", name).Scan(&id); err != nil {
				return err
			}
		}
		catIDs[name] = id
	}
	products := []struct {
		category, name string
		price, stock   int
	}{
		{"Bahan Segar", "Daging Sapi (contoh)", 1200, -1},
		{"Bahan Segar", "Ayam Utuh (contoh)", 900, -1},
		{"Bahan Segar", "Cabai Merah (contoh)", 300, -1},
		{"Bahan Segar", "Telur 10 Butir (contoh)", 350, -1},
		{"Bumbu & Saus", "Kecap Manis (contoh)", 450, -1},
		{"Bumbu & Saus", "Saus Sambal (contoh)", 380, -1},
		{"Bumbu & Saus", "Bumbu Rendang (contoh)", 250, -1},
		{"Sembako", "Beras 5 kg (contoh)", 2800, -1},
		{"Sembako", "Mie Instan (contoh)", 150, -1},
		{"Sembako", "Kopi Bubuk (contoh)", 600, -1},
	}
	for _, p := range products {
		if _, err := tx.Exec(
			"INSERT INTO shop_products(category_id, name, price, stock, created_at) VALUES(?, ?, ?, ?, ?)",
			catIDs[p.category], p.name, p.price, p.stock, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}
