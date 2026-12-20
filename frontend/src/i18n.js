// Bahasa Indonesia / Jepang untuk seluruh layar.
// Cara kerja: kamus memetakan teks Indonesia persis -> Jepang.
// Toggle menyimpan pilihan di localStorage dan menerjemahkan teks
// yang tampil; nama menu/produk tidak ada di kamus jadi tetap asli.
// Teks baru yang belum masuk kamus tampil Indonesia (tidak rusak).
const DICT = {
  'Menu':'メニュー','Keranjang':'カート','Tagihan':'お会計','Pesan':'注文','Tambah':'追加',
  'Checkout':'注文する','Selesai & Bayar di Kasir':'終了・レジでお支払い','Lanjut Pesan':'注文を続ける',
  'Lihat Tagihan':'お会計を見る','Pesanan terkirim':'注文を受け付けました','Cari menu':'メニュー検索',
  'Semua':'すべて','Habis':'売り切れ','Tersedia':'注文可能','Catatan':'備考','Jumlah':'数量',
  'Total':'合計','Subtotal':'小計','Kembalian':'お釣り','Dibayar':'お預かり','Bayar':'支払う',
  'Kasir':'レジ','Dapur':'厨房','Admin':'管理','Pelanggan':'お客様','Toko':'売店','Tabehodai':'食べ放題',
  'History':'履歴','Pengaturan':'設定','Meja':'テーブル','Produk Toko':'売店商品','User':'ユーザー',
  'Masuk':'ログイン','Keluar':'ログアウト','Nama pengguna':'ユーザー名','Kata sandi':'パスワード',
  'Baru':'新規','Mulai Masak':'調理開始','Siap':'完成','Batal':'キャンセル','Hapus':'削除',
  'Ubah':'編集','Simpan':'保存','Cari':'検索','Harga':'価格','Stok':'在庫','Aktif':'有効','Nonaktif':'無効',
  'Uang pas':'ちょうど','Bayar Tunai & Cetak Struk':'現金で支払い・レシート印刷',
  'Daftar & Bayar Tabehodai':'食べ放題 受付・支払い','Orang':'名','Harga per orang':'1名料金',
  'Sedang berjalan':'利用中','Tambahan Barang Toko':'売店商品の追加','Produk Baru':'新商品',
  'Masukkan ke Keranjang':'カートに入れる','Lihat isi pesanan':'注文内容を見る',
  'Cetak rekap':'集計を印刷','Cetak rekap lengkap':'詳細集計を印刷','Mode Perbaikan':'準備中モード',
  'Terima kasih sudah makan di Salira':'サリラへのご来店ありがとうございました',
  'Scan QR di meja':'テーブルのQRを読み取ってください','Pesan di Meja':'テーブルで注文',
  'Belum bisa memesan':'現在注文できません','Aplikasi masih dalam perbaikan. Menu dan harga masih contoh, belum bisa memesan.':'準備中です。メニューと価格はサンプルです。',
  'Kode tagihan (scan barcode struk)':'伝票コード（バーコード読取）','Cari produk':'商品検索',
  'Cari produk toko':'売店商品検索','Semua kategori':'全カテゴリ','Semua status':'全ステータス',
  'Semua stok':'全在庫','Masih ada':'在庫あり','Nomor telepon restoran (di struk)':'店舗電話番号（レシート用）',
  'Alamat restoran (di struk)':'店舗住所（レシート用）','Simpan Pengaturan':'設定を保存',
  'Daftar Menu':'メニュー一覧','Tambah Menu':'メニュー追加','Tambah Meja':'テーブル追加',
  'Cetak struk':'レシート印刷','Cetak tiket':'伝票印刷','Pesanan Manual':'手動注文',
  'Menyimpan…':'保存中…','Memproses…':'処理中…','Memuat…':'読み込み中…',
}
let lang = localStorage.getItem('salira:lang') ||
  (location.pathname.startsWith('/order') && !navigator.language.startsWith('id') ? 'ja' : 'id')
const originals = new WeakMap()
function translateNode(node) {
  if (node.nodeType === 3) {
    const raw = node.nodeValue
    const key = raw.trim()
    if (!key) return
    if (!originals.has(node)) originals.set(node, raw)
    const orig = originals.get(node)
    const okey = orig.trim()
    if (lang === 'ja' && DICT[okey]) node.nodeValue = orig.replace(okey, DICT[okey])
    else if (lang === 'id') node.nodeValue = orig
  } else if (node.nodeType === 1 && !['SCRIPT','STYLE','TEXTAREA'].includes(node.tagName)) {
    node.childNodes.forEach(translateNode)
    if (node.placeholder) {
      if (!node.dataset.origPlaceholder) node.dataset.origPlaceholder = node.placeholder
      const o = node.dataset.origPlaceholder
      node.placeholder = lang === 'ja' && DICT[o] ? DICT[o] : o
    }
  }
}
let observer = null
export function applyLang(next) {
  lang = next
  localStorage.setItem('salira:lang', lang)
  document.documentElement.lang = lang === 'ja' ? 'ja' : 'id'
  translateNode(document.body)
  if (!observer) {
    observer = new MutationObserver((muts) => {
      if (lang !== 'ja') return
      observer.disconnect()
      muts.forEach((m) => m.addedNodes.forEach(translateNode))
      observer.observe(document.body, { childList: true, subtree: true })
    })
    observer.observe(document.body, { childList: true, subtree: true })
  }
}
export function currentLang() { return lang }
export function initLang() { applyLang(lang) }
