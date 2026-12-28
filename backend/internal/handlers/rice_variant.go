package handlers

// Varian Nasi (28 Des): pemasangan massal yang aman dari Admin.
// Setiap menu kandidat mendapat grup varian "Nasi" dengan opsi
// "Nasi Biasa" (+¥0, pilihan pertama/default) lalu "Nasi Uduk"
// (+¥100). Grup varian lain pada menu yang sama tidak disentuh.
//
// Pengaman backend (tidak percaya daftar dari frontend):
//   - hanya menu aktif yang dipasang; menu tidak ditemukan/nonaktif
//     dilewati dan dilaporkan, bukan menggagalkan seluruh batch;
//   - nama menu ATAU kategori yang mengandung bakso/mie/bihun/bubur/
//     minuman/kopi/teh/jus dilewati (menu berkuah/mie/bubur/minuman
//     tidak pakai pilihan nasi). Kata "es" hanya dihitung sebagai kata
//     utuh ("Es Teh"), supaya menu seperti "Nasi Rendang Spesial"
//     tidak ikut terbuang hanya karena mengandung huruf e+s;
//   - seluruh batch satu transaksi: gagal di tengah = rollback semua;
//   - idempoten: grup "Nasi" yang sudah benar persis dibiarkan apa
//     adanya (id opsi tidak berubah), yang belum benar dirapikan
//     (nama grup, opsi, urutan Biasa->Uduk, delta 0/100).

import (
	"database/sql"
	"fmt"
	"net/http"
	"regexp"
	"strings"
)

const (
	riceGroupName  = "Nasi"
	ricePlainName  = "Nasi Biasa"
	ricePlainDelta = 0
	riceUdukName   = "Nasi Uduk"
	riceUdukDelta  = 100
	riceVariantMax = 500
)

var riceExcludedWords = []string{
	"bakso", "mie", "bihun", "bubur", "minuman", "kopi", "teh", "jus",
}

// "es" sebagai kata utuh saja (Es Teh, Es Jeruk, kategori Es).
var riceExcludedEsWord = regexp.MustCompile(`(^|[^a-z])es([^a-z]|$)`)

func riceVariantExcluded(name, category string) bool {
	haystack := strings.ToLower(name + " " + category)
	for _, word := range riceExcludedWords {
		if strings.Contains(haystack, word) {
			return true
		}
	}
	return riceExcludedEsWord.MatchString(haystack)
}

type riceVariantSkip struct {
	MenuID int64  `json:"menu_id"`
	Name   string `json:"name,omitempty"`
	Reason string `json:"reason"`
}

// POST /api/menu/rice-variant — admin saja.
// Body: {menu_ids:[...]}. Jawaban melaporkan berapa menu terpasang
// (applied = sekarang punya grup Nasi yang benar, termasuk yang sudah
// benar sebelumnya), berapa grup baru dibuat (created), berapa grup
// lama dirapikan (updated), berapa sudah benar (unchanged), dan menu
// yang dilewati beserta alasannya (skipped).
func (s *Server) InstallRiceVariant(w http.ResponseWriter, r *http.Request) {
	var body struct {
		MenuIDs []int64 `json:"menu_ids"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if len(body.MenuIDs) == 0 {
		writeError(w, http.StatusBadRequest, "menu_ids wajib diisi")
		return
	}
	if len(body.MenuIDs) > riceVariantMax {
		writeError(w, http.StatusBadRequest, "maksimal 500 menu sekali pasang")
		return
	}
	// Dedupe, urutan kiriman dipertahankan.
	seen := map[int64]bool{}
	ids := make([]int64, 0, len(body.MenuIDs))
	for _, id := range body.MenuIDs {
		if seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}

	tx, err := s.DB.Begin()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "gagal memasang varian nasi")
		return
	}
	defer tx.Rollback()

	appliedIDs := []int64{}
	skipped := []riceVariantSkip{}
	created, updated, unchanged := 0, 0, 0
	for _, id := range ids {
		if id <= 0 {
			skipped = append(skipped, riceVariantSkip{MenuID: id, Reason: "id menu tidak valid"})
			continue
		}
		var name, category string
		var active int
		err := tx.QueryRow(
			`SELECT m.name, c.name, m.is_active FROM menu_items m
			 JOIN categories c ON c.id = m.category_id WHERE m.id = ?`, id,
		).Scan(&name, &category, &active)
		if err == sql.ErrNoRows {
			skipped = append(skipped, riceVariantSkip{MenuID: id, Reason: "menu tidak ditemukan"})
			continue
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "gagal memasang varian nasi")
			return
		}
		if active != 1 {
			skipped = append(skipped, riceVariantSkip{MenuID: id, Name: name, Reason: "menu nonaktif"})
			continue
		}
		if riceVariantExcluded(name, category) {
			skipped = append(skipped, riceVariantSkip{MenuID: id, Name: name, Reason: "menu bakso/mie/bubur/minuman tidak dipasang varian nasi"})
			continue
		}
		result, err := ensureRiceVariantTx(tx, id)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "gagal memasang varian nasi")
			return
		}
		switch result {
		case "created":
			created++
		case "updated":
			updated++
		default:
			unchanged++
		}
		appliedIDs = append(appliedIDs, id)
	}
	if err := tx.Commit(); err != nil {
		writeError(w, http.StatusInternalServerError, "gagal memasang varian nasi")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":      "ok",
		"requested":   len(ids),
		"applied":     len(appliedIDs),
		"applied_ids": appliedIDs,
		"created":     created,
		"updated":     updated,
		"unchanged":   unchanged,
		"skipped":     skipped,
	})
}

// ensureRiceVariantTx memastikan satu menu punya tepat satu grup
// "Nasi" dengan opsi [Nasi Biasa +0, Nasi Uduk +100] berurutan.
// Mengembalikan "created" (grup belum ada), "updated" (grup ada tapi
// dirapikan), atau "unchanged" (sudah benar persis, tidak disentuh).
// Grup varian lain tidak diubah sama sekali.
func ensureRiceVariantTx(tx txQueryer, menuID int64) (string, error) {
	rows, err := tx.Query(
		"SELECT id, name FROM variants WHERE menu_id = ? AND lower(trim(name)) = 'nasi' ORDER BY id",
		menuID)
	if err != nil {
		return "", err
	}
	type group struct {
		id   int64
		name string
	}
	groups := []group{}
	for rows.Next() {
		var g group
		if err := rows.Scan(&g.id, &g.name); err != nil {
			rows.Close()
			return "", err
		}
		groups = append(groups, g)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return "", err
	}
	rows.Close()

	if len(groups) == 0 {
		res, err := tx.Exec("INSERT INTO variants(menu_id, name) VALUES(?, ?)", menuID, riceGroupName)
		if err != nil {
			return "", err
		}
		vid, _ := res.LastInsertId()
		if err := insertRiceOptionsTx(tx, vid); err != nil {
			return "", err
		}
		return "created", nil
	}

	keep := groups[0]
	changed := false
	// Grup "Nasi" ganda (hasil edit manual) digabung jadi satu:
	// yang pertama dipertahankan, sisanya dihapus beserta opsinya.
	for _, dup := range groups[1:] {
		if _, err := tx.Exec("DELETE FROM variant_options WHERE variant_id = ?", dup.id); err != nil {
			return "", err
		}
		if _, err := tx.Exec("DELETE FROM variants WHERE id = ?", dup.id); err != nil {
			return "", err
		}
		changed = true
	}
	if keep.name != riceGroupName {
		if _, err := tx.Exec("UPDATE variants SET name = ? WHERE id = ?", riceGroupName, keep.id); err != nil {
			return "", err
		}
		changed = true
	}

	orows, err := tx.Query(
		"SELECT id, name, price_delta FROM variant_options WHERE variant_id = ? ORDER BY id", keep.id)
	if err != nil {
		return "", err
	}
	type option struct {
		id    int64
		name  string
		delta int
	}
	options := []option{}
	for orows.Next() {
		var o option
		if err := orows.Scan(&o.id, &o.name, &o.delta); err != nil {
			orows.Close()
			return "", err
		}
		options = append(options, o)
	}
	if err := orows.Err(); err != nil {
		orows.Close()
		return "", err
	}
	orows.Close()

	// Sudah benar persis (urutan + nama + delta): jangan disentuh,
	// supaya id opsi stabil dan pemasangan ulang benar-benar no-op.
	if len(options) == 2 &&
		options[0].name == ricePlainName && options[0].delta == ricePlainDelta &&
		options[1].name == riceUdukName && options[1].delta == riceUdukDelta {
		if changed {
			return "updated", nil
		}
		return "unchanged", nil
	}
	// Belum benar (opsi hilang/terbalik/delta salah/ada opsi ekstra di
	// grup Nasi): tulis ulang opsi grup ini saja, Biasa dulu baru Uduk,
	// supaya default pelanggan/kasir selalu Nasi Biasa.
	if _, err := tx.Exec("DELETE FROM variant_options WHERE variant_id = ?", keep.id); err != nil {
		return "", err
	}
	if err := insertRiceOptionsTx(tx, keep.id); err != nil {
		return "", err
	}
	return "updated", nil
}

func insertRiceOptionsTx(tx txQueryer, variantID int64) error {
	if _, err := tx.Exec(
		"INSERT INTO variant_options(variant_id, name, price_delta) VALUES(?, ?, ?)",
		variantID, ricePlainName, ricePlainDelta); err != nil {
		return err
	}
	_, err := tx.Exec(
		"INSERT INTO variant_options(variant_id, name, price_delta) VALUES(?, ?, ?)",
		variantID, riceUdukName, riceUdukDelta)
	return err
}

// resolveVariantOptionsTx memvalidasi opsi varian pilihan untuk satu
// menu (dipakai pesanan pelanggan/manual dan Tambah Makanan kasir):
// opsi harus milik menu itu, satu grup hanya boleh dipilih satu opsi,
// delta dijumlahkan ke harga satuan, dan snapshot {variant, option,
// price_delta} dikembalikan untuk disimpan di order_items.
//
// Pengaman default nasi: menu yang punya grup "Nasi" tapi tidak ada
// opsi nasi yang dipilih (mis. klien lama) otomatis memakai
// "Nasi Biasa" (+¥0), supaya dapur selalu tahu nasinya biasa dan
// harga tidak berubah. Pilihan "Nasi Uduk" menambah ¥100.
func resolveVariantOptionsTx(tx txQueryer, menuID int64, menuName string, optionIDs []int64) (int, []map[string]any, error) {
	deltaTotal := 0
	variantList := []map[string]any{}
	seenOption := map[int64]bool{}
	seenGroup := map[int64]bool{}
	for _, optID := range optionIDs {
		if seenOption[optID] {
			continue // option_id berulang tidak dihitung berkali-kali
		}
		seenOption[optID] = true
		var opt struct {
			VariantID   int64
			VariantName string
			OptionName  string
			Delta       int
			MenuID      int64
		}
		err := tx.QueryRow(
			`SELECT v.id, v.name, vo.name, vo.price_delta, v.menu_id
			 FROM variant_options vo JOIN variants v ON v.id = vo.variant_id
			 WHERE vo.id = ?`, optID,
		).Scan(&opt.VariantID, &opt.VariantName, &opt.OptionName, &opt.Delta, &opt.MenuID)
		if err == sql.ErrNoRows {
			return 0, nil, fmt.Errorf("varian tidak ditemukan (option id %d)", optID)
		}
		if err != nil {
			return 0, nil, err
		}
		if opt.MenuID != menuID {
			return 0, nil, fmt.Errorf("varian %s bukan varian dari %s", opt.OptionName, menuName)
		}
		if seenGroup[opt.VariantID] {
			return 0, nil, fmt.Errorf("varian %s hanya boleh dipilih satu", opt.VariantName)
		}
		seenGroup[opt.VariantID] = true
		deltaTotal += opt.Delta
		variantList = append(variantList, map[string]any{
			"variant": opt.VariantName, "option": opt.OptionName, "price_delta": opt.Delta,
		})
	}

	// Default Nasi Biasa bila grup Nasi ada tapi belum dipilih.
	var riceGroupID int64
	err := tx.QueryRow(
		"SELECT id FROM variants WHERE menu_id = ? AND lower(trim(name)) = 'nasi' ORDER BY id LIMIT 1",
		menuID).Scan(&riceGroupID)
	if err == nil && !seenGroup[riceGroupID] {
		var plainDelta int
		err := tx.QueryRow(
			`SELECT price_delta FROM variant_options
			 WHERE variant_id = ? AND lower(trim(name)) = 'nasi biasa' ORDER BY id LIMIT 1`,
			riceGroupID).Scan(&plainDelta)
		if err == nil {
			deltaTotal += plainDelta
			variantList = append(variantList, map[string]any{
				"variant": riceGroupName, "option": ricePlainName, "price_delta": plainDelta,
			})
		} else if err != sql.ErrNoRows {
			return 0, nil, err
		}
	} else if err != nil && err != sql.ErrNoRows {
		return 0, nil, err
	}
	return deltaTotal, variantList, nil
}
