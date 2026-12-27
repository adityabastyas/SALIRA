package handlers

// Cetak Struk Perusahaan: kasir/admin mencetak ulang struk transaksi
// yang SUDAH lunas dengan nama perusahaan penerima dan
// 但し、飲食代として, supaya perusahaan pembeli bisa mengklaim
// biaya/pajaknya. Endpoint ini hanya mencatat audit cetaknya
// (siapa, perusahaan apa, kapan) di company_receipt_prints;
// pembayaran, total, pajak, stok, dan laci tidak disentuh sama
// sekali. Cetak fisiknya tetap lewat bridge/browser di frontend
// dengan kick_drawer=false.

import (
	"net/http"
	"strings"
	"unicode"
)

type CompanyReceiptPrint struct {
	ID            int64  `json:"id"`
	HistoryID     int64  `json:"history_id"`
	Source        string `json:"source"`
	BillCode      string `json:"bill_code"`
	CompanyName   string `json:"company_name"`
	ActorUsername string `json:"actor_username"`
	CreatedAt     string `json:"created_at"`
}

// cleanCompanyName merapikan nama perusahaan dari kasir: spasi
// berlebih diringkas dan karakter kontrol dibuang, supaya nama
// tidak bisa menyelipkan perintah printer (ESC/GS) ke struk.
func cleanCompanyName(raw string) string {
	cleaned := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, raw)
	return strings.Join(strings.Fields(cleaned), " ")
}

func loadCompanyReceiptPrintsQ(q queryer, historyID int64) []CompanyReceiptPrint {
	rows, err := q.Query(
		`SELECT id, history_id, source, bill_code, company_name,
		        actor_username, created_at
		   FROM company_receipt_prints WHERE history_id = ? ORDER BY id`, historyID)
	if err != nil {
		// Tabel belum ada (database lama sebelum migrasi 013):
		// detail History tetap jalan, auditnya kosong.
		return []CompanyReceiptPrint{}
	}
	defer rows.Close()
	out := []CompanyReceiptPrint{}
	for rows.Next() {
		var p CompanyReceiptPrint
		if err := rows.Scan(&p.ID, &p.HistoryID, &p.Source, &p.BillCode,
			&p.CompanyName, &p.ActorUsername, &p.CreatedAt); err != nil {
			continue
		}
		out = append(out, p)
	}
	return out
}

// POST /api/history/{id}/company-receipt — staf (kasir/admin).
// Body {company_name}. Transaksi harus ada dan sudah lunas:
// restoran (payment_id positif), toko (-id), tabehodai
// (-1000000-id). Audit pembatalan (-2000000-id) ditolak.
func (s *Server) RecordCompanyReceipt(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil || id == 0 {
		writeError(w, http.StatusBadRequest, "id history tidak valid")
		return
	}
	if id <= -2000000 {
		writeError(w, http.StatusConflict, "tagihan dibatalkan tidak bisa dicetak struk perusahaan")
		return
	}
	var body struct {
		CompanyName string `json:"company_name"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "data tidak valid")
		return
	}
	companyName := cleanCompanyName(body.CompanyName)
	if companyName == "" {
		writeError(w, http.StatusBadRequest, "nama perusahaan wajib diisi")
		return
	}
	if len([]rune(companyName)) > 100 {
		writeError(w, http.StatusBadRequest, "nama perusahaan maksimal 100 karakter")
		return
	}

	source := "restoran"
	sourceID := id
	var billCode string
	var query string
	switch {
	case id <= -1000000:
		source, sourceID = "tabehodai", -1000000-id
		query = "SELECT code FROM tabehodai_sales WHERE id = ?"
	case id < 0:
		source, sourceID = "toko", -id
		query = "SELECT code FROM shop_sales WHERE id = ?"
	default:
		query = `SELECT o.bill_code FROM payments p
		           JOIN orders o ON o.id = p.order_id WHERE p.id = ?`
	}
	if err := s.DB.QueryRow(query, sourceID).Scan(&billCode); err != nil {
		writeError(w, http.StatusNotFound, "history tidak ditemukan")
		return
	}

	actor := currentUser(r)
	now := nowStr()
	res, err := s.DB.Exec(
		`INSERT INTO company_receipt_prints
		   (history_id, source, source_id, bill_code, company_name,
		    actor_id, actor_username, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		id, source, sourceID, billCode, companyName, actor.ID, actor.Username, now)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "gagal mencatat struk perusahaan")
		return
	}
	printID, _ := res.LastInsertId()
	writeJSON(w, http.StatusOK, CompanyReceiptPrint{
		ID: printID, HistoryID: id, Source: source, BillCode: billCode,
		CompanyName: companyName, ActorUsername: actor.Username, CreatedAt: now,
	})
}
