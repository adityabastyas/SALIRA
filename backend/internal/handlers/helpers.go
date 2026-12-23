// Package handlers: semua endpoint HTTP Salira.
// Setiap handler membaca/menulis JSON dan SQL polos, tanpa ORM.
package handlers

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"salira-backend/internal/auth"
	"salira-backend/internal/db"
	"salira-backend/internal/sse"
)

// Server membawa semua yang dibutuhkan handler: database, broker SSE,
// secret JWT, dan alamat dasar halaman pelanggan (untuk QR meja).
type Server struct {
	DB              *sql.DB
	Broker          *sse.Broker
	JWTSecret       string
	TableLinkSecret string
	CustomerBaseURL string
	UploadDir       string // folder foto menu hasil upload (default: uploads/)

	// Rem login: kegagalan per akun+IP di memori (restart server
	// mereset hitungan; cukup untuk memperlambat tebak password).
	loginMu       sync.Mutex
	loginFailures map[string][]time.Time

	// Rem pesanan publik: checkout pelanggan per meja dan per
	// meja+IP dalam jendela waktu (lihat orders.go). Di memori,
	// restart server mereset hitungan.
	orderMu    sync.Mutex
	orderTimes map[string][]time.Time
}

// userKey adalah kunci context untuk user yang sudah login.
type userKey struct{}

// AuthUser adalah user yang dibawa di context setelah token diperiksa.
type AuthUser struct {
	ID       int64
	Username string
	Role     string
}

// --- Helper JSON ---

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func decodeJSON(r *http.Request, v any) error {
	defer r.Body.Close()
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20)) // maks 1 MB
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("body JSON tidak valid: %w", err)
	}
	return nil
}

// --- Helper auth ---

// RequireAuth memeriksa token Bearer dan, kalau roles diisi, memeriksa role.
// Dipakai sebagai pembungkus handler: RequireAuth("admin", handler).
func (s *Server) RequireAuth(roles []string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, status, msg := s.authenticate(r, roles)
		if msg != "" {
			writeError(w, status, msg)
			return
		}
		ctx := context.WithValue(r.Context(), userKey{}, user)
		next(w, r.WithContext(ctx))
	}
}

// authenticate memeriksa token + user aktif + role, tanpa menulis
// respons. Dipakai RequireAuth dan endpoint campuran publik/staf
// (mis. ?all=1 pada menu/meja hanya untuk staf yang login).
// msg kosong berarti lolos.
func (s *Server) authenticate(r *http.Request, roles []string) (AuthUser, int, string) {
	claims, err := s.parseBearer(r)
	if err != nil {
		return AuthUser{}, http.StatusUnauthorized, "login dulu: token tidak ada atau tidak valid"
	}
	// Pastikan user masih ada dan aktif di database, dan pakai
	// role/username dari database, bukan dari token. Dengan begitu
	// penonaktifan atau perubahan role oleh admin langsung berlaku,
	// tanpa menunggu token habis.
	var dbUsername, dbRole string
	var isActive int
	err = s.DB.QueryRow("SELECT username, role, is_active FROM users WHERE id = ?", claims.UserID).Scan(&dbUsername, &dbRole, &isActive)
	if err != nil {
		return AuthUser{}, http.StatusUnauthorized, "user tidak ditemukan, login ulang"
	}
	if isActive == 0 {
		return AuthUser{}, http.StatusUnauthorized, "akun sudah dinonaktifkan, login ulang"
	}
	if len(roles) > 0 {
		ok := false
		for _, role := range roles {
			if dbRole == role {
				ok = true
			}
		}
		if !ok {
			return AuthUser{}, http.StatusForbidden, "role " + dbRole + " tidak boleh mengakses ini"
		}
	}
	return AuthUser{ID: claims.UserID, Username: dbUsername, Role: dbRole}, http.StatusOK, ""
}

// requireStaffForAll: ?all=1 (data nonaktif) hanya untuk staf login.
// Tanpa ?all=1 endpoint tetap publik untuk pelanggan. Mengembalikan
// false kalau respons penolakan sudah ditulis.
func (s *Server) requireStaffForAll(w http.ResponseWriter, r *http.Request) bool {
	if r.URL.Query().Get("all") != "1" {
		return true
	}
	if _, status, msg := s.authenticate(r, []string{"admin", "kasir"}); msg != "" {
		writeError(w, status, msg)
		return false
	}
	return true
}

// parseBearer mengambil token dari header Authorization: Bearer <token>,
// atau dari query ?token= (untuk SSE/EventSource yang tidak bisa set header).
func (s *Server) parseBearer(r *http.Request) (*auth.Claims, error) {
	token := ""
	if h := r.Header.Get("Authorization"); strings.HasPrefix(h, "Bearer ") {
		token = strings.TrimSpace(strings.TrimPrefix(h, "Bearer "))
	}
	if token == "" {
		token = r.URL.Query().Get("token")
	}
	if token == "" {
		return nil, fmt.Errorf("token kosong")
	}
	return auth.ParseToken(s.JWTSecret, token)
}

// currentUser mengambil user dari context (sudah pasti ada setelah RequireAuth).
func currentUser(r *http.Request) AuthUser {
	u, _ := r.Context().Value(userKey{}).(AuthUser)
	return u
}

// --- Helper data umum ---

// taxConfig: pengaturan pajak konsumsi dua tarif dari Admin.
// Percent = tarif standar (kunci lama tax_percent, default 10),
// ReducedPercent = tarif ringan 軽減税率 (default 8).
type taxConfig struct {
	Enabled        bool
	Percent        int
	ReducedPercent int
	Excluded       bool // true harga belum termasuk pajak
	Label          string
}

func (s *Server) taxConfig() taxConfig {
	percent, _ := strconv.Atoi(db.GetSetting(s.DB, "tax_percent", "10"))
	reduced, err := strconv.Atoi(db.GetSetting(s.DB, "tax_percent_reduced", "8"))
	if err != nil {
		reduced = 8
	}
	return taxConfig{
		Enabled:        db.GetSetting(s.DB, "tax_enabled", "1") == "1",
		Percent:        percent,
		ReducedPercent: reduced,
		Excluded:       db.GetSetting(s.DB, "tax_excluded", "1") == "1",
		Label:          "Pajak konsumsi",
	}
}

// percentFor: persen satu jenis tarif menurut pengaturan saat ini.
func (c taxConfig) percentFor(rateType string) int {
	if rateType == "reduced" {
		return c.ReducedPercent
	}
	return c.Percent
}

// taxSettings: kompatibilitas pemanggil lama (tarif standar).
func (s *Server) taxSettings() (enabled bool, percent int, label string) {
	c := s.taxConfig()
	return c.Enabled, c.Percent, c.Label
}

func (s *Server) taxExcluded() bool { return s.taxConfig().Excluded }

// calcTaxGroupsFor menghitung rincian per tarif dari daftar
// (rate_type, subtotal); persen diambil dari pengaturan saat ini.
func (s *Server) calcTaxGroupsFor(parts []db.TaxGroup) (groups []db.TaxGroup, taxAmount, total int, cfg taxConfig) {
	cfg = s.taxConfig()
	for i := range parts {
		parts[i].Percent = cfg.percentFor(parts[i].RateType)
	}
	groups, taxAmount, total = db.CalcTaxGroups(parts, cfg.Enabled, cfg.Excluded)
	return
}

// calcTaxFor: satu subtotal tarif standar (pemanggil lama).
func (s *Server) calcTaxFor(subtotal int) (taxAmount, total, percent int, enabled, included bool, label string) {
	cfg := s.taxConfig()
	taxAmount, total = db.CalcTaxTotal(subtotal, cfg.Percent, cfg.Enabled, cfg.Excluded)
	return taxAmount, total, cfg.Percent, cfg.Enabled, !cfg.Excluded, cfg.Label
}

// breakdownJSON / parseBreakdown: rincian per tarif tersimpan.
func breakdownJSON(groups []db.TaxGroup) string {
	if groups == nil {
		groups = []db.TaxGroup{}
	}
	b, _ := json.Marshal(groups)
	return string(b)
}

func parseBreakdown(raw string) []db.TaxGroup {
	var groups []db.TaxGroup
	if err := json.Unmarshal([]byte(raw), &groups); err != nil || groups == nil {
		return []db.TaxGroup{}
	}
	return groups
}

// validTaxRateType menormalkan pilihan tarif item.
func validTaxRateType(v string, def string) (string, bool) {
	if v == "" {
		return def, true
	}
	if v == "standard" || v == "reduced" {
		return v, true
	}
	return def, false
}

// routingMode membaca mode kirim pesanan: dapur | kasir | keduanya.
// printerSettings membaca pengaturan printer & laci dari tabel settings.
// Default-nya mengikuti hardware yang ada di meja kasir Salira (foto
// 2026-12-12): printer thermal HS-KH80UL, lebar 80mm, ESC/POS, USB,
// duduk di atas laci uang dan tersambung ke tablet kasir lewat hub USB.
// Printer dapur belum terpasang, jadi default-nya nonaktif.
// Pengaturan yang hilang (database lama) kembali ke default ini.
func (s *Server) printerSettings() PrinterSettings {
	width := func(key string) int {
		w, _ := strconv.Atoi(db.GetSetting(s.DB, key, "80"))
		if w != 58 && w != 80 {
			return 80
		}
		return w
	}
	mode := db.GetSetting(s.DB, "printer_mode", "gabung")
	if mode != "gabung" && mode != "pisah" {
		mode = "gabung"
	}
	ticketMode := db.GetSetting(s.DB, "ticket_print_mode", "gabung")
	if ticketMode != "dapur" && ticketMode != "kasir" && ticketMode != "gabung" {
		ticketMode = "gabung"
	}
	connection := func(key string) string {
		c := db.GetSetting(s.DB, key, "usb")
		if c != "usb" && c != "ethernet" && c != "bluetooth" {
			return "usb"
		}
		return c
	}
	return PrinterSettings{
		PrinterEnabled:           db.GetSetting(s.DB, "printer_enabled", "1") == "1",
		PrinterMode:              mode,
		CashierPrinterEnabled:    db.GetSetting(s.DB, "cashier_printer_enabled", "1") == "1",
		CashierPrinterModel:      db.GetSetting(s.DB, "cashier_printer_model", "HS-KH80UL"),
		CashierPrinterConnection: connection("cashier_printer_connection"),
		CashierPrinterWidthMM:    width("cashier_printer_width_mm"),
		KitchenPrinterEnabled:    db.GetSetting(s.DB, "kitchen_printer_enabled", "0") == "1",
		KitchenPrinterModel:      db.GetSetting(s.DB, "kitchen_printer_model", ""),
		KitchenPrinterConnection: connection("kitchen_printer_connection"),
		KitchenPrinterWidthMM:    width("kitchen_printer_width_mm"),
		DrawerEnabled:            db.GetSetting(s.DB, "drawer_enabled", "1") == "1",
		TicketPrintMode:          ticketMode,
	}
}

func (s *Server) routingMode() string {
	m := db.GetSetting(s.DB, "routing_mode", "keduanya")
	if m != "dapur" && m != "kasir" && m != "keduanya" {
		return "keduanya"
	}
	return m
}

// customerURL membuat URL halaman pelanggan untuk satu nomor meja.
// URL inilah yang dikodekan ke dalam QR di tiap meja. URL membawa kode
// rahasia (key) yang ditandatangani server untuk nomor meja itu, supaya
// pelanggan tidak bisa mengganti ?table=4 menjadi ?table=5: kode untuk
// meja lain tidak akan cocok dan backend menolaknya (halaman 404).
// Kodenya tidak ada masa berlakunya, karena QR dicetak dan ditempel di
// meja; kalau secret-nya diganti, semua QR harus dicetak ulang.
func (s *Server) customerURL(tableNumber int) string {
	base := strings.TrimRight(s.CustomerBaseURL, "/")
	return fmt.Sprintf("%s/order?table=%d&key=%s", base, tableNumber, s.tableLinkKey(tableNumber))
}

// tableLinkKey membuat kode HMAC-SHA256 untuk satu nomor meja.
// Hanya 32 karakter pertama yang dipakai, cukup untuk QR yang dicetak.
func (s *Server) tableLinkKey(tableNumber int) string {
	mac := hmac.New(sha256.New, []byte(s.TableLinkSecret))
	_, _ = mac.Write([]byte(fmt.Sprintf("salira-table:%d", tableNumber)))
	return hex.EncodeToString(mac.Sum(nil))[:32]
}

// validTableLinkKey memeriksa kode key untuk nomor meja, dengan
// perbandingan waktu-konstan supaya tidak bisa ditebak lewat timing.
func (s *Server) validTableLinkKey(tableNumber int, key string) bool {
	expected := s.tableLinkKey(tableNumber)
	if len(key) != len(expected) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(key), []byte(expected)) == 1
}

// pathID mengambil {id} dari pola route Go 1.22, misal /api/orders/{id}.
func pathID(r *http.Request, name string) (int64, error) {
	return strconv.ParseInt(r.PathValue(name), 10, 64)
}

// queryInt membaca query ?x= angka, atau default kalau kosong/tidak valid.
func queryInt(r *http.Request, name string, def int) int {
	v := r.URL.Query().Get(name)
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return def
	}
	return n
}
