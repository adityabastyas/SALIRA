-- Skema Salira Stage 2.
-- Uang selalu integer Rupiah, TIDAK ada float. Harga 22000 berarti Rp22.000.
-- stock: -1 = tidak dilacak / tidak terbatas, 0 = habis, >0 = sisa porsi.
-- status pesanan: baru -> dimasak -> siap -> lunas, atau batal (hanya selagi baru).
-- status meja: kosong / terisi.

CREATE TABLE IF NOT EXISTS users (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    username TEXT NOT NULL UNIQUE,
    password_hash TEXT NOT NULL,
    role TEXT NOT NULL CHECK (role IN ('admin', 'kasir')),
    is_active INTEGER NOT NULL DEFAULT 1,
    created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS tables (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    number INTEGER NOT NULL UNIQUE,
    name TEXT NOT NULL,
    qr_code TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'kosong' CHECK (status IN ('kosong', 'terisi')),
    is_active INTEGER NOT NULL DEFAULT 1,
    finished INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS categories (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    name TEXT NOT NULL UNIQUE,
    sort_order INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS menu_items (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    category_id INTEGER NOT NULL REFERENCES categories(id),
    name TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    price INTEGER NOT NULL CHECK (price >= 0),
    image_url TEXT NOT NULL DEFAULT '',
    stock INTEGER NOT NULL DEFAULT -1,
    is_active INTEGER NOT NULL DEFAULT 1,
    created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS variants (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    menu_id INTEGER NOT NULL REFERENCES menu_items(id),
    name TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS variant_options (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    variant_id INTEGER NOT NULL REFERENCES variants(id),
    name TEXT NOT NULL,
    price_delta INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS orders (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    bill_code TEXT NOT NULL,
    table_id INTEGER NOT NULL REFERENCES tables(id),
    source TEXT NOT NULL DEFAULT 'customer' CHECK (source IN ('customer', 'kasir_manual')),
    status TEXT NOT NULL DEFAULT 'baru' CHECK (status IN ('baru', 'dimasak', 'siap', 'lunas', 'batal')),
    subtotal INTEGER NOT NULL DEFAULT 0,
    tax_percent INTEGER NOT NULL DEFAULT 10,
    tax_enabled INTEGER NOT NULL DEFAULT 1,
    tax_amount INTEGER NOT NULL DEFAULT 0,
    total INTEGER NOT NULL DEFAULT 0,
    note TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    paid_at TEXT
);

CREATE TABLE IF NOT EXISTS order_items (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    order_id INTEGER NOT NULL REFERENCES orders(id),
    menu_id INTEGER NOT NULL REFERENCES menu_items(id),
    name_snapshot TEXT NOT NULL,
    price_snapshot INTEGER NOT NULL,
    qty INTEGER NOT NULL CHECK (qty > 0),
    variants_json TEXT NOT NULL DEFAULT '[]',
    note TEXT NOT NULL DEFAULT '',
    subtotal INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS payments (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    order_id INTEGER NOT NULL REFERENCES orders(id),
    method TEXT NOT NULL DEFAULT 'tunai',
    subtotal INTEGER NOT NULL DEFAULT 0,
    tax_amount INTEGER NOT NULL DEFAULT 0,
    total INTEGER NOT NULL DEFAULT 0,
    amount_paid INTEGER NOT NULL,
    change_amount INTEGER NOT NULL,
    cashier_id INTEGER REFERENCES users(id),
    tax_percent_used INTEGER NOT NULL DEFAULT 10,
    tax_note TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS settings (
    key TEXT PRIMARY KEY,
    value TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_orders_table_status ON orders(table_id, status);
CREATE INDEX IF NOT EXISTS idx_orders_bill_code ON orders(bill_code);
CREATE INDEX IF NOT EXISTS idx_payments_created ON payments(created_at);
