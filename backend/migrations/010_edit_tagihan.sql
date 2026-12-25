-- Migrasi 010: Edit Tagihan kasir/admin (tanpa PIN).
-- Kolom tambahan pada tabel lama ditambah lewat EnsureBillEditSchema
-- di internal/db/db.go (ALTER hanya kalau belum ada, pola migrasi 009):
--   order_items.line_status   TEXT DEFAULT 'active' (active|voided)
--   tables.bill_session_id    TEXT (sesi tagihan meja yang sedang aktif)
--   payments.idempotency_key  TEXT + idempotency_hash TEXT DEFAULT ''
--   payments.tax_enabled      INTEGER DEFAULT 1
--   orders.payment_id         INTEGER REFERENCES payments(id)
--                             (order lunas menunjuk payment-nya, supaya
--                             HistoryDetail tidak mencampur dua
--                             pembayaran meja sama di detik yang sama)
-- Tabel baru di bawah ini CREATE TABLE IF NOT EXISTS, jadi file ini
-- aman dijalankan berulang kali di database live maupun baru.
-- Uang selalu integer yen. Item lama yang ditukar TIDAK dihapus:
-- line_status menjadi 'voided' dan auditnya ada di bill_corrections.
-- Barang toko yang ditambah ke tagihan meja ada di bill_shop_items;
-- stok toko baru berkurang atomik saat pembayaran (PayBill), bukan
-- saat barang ditambah. Hapus sebelum bayar: status 'removed'.

CREATE TABLE IF NOT EXISTS bill_shop_items (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    table_id INTEGER NOT NULL REFERENCES tables(id),
    bill_session_id TEXT NOT NULL,
    product_id INTEGER NOT NULL REFERENCES shop_products(id),
    name_snapshot TEXT NOT NULL,
    price_snapshot INTEGER NOT NULL,
    qty INTEGER NOT NULL CHECK (qty > 0),
    subtotal INTEGER NOT NULL,
    tax_rate_type TEXT NOT NULL DEFAULT 'reduced',
    tax_percent_snapshot INTEGER NOT NULL DEFAULT 0,
    tax_enabled INTEGER NOT NULL DEFAULT 1,
    tax_included INTEGER NOT NULL DEFAULT 0,
    status TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'removed', 'paid')),
    added_by INTEGER REFERENCES users(id),
    removed_by INTEGER REFERENCES users(id),
    removed_at TEXT,
    remove_reason TEXT NOT NULL DEFAULT '',
    payment_id INTEGER REFERENCES payments(id) ON DELETE SET NULL,
    paid_at TEXT,
    created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS bill_corrections (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    table_id INTEGER NOT NULL REFERENCES tables(id),
    bill_session_id TEXT NOT NULL,
    order_id INTEGER REFERENCES orders(id),
    payment_id INTEGER REFERENCES payments(id) ON DELETE SET NULL,
    action TEXT NOT NULL CHECK (action IN ('replace_item', 'add_shop_item', 'remove_shop_item')),
    actor_id INTEGER REFERENCES users(id),
    actor_username TEXT NOT NULL DEFAULT '',
    reason TEXT NOT NULL DEFAULT '',
    old_order_item_id INTEGER REFERENCES order_items(id),
    new_order_item_id INTEGER REFERENCES order_items(id),
    bill_shop_item_id INTEGER REFERENCES bill_shop_items(id),
    product_id INTEGER REFERENCES shop_products(id),
    old_name TEXT NOT NULL DEFAULT '',
    old_qty INTEGER NOT NULL DEFAULT 0,
    old_price INTEGER NOT NULL DEFAULT 0,
    old_subtotal INTEGER NOT NULL DEFAULT 0,
    new_name TEXT NOT NULL DEFAULT '',
    new_qty INTEGER NOT NULL DEFAULT 0,
    new_price INTEGER NOT NULL DEFAULT 0,
    new_subtotal INTEGER NOT NULL DEFAULT 0,
    delta_subtotal INTEGER NOT NULL DEFAULT 0,
    delta_total INTEGER NOT NULL DEFAULT 0,
    before_subtotal INTEGER NOT NULL DEFAULT 0,
    before_tax_amount INTEGER NOT NULL DEFAULT 0,
    before_total INTEGER NOT NULL DEFAULT 0,
    after_subtotal INTEGER NOT NULL DEFAULT 0,
    after_tax_amount INTEGER NOT NULL DEFAULT 0,
    after_total INTEGER NOT NULL DEFAULT 0,
    idempotency_key TEXT,
    idempotency_hash TEXT NOT NULL DEFAULT '',
    response_json TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_bill_shop_items_table_status ON bill_shop_items(table_id, status);
CREATE INDEX IF NOT EXISTS idx_bill_shop_items_session ON bill_shop_items(bill_session_id);
CREATE INDEX IF NOT EXISTS idx_bill_shop_items_payment ON bill_shop_items(payment_id);
CREATE INDEX IF NOT EXISTS idx_bill_corrections_session ON bill_corrections(bill_session_id);
CREATE INDEX IF NOT EXISTS idx_bill_corrections_payment ON bill_corrections(payment_id);
CREATE UNIQUE INDEX IF NOT EXISTS idx_bill_corrections_idem ON bill_corrections(idempotency_key) WHERE idempotency_key IS NOT NULL;
