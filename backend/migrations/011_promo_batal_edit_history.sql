-- Migrasi 011: promo paket produk toko, Batalkan Tagihan, dan
-- koreksi History tercatat (admin). Kolom tambahan pada tabel lama
-- ditambah lewat EnsurePromoCancelHistorySchema di internal/db/db.go
-- (ALTER hanya kalau belum ada):
--   shop_products.promo_enabled/promo_qty/promo_price
--   snapshot promo di bill_shop_items/shop_sale_items/tabehodai_items
--   promo_discount di payments/shop_sales/tabehodai_sales
-- Tabel audit baru di bawah CREATE TABLE IF NOT EXISTS, aman
-- dijalankan berulang di database live maupun baru.
-- Uang integer yen. Promo hanya produk yang sama, tidak campur:
-- discount = floor(qty / promo_qty) * (promo_qty*harga - promo_price).

CREATE TABLE IF NOT EXISTS bill_cancellations (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    table_id INTEGER NOT NULL REFERENCES tables(id),
    table_number INTEGER NOT NULL DEFAULT 0,
    bill_session_id TEXT NOT NULL DEFAULT '',
    bill_code TEXT NOT NULL DEFAULT '',
    actor_id INTEGER REFERENCES users(id),
    actor_username TEXT NOT NULL DEFAULT '',
    reason TEXT NOT NULL,
    subtotal INTEGER NOT NULL DEFAULT 0,
    promo_discount INTEGER NOT NULL DEFAULT 0,
    tax_amount INTEGER NOT NULL DEFAULT 0,
    total INTEGER NOT NULL DEFAULT 0,
    snapshot_json TEXT NOT NULL DEFAULT '{}',
    idempotency_key TEXT,
    idempotency_hash TEXT NOT NULL DEFAULT '',
    response_json TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS history_corrections (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    history_id INTEGER NOT NULL,
    source TEXT NOT NULL,
    source_id INTEGER NOT NULL,
    actor_id INTEGER REFERENCES users(id),
    actor_username TEXT NOT NULL DEFAULT '',
    reason TEXT NOT NULL,
    before_json TEXT NOT NULL DEFAULT '{}',
    after_json TEXT NOT NULL DEFAULT '{}',
    before_total INTEGER NOT NULL DEFAULT 0,
    after_total INTEGER NOT NULL DEFAULT 0,
    delta_total INTEGER NOT NULL DEFAULT 0,
    idempotency_key TEXT,
    idempotency_hash TEXT NOT NULL DEFAULT '',
    response_json TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_bill_cancellations_table ON bill_cancellations(table_id, created_at);
CREATE UNIQUE INDEX IF NOT EXISTS idx_bill_cancellations_idem ON bill_cancellations(idempotency_key) WHERE idempotency_key IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_history_corrections_history ON history_corrections(history_id, id);
CREATE UNIQUE INDEX IF NOT EXISTS idx_history_corrections_idem ON history_corrections(idempotency_key) WHERE idempotency_key IS NOT NULL;
