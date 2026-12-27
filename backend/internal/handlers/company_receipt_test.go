package handlers

import (
	"fmt"
	"net/http"
	"testing"
)

func TestStrukPerusahaanAuditTanpaUbahPembayaran(t *testing.T) {
	f := setupBillEditTest(t)
	order := f.order(t, 1, f.menuA, 1) // 1000 + pajak 10% = 1100
	status, paid := f.pay(t, order.BillCode, 1100, 1100, f.key("pay"))
	mustStatus(t, status, http.StatusOK, paid)
	paymentID := int64(num(paid, "payment_id"))
	if paymentID <= 0 {
		t.Fatalf("payment_id kosong: %v", paid)
	}

	// Nama kosong ditolak, tidak ada audit.
	status, resp := f.do(t, f.srv.RecordCompanyReceipt,
		map[string]string{"id": fmt.Sprint(paymentID)},
		map[string]any{"company_name": "   "})
	mustStatus(t, status, http.StatusBadRequest, resp)

	// Karakter kontrol dibuang, spasi dirapikan.
	status, resp = f.do(t, f.srv.RecordCompanyReceipt,
		map[string]string{"id": fmt.Sprint(paymentID)},
		map[string]any{"company_name": "  ○○農業\x1b株式会社  "})
	mustStatus(t, status, http.StatusOK, resp)
	if resp["company_name"] != "○○農業株式会社" || resp["source"] != "restoran" ||
		resp["bill_code"] != order.BillCode || resp["actor_username"] != "kasir" {
		t.Fatalf("audit struk perusahaan salah: %v", resp)
	}
	if n := f.count(t, "SELECT COUNT(*) FROM company_receipt_prints WHERE history_id = ?", paymentID); n != 1 {
		t.Fatalf("audit tercatat %d mau 1", n)
	}
	// Pembayaran tidak berubah sama sekali.
	var total, amountPaid int
	if err := f.conn.QueryRow(
		"SELECT total, amount_paid FROM payments WHERE id = ?", paymentID,
	).Scan(&total, &amountPaid); err != nil {
		t.Fatal(err)
	}
	if total != 1100 || amountPaid != 1100 {
		t.Fatalf("pembayaran berubah: total %d dibayar %d", total, amountPaid)
	}

	// Detail History menampilkan auditnya.
	status, detail := f.do(t, f.srv.HistoryDetail,
		map[string]string{"id": fmt.Sprint(paymentID)}, map[string]any{})
	mustStatus(t, status, http.StatusOK, detail)
	receipts, _ := detail["company_receipts"].([]any)
	if len(receipts) != 1 {
		t.Fatalf("company_receipts %d mau 1: %v", len(receipts), detail["company_receipts"])
	}

	// Audit pembatalan dan history tidak ada ditolak.
	status, resp = f.do(t, f.srv.RecordCompanyReceipt,
		map[string]string{"id": "-2000001"},
		map[string]any{"company_name": "PT Contoh"})
	mustStatus(t, status, http.StatusConflict, resp)
	status, resp = f.do(t, f.srv.RecordCompanyReceipt,
		map[string]string{"id": "999999"},
		map[string]any{"company_name": "PT Contoh"})
	mustStatus(t, status, http.StatusNotFound, resp)
}
