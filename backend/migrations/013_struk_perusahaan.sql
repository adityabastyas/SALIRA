-- Cetak Struk Perusahaan (2026-12-27): audit setiap cetak ulang
-- struk dengan nama perusahaan penerima (<nama> 御中) dan
-- 但し、飲食代として. Tabel ini hanya mencatat siapa mencetak
-- untuk perusahaan apa dan kapan. Pembayaran, total, pajak, dan
-- stok TIDAK diubah oleh pencatatan ini.
CREATE TABLE IF NOT EXISTS company_receipt_prints (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    history_id INTEGER NOT NULL,
    source TEXT NOT NULL CHECK (source IN ('restoran', 'toko', 'tabehodai')),
    source_id INTEGER NOT NULL,
    bill_code TEXT NOT NULL DEFAULT '',
    company_name TEXT NOT NULL,
    actor_id INTEGER REFERENCES users(id),
    actor_username TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_company_receipt_history
    ON company_receipt_prints(history_id, id);
