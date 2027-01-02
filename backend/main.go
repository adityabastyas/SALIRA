// Salira backend — Stage 2 (tanpa Docker).
//
// Jalankan dari folder backend:
//
//	go run .
//
// Server mendengarkan di PORT (default 8080) dan memakai SQLite di
// DATABASE_PATH (default salira.db di folder ini). Skema dijalankan
// otomatis saat start, dan data awal diisi kalau database masih kosong.
// Semua penjelasan cara jalan ada di README.md.
package main

import (
	_ "embed"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"salira-backend/internal/db"
	"salira-backend/internal/handlers"
	"salira-backend/internal/sse"
)

//go:embed migrations/001_schema.sql
var schemaSQL string

//go:embed migrations/002_users_is_active.sql
var usersActiveSQL string

//go:embed migrations/003_tables_is_active.sql
var tablesActiveSQL string

//go:embed migrations/004_tables_finished.sql
var tablesFinishedSQL string

//go:embed migrations/005_shop.sql
var shopSQL string

//go:embed migrations/006_tabehodai.sql
var tabehodaiSQL string

//go:embed migrations/007_tabehodai_items.sql
var tabehodaiItemsSQL string

//go:embed migrations/008_idempotency.sql
var idempotencySQL string
var _ = idempotencySQL

//go:embed migrations/009_dua_tarif_pajak.sql
var duaTarifPajakSQL string
var _ = duaTarifPajakSQL

//go:embed migrations/010_edit_tagihan.sql
var editTagihanSQL string

//go:embed migrations/011_promo_batal_edit_history.sql
var promoBatalEditHistorySQL string

//go:embed migrations/012_detail_tagihan_makanan_hapus.sql
var detailTagihanMakananHapusSQL string
var _ = detailTagihanMakananHapusSQL

//go:embed migrations/013_struk_perusahaan.sql
var strukPerusahaanSQL string

func main() {
	loadEnvFile(".env") // file .env opsional; kalau tidak ada, pakai environment biasa

	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))
	slog.SetDefault(logger)

	// Fail-start: secret kosong/lemah/default TIDAK boleh jalan.
	// Secret ini menandatangani token login dan (kalau TABLE_QR_SECRET
	// kosong) kode QR meja; secret yang bisa ditebak = admin dan QR
	// semua meja bisa dipalsukan. Server menolak start sampai diisi
	// teks acak minimal 32 karakter di .env / environment.
	jwtSecret := strings.TrimSpace(os.Getenv("JWT_SECRET"))
	if !strongSecret(jwtSecret) {
		logger.Error("JWT_SECRET kosong/lemah: isi teks acak minimal 32 karakter di .env lalu start ulang")
		os.Exit(1)
	}
	tableSecret := strings.TrimSpace(os.Getenv("TABLE_QR_SECRET"))
	if tableSecret != "" && !strongSecret(tableSecret) {
		logger.Error("TABLE_QR_SECRET lemah: isi teks acak minimal 32 karakter, atau kosongkan untuk memakai JWT_SECRET")
		os.Exit(1)
	}
	if tableSecret == "" {
		tableSecret = jwtSecret
	}

	dbPath := getEnv("DATABASE_PATH", "salira.db")
	conn, err := db.Open(dbPath)
	if err != nil {
		logger.Error("gagal membuka database", "path", dbPath, "error", err)
		os.Exit(1)
	}
	defer conn.Close()

	if err := db.Migrate(conn, schemaSQL); err != nil {
		logger.Error("gagal migrasi database", "error", err)
		os.Exit(1)
	}
	if err := db.EnsureUsersActiveColumn(conn, usersActiveSQL); err != nil {
		logger.Error("gagal migrasi kolom is_active", "error", err)
		os.Exit(1)
	}
	if err := db.EnsureTablesActiveColumn(conn, tablesActiveSQL); err != nil {
		logger.Error("gagal migrasi kolom is_active meja", "error", err)
		os.Exit(1)
	}
	if err := db.EnsureTablesFinishedColumn(conn, tablesFinishedSQL); err != nil {
		logger.Error("gagal migrasi kolom finished meja", "error", err)
		os.Exit(1)
	}
	if err := db.Migrate(conn, shopSQL); err != nil {
		logger.Error("gagal migrasi toko", "error", err)
		os.Exit(1)
	}
	if err := db.Migrate(conn, tabehodaiSQL); err != nil {
		logger.Error("gagal migrasi tabehodai", "error", err)
		os.Exit(1)
	}
	if err := db.Migrate(conn, tabehodaiItemsSQL); err != nil {
		logger.Error("gagal migrasi item tabehodai", "error", err)
		os.Exit(1)
	}
	if err := db.EnsureTaxRateColumns(conn); err != nil {
		logger.Error("gagal migrasi dua tarif pajak", "error", err)
		os.Exit(1)
	}
	if err := db.EnsureIdempotencyColumns(conn); err != nil {
		logger.Error("gagal migrasi anti-dobel", "error", err)
		os.Exit(1)
	}
	if err := db.EnsureBillEditSchema(conn, editTagihanSQL); err != nil {
		logger.Error("gagal migrasi edit tagihan", "error", err)
		os.Exit(1)
	}
	if err := db.Seed(conn); err != nil {
		logger.Error("gagal seed database", "error", err)
		os.Exit(1)
	}

	if err := db.SeedShop(conn); err != nil {
		logger.Error("gagal seed produk toko", "error", err)
		os.Exit(1)
	}

	if err := db.EnsurePromoCancelHistorySchema(conn, promoBatalEditHistorySQL); err != nil {
		logger.Error("gagal migrasi promo/batal/edit history", "error", err)
		os.Exit(1)
	}
	if err := db.EnsureBillFoodDeleteSchema(conn); err != nil {
		logger.Error("gagal migrasi detail tagihan makanan/hapus", "error", err)
		os.Exit(1)
	}
	if err := db.EnsureCompanyReceiptSchema(conn, strukPerusahaanSQL); err != nil {
		logger.Error("gagal migrasi struk perusahaan", "error", err)
		os.Exit(1)
	}
	if err := db.EnsureOneBillCodeSchema(conn); err != nil {
		logger.Error("gagal migrasi satu kode per kunjungan meja", "error", err)
		os.Exit(1)
	}

	srv := &handlers.Server{
		DB:        conn,
		Broker:    sse.NewBroker(),
		JWTSecret: jwtSecret,
		// Kode QR meja ditandatangani dengan secret terpisah kalau diisi,
		// kalau tidak, pakai JWT_SECRET. Mengganti secret ini membuat
		// semua QR meja lama tidak berlaku dan harus dicetak ulang.
		TableLinkSecret: tableSecret,
		CustomerBaseURL: getEnv("CUSTOMER_BASE_URL", getEnv("PUBLIC_BASE_URL", "http://localhost:5173")),
		// Foto menu hasil upload disimpan di folder ini (tidak masuk Git).
		UploadDir: getEnv("UPLOAD_DIR", "uploads"),
	}
	if err := os.MkdirAll(srv.UploadDir, 0o755); err != nil {
		logger.Error("gagal menyiapkan folder upload", "error", err)
		os.Exit(1)
	}

	mux := http.NewServeMux()
	registerRoutes(mux, srv)

	port := getEnv("PORT", "8080")
	addr := ":" + port
	logger.Info("Salira backend jalan", "addr", addr, "db", dbPath)
	if err := http.ListenAndServe(addr, corsMiddleware(loggingMiddleware(mux))); err != nil {
		logger.Error("server berhenti", "error", err)
		os.Exit(1)
	}
}

// registerRoutes mendaftarkan semua endpoint. Pola "GET /api/..." adalah
// routing bawaan Go 1.22+: method + path dalam satu pola.
func registerRoutes(mux *http.ServeMux, srv *handlers.Server) {
	staff := func(h http.HandlerFunc) http.HandlerFunc {
		return srv.RequireAuth([]string{"admin", "kasir"}, h)
	}
	adminOnly := func(h http.HandlerFunc) http.HandlerFunc {
		return srv.RequireAuth([]string{"admin"}, h)
	}

	// Publik: pelanggan tidak perlu login untuk lihat menu & pesan.
	mux.HandleFunc("GET /api/health", srv.Health)
	mux.HandleFunc("POST /api/auth/login", srv.Login)
	mux.HandleFunc("GET /api/tables", srv.ListTables)
	mux.HandleFunc("GET /api/admin/tables", adminOnly(srv.ListAdminTables))
	mux.HandleFunc("GET /api/tables/verify", srv.VerifyTable)
	mux.HandleFunc("GET /api/tables/{id}/qr", adminOnly(srv.TableQR))
	mux.HandleFunc("GET /api/tables/{id}/orders", srv.ListTableOrders)
	mux.HandleFunc("GET /api/categories", srv.ListCategories)
	mux.HandleFunc("POST /api/categories", adminOnly(srv.CreateCategory))
	mux.HandleFunc("DELETE /api/categories/{id}", adminOnly(srv.DeleteCategory))
	mux.HandleFunc("GET /api/menu", srv.ListMenu)
	mux.HandleFunc("POST /api/orders", srv.CreateOrder)
	mux.HandleFunc("POST /api/orders/{id}/customer-cancel", srv.CustomerCancelOrder)

	// Staf (admin + kasir): dapur, kasir, pengaturan.
	mux.HandleFunc("GET /api/me", staff(srv.Me))
	mux.HandleFunc("POST /api/auth/refresh", staff(srv.Refresh))
	mux.HandleFunc("GET /api/orders", staff(srv.ListOrders))
	mux.HandleFunc("GET /api/orders/{id}", staff(srv.GetOrder))
	mux.HandleFunc("PATCH /api/orders/{id}/status", staff(srv.UpdateOrderStatus))
	mux.HandleFunc("POST /api/orders/{id}/cancel", staff(srv.CancelOrder))
	mux.HandleFunc("GET /api/bills", staff(srv.ListBills))
	mux.HandleFunc("GET /api/bills/{bill_code}", staff(srv.GetBillByCode))
	mux.HandleFunc("GET /api/tables/{id}/bill", staff(srv.GetTableBill))
	mux.HandleFunc("POST /api/bills/{bill_code}/pay", staff(srv.PayByBillCode))
	mux.HandleFunc("POST /api/orders/{id}/pay", staff(srv.PayByOrder))
	// Edit Tagihan kasir/admin (tanpa PIN): tukar item menu, tambah/
	// hapus barang toko ke tagihan meja aktif. Route meja dan route
	// bill_code sama-sama staf; audit + anti-dobel di backend.
	mux.HandleFunc("POST /api/tables/{id}/bill/corrections", staff(srv.ReplaceBillItemByTable))
	mux.HandleFunc("POST /api/bills/{bill_code}/corrections", staff(srv.ReplaceBillItemByCode))
	mux.HandleFunc("POST /api/tables/{id}/bill/shop-items", staff(srv.AddBillShopItemByTable))
	mux.HandleFunc("POST /api/bills/{bill_code}/shop-items", staff(srv.AddBillShopItemByCode))
	mux.HandleFunc("POST /api/orders/{id}/items/{item_id}/correct", staff(srv.CorrectOrderItem))
	mux.HandleFunc("POST /api/orders/{id}/items/{item_id}/delete", staff(srv.DeleteOrderItem))
	mux.HandleFunc("POST /api/tables/{id}/bill/menu-items", staff(srv.AddBillFoodByTable))
	mux.HandleFunc("DELETE /api/tables/{id}/bill/shop-items/{item_id}", staff(srv.RemoveBillShopItemByTable))
	mux.HandleFunc("POST /api/tables/{id}/bill/shop-items/{item_id}/remove", staff(srv.RemoveBillShopItemByTable))
	mux.HandleFunc("POST /api/bills/{bill_code}/shop-items/{item_id}/remove", staff(srv.RemoveBillShopItemByCode))
	mux.HandleFunc("GET /api/history", staff(srv.History))
	mux.HandleFunc("GET /api/history/{id}/detail", staff(srv.HistoryDetail))
	mux.HandleFunc("POST /api/history/{id}/company-receipt", staff(srv.RecordCompanyReceipt))
	mux.HandleFunc("POST /api/tables/{id}/bill/cancel", staff(srv.CancelBillByTable))
	mux.HandleFunc("POST /api/bills/{bill_code}/cancel", staff(srv.CancelBillByCode))
	mux.HandleFunc("POST /api/history/{id}/correct", adminOnly(srv.CorrectHistory))
	mux.HandleFunc("DELETE /api/history/{id}", adminOnly(srv.DeleteHistoryItem))
	mux.HandleFunc("DELETE /api/history", adminOnly(srv.DeleteHistoryRange))
	mux.HandleFunc("POST /api/uploads", adminOnly(srv.UploadPhoto))
	mux.HandleFunc("GET /uploads/{filename}", srv.ServeUpload)
	mux.HandleFunc("GET /api/settings", staff(srv.GetSettings))
	mux.HandleFunc("GET /api/public-settings", srv.GetPublicSettings)
	mux.HandleFunc("PUT /api/settings/maintenance", staff(srv.UpdateMaintenance))
	mux.HandleFunc("PUT /api/settings", adminOnly(srv.UpdateSettings))
	// Pengaturan printer & laci boleh diubah admin dan kasir (lihat
	// UpdatePrinterSettings): routing dan Tax tetap admin saja di atas.
	mux.HandleFunc("PUT /api/settings/printer", staff(srv.UpdatePrinterSettings))
	mux.HandleFunc("GET /api/events", staff(srv.Events))

	// Supermarket kecil: katalog terpisah dari menu restoran.
	mux.HandleFunc("GET /api/shop/categories", staff(srv.ListShopCategories))
	mux.HandleFunc("POST /api/shop/categories", adminOnly(srv.CreateShopCategory))
	mux.HandleFunc("GET /api/shop/products", staff(srv.ListShopProducts))
	mux.HandleFunc("POST /api/shop/products", adminOnly(srv.CreateShopProduct))
	mux.HandleFunc("PUT /api/shop/products/{id}", adminOnly(srv.UpdateShopProduct))
	mux.HandleFunc("DELETE /api/shop/products/{id}", adminOnly(srv.DeleteShopProduct))
	mux.HandleFunc("POST /api/shop/sales", staff(srv.CreateShopSale))
	mux.HandleFunc("POST /api/shop/quick-product", staff(srv.QuickCreateShopProduct))
	mux.HandleFunc("POST /api/tabehodai", staff(srv.CreateTabehodai))
	mux.HandleFunc("GET /api/tabehodai/active", staff(srv.ListActiveTabehodai))

	// Pesanan manual dari buku: kasir dan admin (pemilik, 17 Des).
	mux.HandleFunc("POST /api/orders/manual", staff(srv.CreateManualOrder))

	// Admin saja: kelola meja, menu, pengaturan, dan user.
	mux.HandleFunc("POST /api/tables", adminOnly(srv.CreateTable))
	mux.HandleFunc("POST /api/tables/{id}/finish", srv.FinishTable)
	mux.HandleFunc("POST /api/tables/{id}/unlock", staff(srv.UnlockTable))
	mux.HandleFunc("PATCH /api/tables/{id}", adminOnly(srv.UpdateTable))
	mux.HandleFunc("DELETE /api/tables/{id}", adminOnly(srv.DeleteTable))
	mux.HandleFunc("POST /api/menu", adminOnly(srv.CreateMenu))
	// Pasang varian Nasi (Biasa +0 / Uduk +100) massal ke menu kandidat.
	mux.HandleFunc("POST /api/menu/rice-variant", adminOnly(srv.InstallRiceVariant))
	mux.HandleFunc("PUT /api/menu/{id}", adminOnly(srv.UpdateMenu))
	mux.HandleFunc("DELETE /api/menu/{id}", adminOnly(srv.DeleteMenu))
	mux.HandleFunc("PATCH /api/menu/{id}/stock", staff(srv.UpdateStock))
	mux.HandleFunc("GET /api/users", adminOnly(srv.ListUsers))
	mux.HandleFunc("POST /api/users", adminOnly(srv.CreateUser))
	mux.HandleFunc("PATCH /api/users/{id}", adminOnly(srv.UpdateUser))
	mux.HandleFunc("PATCH /api/users/{id}/password", adminOnly(srv.ResetUserPassword))

	// Staf: ganti password sendiri (password lama harus benar).
	mux.HandleFunc("POST /api/auth/change-password", staff(srv.ChangeOwnPassword))
}

// corsMiddleware mengizinkan frontend React (port lain) memanggil API ini.
// Untuk demo, semua origin diizinkan. Kalau nanti online, batasi ke domain resto.
func corsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// loggingMiddleware mencatat setiap request secara ringkas.
func loggingMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r)
		slog.Info("request", "method", r.Method, "path", r.URL.Path)
	})
}

// getEnv membaca environment variable, atau default kalau kosong.
func getEnv(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

// loadEnvFile membaca file .env sederhana (KEY=value, tanpa library tambahan).
// Baris kosong dan baris # komentar dilewati. Variabel yang sudah ada di
// environment tidak ditimpa.
func loadEnvFile(path string) {
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return // .env opsional
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(strings.Trim(value, `"'`))
		if _, exists := os.LookupEnv(key); !exists {
			_ = os.Setenv(key, value)
		}
	}
}

// strongSecret: minimal 32 karakter dan bukan nilai contoh/default
// yang tertulis di repo. Panjang saja tidak membuktikan acak, tapi
// menutup jalur fail-open secret kosong/default.
func strongSecret(s string) bool {
	if len(s) < 32 {
		return false
	}
	lower := strings.ToLower(s)
	for _, bad := range []string{"ganti-secret", "ganti-dengan", "secret-ini", "contoh", "example", "password", "123456"} {
		if strings.Contains(lower, bad) {
			return false
		}
	}
	return true
}
