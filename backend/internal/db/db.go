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
	return err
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

// CalcTax menghitung Tax dalam Rupiah (integer, dibulatkan ke Rupiah terdekat).
// Rumus: round(subtotal * persen / 100). Kalau Tax dimatikan, hasilnya 0.
func CalcTax(subtotal, percent int, enabled bool) int {
	if !enabled || percent <= 0 || subtotal <= 0 {
		return 0
	}
	return int((int64(subtotal)*int64(percent) + 50) / 100)
}

// EnsureIdempotencyColumns menambah kolom kunci anti-dobel ke penjualan
// toko, tabehodai, dan order. Aman dijalankan tiap start.
func EnsureIdempotencyColumns(conn *sql.DB) error {
	for _, table := range []string{"shop_sales", "tabehodai_sales", "orders"} {
		if err := ensureColumn(conn, table, "idempotency_key",
			"ALTER TABLE "+table+" ADD COLUMN idempotency_key TEXT"); err != nil {
			return err
		}
		if _, err := conn.Exec("CREATE UNIQUE INDEX IF NOT EXISTS idx_" + table +
			"_idem ON " + table + "(idempotency_key) WHERE idempotency_key IS NOT NULL"); err != nil {
			return err
		}
	}
	return nil
}
