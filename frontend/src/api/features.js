// SAKLAR Tambah Makanan kasir -> dapur. Default OFF (31 Des 2026):
// tambahan lewat kasir tidak tampil di dapur, tidak bunyi, tidak print,
// karena pelanggan biasanya sudah mau bayar/pulang. Item tetap masuk
// tagihan. Mau ON lagi: ubah false -> true di sini DAN
// tambahMakananKeDapur di backend/internal/handlers/bill_food_delete.go,
// lalu deploy frontend+backend.
export const TAMBAH_MAKANAN_KE_DAPUR = false

// Contoh catatan popup menu: minuman jangan dicontohkan "tidak pakai
// bawang". Deteksi dari nama kategori dulu; nama menu jadi cadangan
// karena ada minuman yang kategorinya masih salah di data (mis. Fanta
// dan Teh Ocha sempat masuk Makanan Utama).
const DRINK_NAME = /\b(es|teh|kopi|cola|coca|fanta|sprite|soda|jus|juice|ginger|tamarind|bireley|ocha|matcha|latte|cappuccino|americano|kelapa muda|air mineral)\b/i

export function notePlaceholder(menu) {
  const category = String(menu?.category || menu?.category_name || '')
  const isDrink = /minuman|drink|beverage/i.test(category) || DRINK_NAME.test(String(menu?.name || ''))
  return isDrink
    ? 'Contoh: sedikit gula'
    : 'Contoh: tidak pakai bawang / tidak pedas'
}
