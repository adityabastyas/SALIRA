// Satu tempat untuk semua panggilan API backend Salira.
// Pelanggan tidak login, jadi tidak ada token di fungsi publik di atas.
// Fungsi staf di bawah memakai token JWT dari login (POST /api/auth/login):
// backend hanya punya role admin dan kasir, jadi layar dapur/kasir/admin
// login dengan salah satu akun itu. Token berlaku 30 hari dan diperpanjang otomatis (sesi geser) (lihat
// internal/auth/auth.go) dan disimpan di localStorage supaya layar dapur
// tetap login kalau halaman di-refresh. Tombol Keluar menghapusnya.

// Alamat backend dibaca dari .env frontend (VITE_API_BASE_URL).
// Kalau .env tidak ada, pakai default http://localhost:8080.
export const API_BASE_URL =
  import.meta.env.VITE_API_BASE_URL || 'http://localhost:8080'

export class ApiError extends Error {
  constructor(message, status, data = null) {
    super(message)
    this.name = 'ApiError'
    this.status = status
    // Isi jawaban error backend apa adanya, mis. {total, shortfall}
    // saat pembayaran kurang. Kasir memakainya untuk menampilkan
    // kekurangan uang tanpa menebak-nebak dari pesan teks.
    this.data = data
  }
}

async function request(path, options = {}) {
  let response
  try {
    response = await fetch(`${API_BASE_URL}${path}`, {
      ...options,
      headers: { 'Content-Type': 'application/json', ...(options.headers || {}) },
    })
  } catch {
    // Backend belum jalan / alamat salah: beri pesan yang bisa ditindaklanjuti.
    throw new ApiError(
      'Tidak bisa terhubung ke backend. Pastikan backend jalan di ' +
        `${API_BASE_URL} (go run . di folder backend), lalu muat ulang halaman ini.`,
      0,
    )
  }

  const data = await response.json().catch(() => null)
  if (!response.ok) {
    // Backend selalu menjawab {error: "..."} kalau gagal (lihat handlers/helpers.go).
    throw new ApiError(
      data?.error || `Backend menjawab HTTP ${response.status}`,
      response.status,
      data,
    )
  }
  return data
}

// Daftar meja. Default hanya meja aktif (publik). all=true menampilkan
// juga meja yang dinonaktifkan dan hanya untuk staf yang login
// (backend menolak ?all=1 tanpa token), jadi memakai staffRequest.
export function getTables(all = false) {
  return all ? staffRequest('/api/tables?all=1') : request('/api/tables')
}
export function getAdminTables() {
  return staffRequest('/api/admin/tables')
}

export function getCategories() {
  return request('/api/categories')
}

export function getMenu() {
  return request('/api/menu')
}

// Memeriksa link QR meja: nomor meja + kode rahasianya harus cocok.
// Backend menjawab 404 kalau link diubah-ubah atau mejanya nonaktif.
export function verifyTable(number, key) {
  return request(`/api/tables/verify?table=${number}&key=${encodeURIComponent(key || '')}`)
}

// Status pesanan satu meja untuk HP pelanggan (publik, tanpa login).
// Dipakai polling ringan tiap 20 detik supaya HP tahu kalau dapur
// membatalkan pesanan: key QR yang sama dengan link meja harus cocok,
// kalau tidak backend menjawab 404. Jawabannya termasuk pesanan "batal".
export function getTableOrders(tableId, tableKey) {
  return request(
    `/api/tables/${tableId}/orders?key=${encodeURIComponent(tableKey || '')}`,
  )
}

// Selesai & Bayar di Kasir (publik, dengan table_key): mengunci meja di
// server supaya pesanan baru ditolak sampai kasir melunasi atau membuka
// kunci. Tanpa panggilan ini, link lama di HP masih bisa dipakai pesan.
export function finishTable(tableId, tableKey) {
  return request(`/api/tables/${tableId}/finish`, {
    method: 'POST',
    body: JSON.stringify({ table_key: tableKey }),
  })
}

// Buat pesanan pelanggan (POST /api/orders, publik, tanpa login).
// items: [{ menu_id, qty, note, variant_option_ids }]
// tableKey adalah kode rahasia dari QR meja; backend menolak pesanan
// kalau kodenya tidak cocok untuk meja itu. tableNumber (nomor meja
// yang ditampilkan ke pelanggan) juga wajib: backend menolak kalau
// nomor itu tidak sama dengan nomor meja dari tableId (guard anti
// salah meja).
export function newIdemKey() { return (crypto.randomUUID ? crypto.randomUUID() : Date.now() + '-' + Math.random()) }

// Kunci anti-dobel persisten per jenis transaksi di sessionStorage:
// dibuat sekali, dipakai ulang sesudah refresh/reload tab yang sama,
// dan hanya dibersihkan setelah transaksi sukses terkonfirmasi.
// Jadi respons yang hilang di jalan tidak membuat transaksi dobel
// saat kasir/pelanggan mengulang dari halaman yang sama.
const idemMemory = {}
export function persistentIdemKey(kind) {
  const storageKey = `salira:idem:${kind}`
  try {
    let key = sessionStorage.getItem(storageKey)
    if (!key) {
      key = newIdemKey()
      sessionStorage.setItem(storageKey, key)
    }
    return key
  } catch {
    if (!idemMemory[kind]) idemMemory[kind] = newIdemKey()
    return idemMemory[kind]
  }
}
export function clearIdemKey(kind) {
  delete idemMemory[kind]
  try { sessionStorage.removeItem(`salira:idem:${kind}`) } catch { /* abaikan */ }
}
export function createOrder({ tableId, tableNumber, tableKey, items, note = '', idemKey = '' }) {
  return request('/api/orders', {
    method: 'POST',
    body: JSON.stringify({ table_id: tableId, table_number: tableNumber, table_key: tableKey, items, note, idempotency_key: idemKey }),
  })
}

// Batal gratis pelanggan 60 detik sesudah kirim (table_key QR meja).
export function cancelCustomerOrder(orderId, tableKey) {
  return request(`/api/orders/${orderId}/customer-cancel`, {
    method: 'POST',
    body: JSON.stringify({ table_key: tableKey }),
  })
}

// Uang dalam yen, integer (backend tidak memakai float).
// Pemisah ribuan memakai titik, sesuai contoh yang disetujui: ¥1.000.
export function formatYen(amount) {
  return '¥' + Number(amount || 0).toLocaleString('id-ID')
}

// Promo paket produk toko, rumus sama persis backend (promo.go):
// tiap paket penuh harga paket, sisa harga satuan. Produk yang sama
// saja; pemanggil menghitung per produk, tidak mencampur produk lain.
export function calcPromo(qty, unitPrice, promoEnabled, promoQty, promoPrice) {
  const gross = qty * unitPrice
  if (!promoEnabled || promoQty < 2 || promoPrice <= 0 || promoPrice >= unitPrice * promoQty || qty < promoQty) {
    return { bundles: 0, discount: 0, gross, subtotal: gross }
  }
  const bundles = Math.floor(qty / promoQty)
  const subtotal = bundles * promoPrice + (qty - bundles * promoQty) * unitPrice
  return { bundles, discount: gross - subtotal, gross, subtotal }
}

export function promoForProduct(product, qty) {
  return calcPromo(qty, product?.price || 0, Boolean(product?.promo_enabled),
    product?.promo_qty || 0, product?.promo_price || 0)
}

// --- Auth & endpoint staf (dapur, kasir, admin) ---

const STAFF_AUTH_KEY = 'salira:staff:auth'

export function loadStaffAuth() {
  try {
    const parsed = JSON.parse(localStorage.getItem(STAFF_AUTH_KEY))
    if (parsed && parsed.token && parsed.user) return parsed
  } catch {
    // Data rusak: anggap belum login.
  }
  return null
}

export function saveStaffAuth(auth) {
  localStorage.setItem(STAFF_AUTH_KEY, JSON.stringify(auth))
}

export function clearStaffAuth() {
  localStorage.removeItem(STAFF_AUTH_KEY)
}

// Login staf. Mengembalikan {token, user} dan menyimpannya.
export async function loginStaff({ username, password }) {
  const data = await request('/api/auth/login', {
    method: 'POST',
    body: JSON.stringify({ username, password }),
  })
  const auth = { token: data.token, user: data.user }
  saveStaffAuth(auth)
  return auth
}

// Sesi geser: sekali sehari, token ditukar token baru 30 hari,
// jadi tablet yang dipakai tiap hari tidak pernah diminta login.
let refreshAttemptedAt = 0
async function refreshSessionIfNeeded() {
  const auth = loadStaffAuth()
  if (!auth) return
  const last = Number(localStorage.getItem('salira:staff:refreshed-at') || 0)
  if (Date.now() - last < 24 * 60 * 60 * 1000) return
  if (Date.now() - refreshAttemptedAt < 60 * 1000) return
  refreshAttemptedAt = Date.now()
  try {
    const data = await request('/api/auth/refresh', {
      method: 'POST',
      headers: { Authorization: `Bearer ${auth.token}` },
    })
    saveStaffAuth({ token: data.token, user: data.user })
    localStorage.setItem('salira:staff:refreshed-at', String(Date.now()))
  } catch {
    // Token habis/ditolak: biarkan panggilan berikutnya yang
    // memunculkan login lagi lewat 401.
  }
}

async function staffRequest(path, options = {}) {
  void refreshSessionIfNeeded()
  const auth = loadStaffAuth()
  if (!auth) {
    throw new ApiError('Login dulu: sesi staf belum ada.', 401)
  }
  return request(path, {
    ...options,
    headers: { Authorization: `Bearer ${auth.token}`, ...(options.headers || {}) },
  })
}

// Daftar pesanan aktif (baru/dimasak/siap) untuk staf.
// Penyaringan routing_mode dilakukan di frontend: dapur menyembunyikan
// order dengan routing_mode "kasir" dan yang sudah "siap" (lihat KitchenPage).
export function getOrders() {
  return staffRequest('/api/orders')
}

// Pengaturan saat ini: routing_mode, tax_enabled, tax_percent, tax_label.
export function getSettings() {
  return staffRequest('/api/settings')
}

// Ubah status pesanan. Transisi yang diizinkan backend:
// baru -> dimasak, baru -> siap, dimasak -> siap.
export function updateOrderStatus(id, status) {
  return staffRequest(`/api/orders/${id}/status`, {
    method: 'PATCH',
    body: JSON.stringify({ status }),
  })
}

// Batalkan pesanan, hanya selagi status masih "baru".
// Backend mengembalikan stok yang sudah dikurangi.
export function cancelOrder(id) {
  return staffRequest(`/api/orders/${id}/cancel`, { method: 'POST' })
}

// URL SSE untuk layar staf. EventSource di browser tidak bisa set header
// Authorization, jadi token dikirim lewat query ?token= (didukung backend
// di parseBearer). Event: order_created, order_status, order_paid,
// table_cleared.
export function staffEventsUrl() {
  const auth = loadStaffAuth()
  if (!auth) return null
  return `${API_BASE_URL}/api/events?token=${encodeURIComponent(auth.token)}`
}

// --- Endpoint kasir ---

// Daftar tagihan belum lunas, satu per meja. Tagihan dihitung backend
// dari semua order yang belum lunas di meja itu; Tax dihitung ulang dari
// pengaturan saat ini (lihat computeBill di handlers/bills.go), jadi
// total tagihan bisa berbeda dari jumlah total tiap order kalau
// pengaturan Tax berubah setelah order dibuat. Penyaringan routing_mode
// dilakukan frontend di CashierPage (sembunyikan tagihan yang semua
// order-nya hanya ke dapur).
export function getBills() {
  return staffRequest('/api/bills')
}

// Buka tagihan lewat kode di struk (mis. SLR-5-001). Ini yang dipakai
// scan barcode: scanner barcode biasanya mengetikkan kode + Enter.
export function getBillByCode(billCode) {
  return staffRequest(`/api/bills/${encodeURIComponent(billCode)}`)
}

// Buka tagihan lewat nomor meja (id database meja), untuk bayar manual
// kalau kertas struknya hilang.
export function getTableBill(tableId) {
  return staffRequest(`/api/tables/${tableId}/bill`)
}

// Bayar seluruh tagihan satu meja sekaligus, lewat kode tagihannya.
// payload: {amount_paid, method: 'tunai', tax_percent?, tax_enabled?,
// tax_note?}. tax_* hanya dikirim kalau kasir mengubah Tax untuk tagihan
// ini; kalau tidak dikirim, backend memakai pengaturan saat ini dan tidak
// mencatatnya sebagai override. Uang kurang ditolak backend dengan
// {error: "uang kurang", total, shortfall}.
export function payBillByCode(billCode, payload) {
  return staffRequest(`/api/bills/${encodeURIComponent(billCode)}/pay`, {
    method: 'POST',
    body: JSON.stringify(payload),
  })
}

// Edit Tagihan: koreksi satu item aktif pada pesanan yang belum lunas.
// Backend membatalkan baris lama (line_status "voided", tetap tampil di
// Kasir/History sebagai audit) dan membuat baris aktif pengganti, lalu
// mengembalikan tagihan terbaru lengkap (shop_items[] + corrections[]).
// reason wajib; idempotency_key membuat klik ulang / respons hilang
// tidak mengoreksi dua kali.
export function correctOrderItem(orderId, itemId, { newMenuId, qty, reason, idemKey = '' }) {
  return staffRequest(`/api/orders/${orderId}/items/${itemId}/correct`, {
    method: 'POST',
    body: JSON.stringify({
      new_menu_id: newMenuId,
      qty,
      reason,
      idempotency_key: idemKey,
    }),
  })
}

// Hapus item menu dari tagihan belum lunas: void + audit, bukan
// hard delete. reason wajib; anti-dobel idempotency_key.
export function deleteOrderItem(orderId, itemId, { reason, idemKey = '' }) {
  return staffRequest(`/api/orders/${orderId}/items/${itemId}/delete`, {
    method: 'POST',
    body: JSON.stringify({ reason, idempotency_key: idemKey }),
  })
}

// Tambah banyak makanan menu restoran sekaligus ke tagihan meja:
// masuk dapur sebagai order baru, pajak standar, audit per makanan.
export function addBillMenuItems(tableId, { items, idemKey = '' }) {
  return staffRequest(`/api/tables/${tableId}/bill/menu-items`, {
    method: 'POST',
    body: JSON.stringify({ items, idempotency_key: idemKey }),
  })
}

// Tambah banyak barang toko sekaligus ke tagihan meja yang belum
// lunas (dibayar sekali bersama pesanan meja, bukan transaksi toko
// terpisah). items: [{product_id, qty}, ...]. Backend memasukkan
// semuanya atomik dalam satu transaksi dan mengembalikan tagihan
// terbaru; barangnya muncul di bill.shop_items[].
export function addBillShopItems(tableId, { items, idemKey = '' }) {
  return staffRequest(`/api/tables/${tableId}/bill/shop-items`, {
    method: 'POST',
    body: JSON.stringify({
      items,
      idempotency_key: idemKey,
    }),
  })
}

// Bentuk lama satu barang, tetap disediakan untuk pemanggil lama.
export function addBillShopItem(tableId, { productId, qty, idemKey = '' }) {
  return addBillShopItems(tableId, {
    items: [{ product_id: productId, qty }],
    idemKey,
  })
}

// Hapus barang toko dari tagihan sebelum bayar. reason wajib (audit:
// siapa menghapus apa dan kenapa tercatat di corrections[]).
// Mengembalikan tagihan terbaru.
export function removeBillShopItem(tableId, shopItemId, { reason, idemKey = '' }) {
  return staffRequest(`/api/tables/${tableId}/bill/shop-items/${shopItemId}`, {
    method: 'DELETE',
    body: JSON.stringify({ reason, idempotency_key: idemKey }),
  })
}

// Batalkan seluruh tagihan meja yang belum lunas. reason wajib;
// backend menolak tagihan lunas dan mencatat audit + memberi tahu
// dapur lewat SSE. idempotency_key mencegah batal dobel.
export function cancelBill(tableId, { reason, idemKey = '', expectedTotal = null }) {
  const body = { reason, idempotency_key: idemKey }
  if (expectedTotal != null) body.expected_total = expectedTotal
  return staffRequest(`/api/tables/${tableId}/bill/cancel`, {
    method: 'POST',
    body: JSON.stringify(body),
  })
}

// History pembayaran. filter: {table, from, to, limit} — from/to tanggal
// YYYY-MM-DD. Backend membatasi 100 baris default, maks 500.
export function getHistory(filter = {}) {
  const params = new URLSearchParams()
  if (filter.table) params.set('table', String(filter.table))
  if (filter.from) params.set('from', filter.from)
  if (filter.to) params.set('to', filter.to)
  if (filter.limit) params.set('limit', String(filter.limit))
  const query = params.toString()
  return staffRequest(`/api/history${query ? `?${query}` : ''}`)
}

// --- Endpoint admin ---
// Semua fungsi di bawah ini admin saja di backend (adminOnly), kecuali
// ganti password sendiri yang boleh untuk semua staf yang login.
// Menu admin memakai ?all=1 supaya menu yang dinonaktifkan (soft delete)
// tetap terlihat dan bisa diaktifkan lagi.

// Daftar menu untuk admin, termasuk yang nonaktif.
export function getAdminMenu() {
  return staffRequest('/api/menu?all=1')
}

// Tambah meja baru. Backend memberi nama default "Meja N" kalau name
// kosong; nomor meja harus unik (backend menjawab 409 kalau sudah ada).
export function createTable({ number, name = '' }) {
  return staffRequest('/api/tables', {
    method: 'POST',
    body: JSON.stringify({ number, name }),
  })
}

// Ubah meja: edit nama dan/atau aktif/nonaktif. Nomor meja tidak bisa
// diubah (identitas QR dan kode tagihan). Menonaktifkan meja yang masih
// ada tagihan belum lunas ditolak backend dengan 409.
export function updateTable(id, patch) {
  return staffRequest(`/api/tables/${id}`, {
    method: 'PATCH',
    body: JSON.stringify(patch),
  })
}

// Buka kunci meja yang sudah Selesai (kasir/admin): meja bisa menerima
// pesanan lagi. Dipakai kalau pelanggan salah tekan Selesai.
export function unlockTable(id) {
  return staffRequest(`/api/tables/${id}/unlock`, { method: 'POST', body: '{}' })
}

// Hapus permanen meja — admin saja. Backend menolak (409) meja yang
// sudah pernah ada pesanan/history; meja seperti itu hanya bisa
// dinonaktifkan lewat updateTable.
export function deleteTable(id) {
  return staffRequest(`/api/tables/${id}`, { method: 'DELETE' })
}

// Upload foto menu — admin saja. Mengirim multipart/form-data (bukan
// JSON), jadi fetch ditulis sendiri di sini. Backend menjawab
// {image_url: "/uploads/<nama-acak>"}; file maksimal 2 MB, JPG/PNG/WebP.
export async function uploadMenuPhoto(file) {
  const auth = loadStaffAuth()
  if (!auth) throw new ApiError('Login dulu: sesi staf belum ada.', 401)
  const form = new FormData()
  form.append('file', file)
  let response
  try {
    response = await fetch(`${API_BASE_URL}/api/uploads`, {
      method: 'POST',
      headers: { Authorization: `Bearer ${auth.token}` },
      body: form,
    })
  } catch {
    throw new ApiError(
      `Tidak bisa terhubung ke backend. Pastikan backend jalan di ${API_BASE_URL}.`,
      0,
    )
  }
  const data = await response.json().catch(() => null)
  if (!response.ok) {
    throw new ApiError(data?.error || `Backend menjawab HTTP ${response.status}`, response.status, data)
  }
  return data
}

// Hapus SATU history pembayaran — admin saja. Pesanan tetap lunas.
export function deleteHistoryItem(paymentId) {
  return staffRequest(`/api/history/${paymentId}`, { method: 'DELETE' })
}

// Hapus history tepat baris yang dikonfirmasi admin (ids dari daftar
// yang tampil, maks 500). Backend menghapus tepat ID itu, tidak lebih.
export function deleteHistoryRange(ids = []) {
  return staffRequest('/api/history', {
    method: 'DELETE',
    body: JSON.stringify({ ids }),
  })
}

// Simpan pengaturan printer & laci saja. Boleh diubah admin DAN kasir;
// routing dan Tax tetap admin saja lewat updateSettings.
// patch: {printer_enabled?, printer_mode?, cashier_printer_*,
// kitchen_printer_*, drawer_enabled?}
export function updatePrinterSettings(patch) {
  return staffRequest('/api/settings/printer', {
    method: 'PUT',
    body: JSON.stringify(patch),
  })
}

// URL gambar QR PNG satu meja (endpoint publik, tanpa token).
export function tableQRUrl(tableId) {
  const auth = loadStaffAuth()
  return `${API_BASE_URL}/api/tables/${tableId}/qr${auth ? `?token=${encodeURIComponent(auth.token)}` : ''}`
}

// Tambah menu. variants: [{name, options:[{name, price_delta}]}].
// stock -1 berarti tidak dilacak, 0 berarti habis.
export function createCategory(name) {
  return staffRequest('/api/categories', { method: 'POST', body: JSON.stringify({ name }) })
}
export function deleteCategory(id) {
  return staffRequest(`/api/categories/${id}`, { method: 'DELETE' })
}
export function createMenu(menu) {
  return staffRequest('/api/menu', {
    method: 'POST',
    body: JSON.stringify(menu),
  })
}

// Ubah menu. Field yang dikirim saja yang diubah, kecuali variants:
// kalau variants dikirim (walau []), varian lama diganti semua.
export function updateMenu(id, patch) {
  return staffRequest(`/api/menu/${id}`, {
    method: 'PUT',
    body: JSON.stringify(patch),
  })
}

// Pasang varian Nasi (Nasi Biasa +¥0 default, Nasi Uduk +¥100) ke
// banyak menu sekaligus — admin saja. Backend yang menjaga keamanan:
// hanya menu aktif, menu bakso/mie/bubur/minuman dilewati, grup varian
// lain utuh, dan pemasangan ulang idempoten. Jawaban:
// {applied, created, updated, unchanged, skipped:[{menu_id,name,reason}]}.
export function installRiceVariant(menuIds) {
  return staffRequest('/api/menu/rice-variant', {
    method: 'POST',
    body: JSON.stringify({ menu_ids: menuIds }),
  })
}

// Nonaktifkan menu (soft delete backend: is_active=0, data pesanan
// lama tetap utuh). Aktifkan lagi lewat updateMenu dengan is_active: true.
export function deleteMenu(id) {
  return staffRequest(`/api/menu/${id}`, { method: 'DELETE' })
}

// Ubah stok satu menu. stock -1 tidak dilacak, 0 habis.
export function updateStock(id, stock) {
  return staffRequest(`/api/menu/${id}/stock`, {
    method: 'PATCH',
    body: JSON.stringify({ stock }),
  })
}

// Simpan pengaturan. Hanya field yang dikirim yang diubah:
// {routing_mode, tax_enabled, tax_percent, tax_label}.
export function updateSettings(patch) {
  return staffRequest('/api/settings', {
    method: 'PUT',
    body: JSON.stringify(patch),
  })
}

// --- Kelola user (admin saja) ---

// Daftar user. Jawaban tidak pernah membawa hash password.
export function getUsers() {
  return staffRequest('/api/users')
}

// Tambah user. password minimal 6 karakter, role admin/kasir.
export function createUser({ username, password, role }) {
  return staffRequest('/api/users', {
    method: 'POST',
    body: JSON.stringify({ username, password, role }),
  })
}

// Ubah role / status aktif user lain. Backend menolak perubahan pada
// akun sendiri dan pada admin aktif terakhir.
export function updateUser(id, patch) {
  return staffRequest(`/api/users/${id}`, {
    method: 'PATCH',
    body: JSON.stringify(patch),
  })
}

// Reset password user lain (tanpa password lama). Minimal 6 karakter.
export function resetUserPassword(id, password) {
  return staffRequest(`/api/users/${id}/password`, {
    method: 'PATCH',
    body: JSON.stringify({ password }),
  })
}

// Ganti password sendiri. Password lama harus benar.
export function changeOwnPassword({ currentPassword, newPassword }) {
  return staffRequest('/api/auth/change-password', {
    method: 'POST',
    body: JSON.stringify({
      current_password: currentPassword,
      new_password: newPassword,
    }),
  })
}

// Pesanan manual kasir (dari buku pesanan kertas). Hanya role kasir yang
// boleh (backend: kasirOnly). send_to_kitchen=true -> status "baru" dan
// masuk layar dapur; false -> status "siap", langsung bisa dibayar.
// items: [{ menu_id, qty, note, variant_option_ids }]
export function createManualOrder({ tableId, items, note = '', sendToKitchen, idemKey = '' }) {
  return staffRequest('/api/orders/manual', {
    method: 'POST',
    body: JSON.stringify({
      table_id: tableId,
      items,
      note,
      send_to_kitchen: sendToKitchen,
      idempotency_key: idemKey,
    }),
  })
}


// --- Supermarket kecil (toko) ---
// Katalog terpisah dari menu restoran. Produk tanpa barcode, kasir
// mengetuk tombol produk. Harga integer yen, stock -1 tidak dilacak.
export function getShopCategories() {
  return staffRequest('/api/shop/categories')
}
export function createShopCategory(name) {
  return staffRequest('/api/shop/categories', { method: 'POST', body: JSON.stringify({ name }) })
}
export function getShopProducts(all = false) {
  return staffRequest(`/api/shop/products${all ? '?all=1' : ''}`)
}
export function createShopProduct(product) {
  return staffRequest('/api/shop/products', { method: 'POST', body: JSON.stringify(product) })
}
export function updateShopProduct(id, patch) {
  return staffRequest(`/api/shop/products/${id}`, { method: 'PUT', body: JSON.stringify(patch) })
}
export function deleteShopProduct(id) {
  return staffRequest(`/api/shop/products/${id}`, { method: 'DELETE' })
}
// items: [{product_id, qty}]; amountPaid integer yen. Kurang bayar
// ditolak backend. Jawaban berisi kode SLR-T-..., total, kembalian.
export function createShopSale(items, amountPaid, idemKey = '') {
  return staffRequest('/api/shop/sales', {
    method: 'POST',
    body: JSON.stringify({ items, amount_paid: amountPaid, idempotency_key: idemKey }),
  })
}

export function createTabehodai(people, amountPaid, pricePerPerson, items = [], idemKey = '') {
  return staffRequest('/api/tabehodai', {
    method: 'POST',
    body: JSON.stringify({ people, amount_paid: amountPaid, price_per_person: pricePerPerson, items, idempotency_key: idemKey }),
  })
}
export function getActiveTabehodai() {
  return staffRequest('/api/tabehodai/active')
}

export function quickCreateShopProduct(name, price) {
  return staffRequest('/api/shop/quick-product', {
    method: 'POST',
    body: JSON.stringify({ name, price }),
  })
}

export function getPublicSettings() {
  return request('/api/public-settings')
}
export function setMaintenanceMode(on) {
  return staffRequest('/api/settings/maintenance', {
    method: 'PUT',
    body: JSON.stringify({ maintenance_mode: on }),
  })
}

export function getHistoryDetail(paymentId) {
  return staffRequest(`/api/history/${paymentId}/detail`)
}

// Catat audit cetak struk perusahaan (kasir/admin). Hanya mencatat
// nama perusahaan + siapa mencetak; pembayaran tidak berubah dan
// laci tidak dibuka. Cetak fisiknya lewat printReceipt manual.
export function recordCompanyReceipt(paymentId, companyName) {
  return staffRequest(`/api/history/${paymentId}/company-receipt`, {
    method: 'POST',
    body: JSON.stringify({ company_name: companyName }),
  })
}

// Koreksi tercatat History, khusus Admin di backend. Data lama tetap
// tersimpan sebagai snapshot sebelum; reason wajib.
export function correctHistory(paymentId, payload) {
  return staffRequest(`/api/history/${paymentId}/correct`, {
    method: 'POST',
    body: JSON.stringify(payload),
  })
}
