package handlers

import (
	"net/http"
	"testing"
)

// Pesanan manual "tidak kirim dapur" harus langsung siap DAN
// suppress_ticket, supaya kasir mode satu printer tidak mencetak
// tiket dapur saat tagihan dimuat ulang/dibuka.
func TestManualTidakKeDapurSuppressTicket(t *testing.T) {
	f := setupBillEditTest(t)
	status, resp := f.do(t, f.srv.CreateManualOrder, nil, map[string]any{
		"table_id":        1,
		"items":           []map[string]any{{"menu_id": f.menuA, "qty": 1}},
		"send_to_kitchen": false,
		"idempotency_key": f.key("manual-no-kitchen"),
	})
	mustStatus(t, status, http.StatusCreated, resp)
	if resp["status"] != "siap" {
		t.Fatalf("status manual tidak ke dapur = %v, mau siap", resp["status"])
	}
	if resp["suppress_ticket"] != true {
		t.Fatalf("suppress_ticket manual tidak ke dapur = %v, mau true", resp["suppress_ticket"])
	}
	var suppress int
	if err := f.conn.QueryRow(
		"SELECT suppress_ticket FROM orders WHERE source = 'kasir_manual' ORDER BY id DESC LIMIT 1",
	).Scan(&suppress); err != nil {
		t.Fatal(err)
	}
	if suppress != 1 {
		t.Fatalf("suppress_ticket di DB = %d, mau 1", suppress)
	}
}
