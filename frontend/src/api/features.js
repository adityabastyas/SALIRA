// SAKLAR Tambah Makanan kasir -> dapur. Default OFF (31 Des 2026):
// tambahan lewat kasir tidak tampil di dapur, tidak bunyi, tidak print,
// karena pelanggan biasanya sudah mau bayar/pulang. Item tetap masuk
// tagihan. Mau ON lagi: ubah false -> true di sini DAN
// tambahMakananKeDapur di backend/internal/handlers/bill_food_delete.go,
// lalu deploy frontend+backend.
export const TAMBAH_MAKANAN_KE_DAPUR = false
