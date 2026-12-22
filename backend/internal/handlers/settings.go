package handlers

import (
	"net/http"
	"strconv"
	"strings"

	"salira-backend/internal/db"
)

// PrinterSettings: pengaturan printer & laci.
// Ini PENGATURAN SAJA (tahap rapikan): belum ada perintah cetak ke printer
// fisik. Cetak ESC/POS dari tablet kasir/dapur dan perintah buka laci
// diuji di tahap hardware berikutnya, setelah jembatan dari tablet dites.
// printer_enabled = saklar utama untuk semuanya. Kalau OFF, pesanan dan
// pembayaran tetap jalan, hanya tidak ada cetak dan laci tidak terbuka.
// printer_mode: "gabung" = cetak struk + buka laci sekaligus saat bayar
// lunas; "pisah" = cetak dan buka laci diatur terpisah di pengaturan,
// tetap otomatis, tanpa tombol manual.
type PrinterSettings struct {
	PrinterEnabled           bool   `json:"printer_enabled"`
	PrinterMode              string `json:"printer_mode"`
	CashierPrinterEnabled    bool   `json:"cashier_printer_enabled"`
	CashierPrinterModel      string `json:"cashier_printer_model"`
	CashierPrinterConnection string `json:"cashier_printer_connection"`
	CashierPrinterWidthMM    int    `json:"cashier_printer_width_mm"`
	KitchenPrinterEnabled    bool   `json:"kitchen_printer_enabled"`
	KitchenPrinterModel      string `json:"kitchen_printer_model"`
	KitchenPrinterConnection string `json:"kitchen_printer_connection"`
	KitchenPrinterWidthMM    int    `json:"kitchen_printer_width_mm"`
	DrawerEnabled            bool   `json:"drawer_enabled"`
	// TicketPrintMode: dapur | kasir | gabung — tempat tiket pesanan
	// dapur dicetak. gabung = tiket + struk di satu printer kasir.
	TicketPrintMode string `json:"ticket_print_mode"`
}

// GET /api/settings — staf. Mengembalikan mode + Tax + printer saat ini.
func (s *Server) GetSettings(w http.ResponseWriter, r *http.Request) {
	cfg := s.taxConfig()
	enabled, percent, label := cfg.Enabled, cfg.Percent, cfg.Label
	printer := s.printerSettings()
	writeJSON(w, http.StatusOK, map[string]any{
		"routing_mode":               s.routingMode(),
		"tax_enabled":                enabled,
		"tax_percent":                percent,
		"tax_percent_standard":       cfg.Percent,
		"tax_percent_reduced":        cfg.ReducedPercent,
		"tax_label":                  label,
		"tax_excluded":               s.taxExcluded(),
		"tax_included":               !s.taxExcluded(),
		"printer_enabled":            printer.PrinterEnabled,
		"printer_mode":               printer.PrinterMode,
		"cashier_printer_enabled":    printer.CashierPrinterEnabled,
		"cashier_printer_model":      printer.CashierPrinterModel,
		"cashier_printer_connection": printer.CashierPrinterConnection,
		"cashier_printer_width_mm":   printer.CashierPrinterWidthMM,
		"kitchen_printer_enabled":    printer.KitchenPrinterEnabled,
		"kitchen_printer_model":      printer.KitchenPrinterModel,
		"kitchen_printer_connection": printer.KitchenPrinterConnection,
		"kitchen_printer_width_mm":   printer.KitchenPrinterWidthMM,
		"drawer_enabled":             printer.DrawerEnabled,
		"ticket_print_mode":          printer.TicketPrintMode,
		"maintenance_mode":           db.GetSetting(s.DB, "maintenance_mode", "0") == "1",
		"tabehodai_price":            tabehodaiPriceSetting(s),
		"restaurant_phone":           db.GetSetting(s.DB, "restaurant_phone", "080-2210-4889"),
		"restaurant_address":         db.GetSetting(s.DB, "restaurant_address", "〒321-4306 栃木県真岡市台町4235-5"),
	})
}

// PUT /api/settings/printer — admin DAN kasir. Hanya field printer & laci
// yang boleh diubah di sini; routing dan Tax tetap admin saja lewat
// PUT /api/settings. Hanya field yang dikirim yang diubah.
func (s *Server) UpdatePrinterSettings(w http.ResponseWriter, r *http.Request) {
	var body struct {
		PrinterEnabled           *bool   `json:"printer_enabled"`
		PrinterMode              *string `json:"printer_mode"`
		CashierPrinterEnabled    *bool   `json:"cashier_printer_enabled"`
		CashierPrinterModel      *string `json:"cashier_printer_model"`
		CashierPrinterConnection *string `json:"cashier_printer_connection"`
		CashierPrinterWidthMM    *int    `json:"cashier_printer_width_mm"`
		KitchenPrinterEnabled    *bool   `json:"kitchen_printer_enabled"`
		KitchenPrinterModel      *string `json:"kitchen_printer_model"`
		KitchenPrinterConnection *string `json:"kitchen_printer_connection"`
		KitchenPrinterWidthMM    *int    `json:"kitchen_printer_width_mm"`
		DrawerEnabled            *bool   `json:"drawer_enabled"`
		TicketPrintMode          *string `json:"ticket_print_mode"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	saveBool := func(key string, v bool) error {
		val := "0"
		if v {
			val = "1"
		}
		return db.SetSetting(s.DB, key, val)
	}
	save := func(key, value string) error { return db.SetSetting(s.DB, key, value) }
	fail := func() {
		writeError(w, http.StatusInternalServerError, "gagal menyimpan pengaturan printer")
	}

	if body.PrinterEnabled != nil {
		if err := saveBool("printer_enabled", *body.PrinterEnabled); err != nil {
			fail()
			return
		}
	}
	if body.PrinterMode != nil {
		if *body.PrinterMode != "gabung" && *body.PrinterMode != "pisah" {
			writeError(w, http.StatusBadRequest, "printer_mode harus gabung atau pisah")
			return
		}
		if err := save("printer_mode", *body.PrinterMode); err != nil {
			fail()
			return
		}
	}
	validatePrinter := func(enabled *bool, model *string, connection *string, width *int, label string) bool {
		if connection != nil {
			if *connection != "usb" && *connection != "ethernet" && *connection != "bluetooth" {
				writeError(w, http.StatusBadRequest, "sambungan printer harus usb, ethernet, atau bluetooth")
				return false
			}
		}
		if width != nil && *width != 58 && *width != 80 {
			writeError(w, http.StatusBadRequest, "lebar kertas printer harus 58 atau 80")
			return false
		}
		if enabled != nil && *enabled && model != nil && strings.TrimSpace(*model) == "" {
			writeError(w, http.StatusBadRequest, "model printer "+label+" wajib diisi kalau printer diaktifkan")
			return false
		}
		return true
	}
	if !validatePrinter(body.CashierPrinterEnabled, body.CashierPrinterModel, body.CashierPrinterConnection, body.CashierPrinterWidthMM, "kasir") {
		return
	}
	if !validatePrinter(body.KitchenPrinterEnabled, body.KitchenPrinterModel, body.KitchenPrinterConnection, body.KitchenPrinterWidthMM, "dapur") {
		return
	}
	if body.CashierPrinterEnabled != nil {
		if err := saveBool("cashier_printer_enabled", *body.CashierPrinterEnabled); err != nil {
			fail()
			return
		}
	}
	if body.CashierPrinterModel != nil {
		if err := save("cashier_printer_model", strings.TrimSpace(*body.CashierPrinterModel)); err != nil {
			fail()
			return
		}
	}
	if body.CashierPrinterConnection != nil {
		if err := save("cashier_printer_connection", *body.CashierPrinterConnection); err != nil {
			fail()
			return
		}
	}
	if body.CashierPrinterWidthMM != nil {
		if err := save("cashier_printer_width_mm", strconv.Itoa(*body.CashierPrinterWidthMM)); err != nil {
			fail()
			return
		}
	}
	if body.KitchenPrinterEnabled != nil {
		if err := saveBool("kitchen_printer_enabled", *body.KitchenPrinterEnabled); err != nil {
			fail()
			return
		}
	}
	if body.KitchenPrinterModel != nil {
		if err := save("kitchen_printer_model", strings.TrimSpace(*body.KitchenPrinterModel)); err != nil {
			fail()
			return
		}
	}
	if body.KitchenPrinterConnection != nil {
		if err := save("kitchen_printer_connection", *body.KitchenPrinterConnection); err != nil {
			fail()
			return
		}
	}
	if body.KitchenPrinterWidthMM != nil {
		if err := save("kitchen_printer_width_mm", strconv.Itoa(*body.KitchenPrinterWidthMM)); err != nil {
			fail()
			return
		}
	}
	if body.TicketPrintMode != nil {
		if *body.TicketPrintMode != "dapur" && *body.TicketPrintMode != "kasir" && *body.TicketPrintMode != "gabung" {
			writeError(w, http.StatusBadRequest, "ticket_print_mode harus dapur, kasir, atau gabung")
			return
		}
		if err := save("ticket_print_mode", *body.TicketPrintMode); err != nil {
			fail()
			return
		}
	}
	if body.DrawerEnabled != nil {
		if err := saveBool("drawer_enabled", *body.DrawerEnabled); err != nil {
			fail()
			return
		}
	}
	writeJSON(w, http.StatusOK, s.printerSettings())
}

// PUT /api/settings — admin. Hanya field yang dikirim yang diubah.
// routing_mode: dapur | kasir | keduanya
// tax_percent/tax_percent_standard + tax_percent_reduced: 0-100
func (s *Server) UpdateSettings(w http.ResponseWriter, r *http.Request) {
	var body struct {
		RoutingMode       *string `json:"routing_mode"`
		TaxEnabled        *bool   `json:"tax_enabled"`
		TaxPercent        *int    `json:"tax_percent"`
		TaxPercentStd     *int    `json:"tax_percent_standard"`
		TaxPercentReduced *int    `json:"tax_percent_reduced"`
		TaxLabel          *string `json:"tax_label"`
		TaxExcluded       *bool   `json:"tax_excluded"`
		RestaurantPhone   *string `json:"restaurant_phone"`
		RestaurantAddress *string `json:"restaurant_address"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if body.RoutingMode != nil {
		if *body.RoutingMode != "dapur" && *body.RoutingMode != "kasir" && *body.RoutingMode != "keduanya" {
			writeError(w, http.StatusBadRequest, "routing_mode harus dapur, kasir, atau keduanya")
			return
		}
		if err := db.SetSetting(s.DB, "routing_mode", *body.RoutingMode); err != nil {
			writeError(w, http.StatusInternalServerError, "gagal menyimpan pengaturan")
			return
		}
	}
	if body.TaxEnabled != nil {
		v := "0"
		if *body.TaxEnabled {
			v = "1"
		}
		if err := db.SetSetting(s.DB, "tax_enabled", v); err != nil {
			writeError(w, http.StatusInternalServerError, "gagal menyimpan pengaturan")
			return
		}
	}
	if body.TaxPercent != nil {
		if *body.TaxPercent < 0 || *body.TaxPercent > 100 {
			writeError(w, http.StatusBadRequest, "pajak konsumsi standar harus 0-100")
			return
		}
		if err := db.SetSetting(s.DB, "tax_percent", strconv.Itoa(*body.TaxPercent)); err != nil {
			writeError(w, http.StatusInternalServerError, "gagal menyimpan pengaturan")
			return
		}
	}
	if body.TaxPercentStd != nil {
		if *body.TaxPercentStd < 0 || *body.TaxPercentStd > 100 {
			writeError(w, http.StatusBadRequest, "pajak konsumsi standar harus 0-100")
			return
		}
		if err := db.SetSetting(s.DB, "tax_percent", strconv.Itoa(*body.TaxPercentStd)); err != nil {
			writeError(w, http.StatusInternalServerError, "gagal menyimpan pengaturan")
			return
		}
	}
	if body.TaxPercentReduced != nil {
		if *body.TaxPercentReduced < 0 || *body.TaxPercentReduced > 100 {
			writeError(w, http.StatusBadRequest, "pajak konsumsi ringan harus 0-100")
			return
		}
		if err := db.SetSetting(s.DB, "tax_percent_reduced", strconv.Itoa(*body.TaxPercentReduced)); err != nil {
			writeError(w, http.StatusInternalServerError, "gagal menyimpan pengaturan")
			return
		}
	}
	if body.TaxLabel != nil {
		if *body.TaxLabel == "" {
			writeError(w, http.StatusBadRequest, "tax_label tidak boleh kosong")
			return
		}
		if err := db.SetSetting(s.DB, "tax_label", *body.TaxLabel); err != nil {
			writeError(w, http.StatusInternalServerError, "gagal menyimpan pengaturan")
			return
		}
	}
	if body.TaxExcluded != nil {
		v := "0"
		if *body.TaxExcluded {
			v = "1"
		}
		if err := db.SetSetting(s.DB, "tax_excluded", v); err != nil {
			writeError(w, http.StatusInternalServerError, "gagal menyimpan pengaturan")
			return
		}
	}
	if body.RestaurantPhone != nil {
		if err := db.SetSetting(s.DB, "restaurant_phone", strings.TrimSpace(*body.RestaurantPhone)); err != nil {
			writeError(w, http.StatusInternalServerError, "gagal menyimpan pengaturan")
			return
		}
	}
	if body.RestaurantAddress != nil {
		if err := db.SetSetting(s.DB, "restaurant_address", strings.TrimSpace(*body.RestaurantAddress)); err != nil {
			writeError(w, http.StatusInternalServerError, "gagal menyimpan pengaturan")
			return
		}
	}
	s.GetSettings(w, r)
}

// Health: GET /api/health — publik, untuk cek server hidup.
func (s *Server) Health(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{
		"status": "ok", "service": "salira-backend", "version": "0.1.0",
	})
}

// GET /api/public-settings — publik, hanya mode perbaikan untuk
// halaman pelanggan.
func (s *Server) GetPublicSettings(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"maintenance_mode": db.GetSetting(s.DB, "maintenance_mode", "0") == "1",
	})
}

// PUT /api/settings/maintenance — admin DAN kasir.
func (s *Server) UpdateMaintenance(w http.ResponseWriter, r *http.Request) {
	var body struct {
		MaintenanceMode *bool `json:"maintenance_mode"`
	}
	if err := decodeJSON(r, &body); err != nil || body.MaintenanceMode == nil {
		writeError(w, http.StatusBadRequest, "maintenance_mode wajib diisi")
		return
	}
	val := "0"
	if *body.MaintenanceMode {
		val = "1"
	}
	if err := db.SetSetting(s.DB, "maintenance_mode", val); err != nil {
		writeError(w, http.StatusInternalServerError, "gagal menyimpan mode perbaikan")
		return
	}
	s.Broker.Publish("maintenance_changed", map[string]any{"maintenance_mode": *body.MaintenanceMode})
	writeJSON(w, http.StatusOK, map[string]any{"maintenance_mode": *body.MaintenanceMode})
}
