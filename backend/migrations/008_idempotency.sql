ALTER TABLE shop_sales ADD COLUMN idempotency_key TEXT;
CREATE UNIQUE INDEX IF NOT EXISTS idx_shop_sales_idem ON shop_sales(idempotency_key) WHERE idempotency_key IS NOT NULL;
ALTER TABLE tabehodai_sales ADD COLUMN idempotency_key TEXT;
CREATE UNIQUE INDEX IF NOT EXISTS idx_tabehodai_idem ON tabehodai_sales(idempotency_key) WHERE idempotency_key IS NOT NULL;
ALTER TABLE orders ADD COLUMN idempotency_key TEXT;
CREATE UNIQUE INDEX IF NOT EXISTS idx_orders_idem ON orders(idempotency_key) WHERE idempotency_key IS NOT NULL;
