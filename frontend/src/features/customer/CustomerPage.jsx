import { useEffect, useMemo, useRef, useState } from 'react'
import { createOrder, cancelCustomerOrder, persistentIdemKey, clearIdemKey, finishTable, formatYen, getCategories, getMenu, getTableOrders, verifyTable, getPublicSettings } from '../../api/client.js'
import MenuPhoto from '../../components/MenuPhoto.jsx'
import NotFoundPage from '../../components/NotFoundPage.jsx'
import StaffNavbar from '../../components/StaffNavbar.jsx'
import ConfirmDialog from '../../components/ConfirmDialog.jsx'
import { notePlaceholder } from '../../api/features.js'
import './CustomerPage.css'

// Tampilan pelanggan: tanpa login, lewat URL /order?table=N&key=K.
// key adalah kode rahasia QR meja itu; tanpa kode yang cocok untuk nomor
// meja itu, backend menolak dan halaman ini menampilkan 404. Mengubah
// nomor meja di URL saja tidak bisa memesan ke meja lain.
// Satu checkout = satu order di backend. Satu meja boleh pesan berkali-kali:
// keranjang dikosongkan setelah checkout, tapi daftar pesanan di sesi ini
// (sidebar "Tagihan") tetap ditampilkan sampai pembayaran di kasir.
//
// Keterbatasan yang masih ada: backend tidak punya endpoint publik untuk
// membaca tagihan meja secara penuh, jadi tagihan di sini dihitung dari
// jawaban checkout yang dibuat dari HP ini dan disimpan di sessionStorage.
// Status tiap pesanan (termasuk "batal" dari dapur) diperbarui lewat
// polling GET /api/tables/{id}/orders?key=K tiap 20 detik, jadi pesanan
// yang dibatalkan tampil dicoret dengan total 0. Kalau browser ditutup,
// kasir tetap bisa membuka tagihannya dari tampilan kasir.

function tableNumberFromUrl() {
  const n = Number(new URLSearchParams(window.location.search).get('table'))
  return Number.isInteger(n) && n > 0 ? n : null
}

function tableKeyFromUrl() {
  const key = new URLSearchParams(window.location.search).get('key')
  return key ? key : null
}

function routingLabel(mode) {
  if (mode === 'dapur') return 'Diteruskan ke dapur'
  if (mode === 'kasir') return 'Diteruskan ke kasir'
  return 'Diteruskan ke dapur dan kasir'
}

// Rapikan spasi deskripsi hanya untuk tampilan, data tidak diubah:
// "Bakso Kecil , Tahu ,Mie" tampil "Bakso Kecil, Tahu, Mie".
function cleanDesc(text) {
  return (text || '').replace(/\s+,/g, ',').replace(/,(\S)/g, ', $1').replace(/\s+/g, ' ').trim()
}

// Status pesanan untuk pelanggan: jelas, bukan kode dapur.
function orderStatusLabel(order) {
  if (order.status === 'baru') return 'Baru masuk · menunggu dapur'
  if (order.status === 'dimasak') return 'Sedang dimasak'
  if (order.status === 'siap') return 'Siap · sudah disajikan'
  if (order.status === 'batal') return 'Dibatalkan · tidak ditagih'
  if (order.status === 'lunas') return 'Sudah dibayar'
  return order.status
}

// Sisa detik batal gratis pelanggan (60 detik sejak terkirim).
function cancelSecondsLeft(order, nowMs) {
  if (order.status !== 'baru' || order.source === 'kasir_manual') return 0
  const created = Date.parse(order.created_at || '')
  if (!Number.isFinite(created)) return 0
  return Math.max(0, Math.ceil((created + 60000 - nowMs) / 1000))
}

function stockLabel(menu) {
  if (menu.stock === 0) return 'Habis'
  if (menu.stock > 0) return `Sisa ${menu.stock}`
  return 'Tersedia'
}

// Area daftar item keranjang yang bisa di-scroll: latar beda tipis,
// scrollbar terlihat, dan petunjuk "geser" + fade bawah selama masih
// ada item di bawah yang belum kelihatan. Petunjuk hilang sendiri
// begitu scroll sampai bawah, dan tidak tampil kalau itemnya sedikit
// (tidak perlu scroll). Dipakai di sidebar laptop dan sheet HP/tab.
function CartScrollArea({ itemCount, children }) {
  const listRef = useRef(null)
  const [showHint, setShowHint] = useState(false)

  function updateHint() {
    const el = listRef.current
    if (!el) return
    const bisaScroll = el.scrollHeight > el.clientHeight + 4
    const sudahBawah = el.scrollTop + el.clientHeight >= el.scrollHeight - 8
    setShowHint(bisaScroll && !sudahBawah)
  }

  useEffect(() => {
    updateHint()
    const el = listRef.current
    if (!el || typeof ResizeObserver === 'undefined') return undefined
    const observer = new ResizeObserver(updateHint)
    observer.observe(el)
    return () => observer.disconnect()
    // itemCount: isi berubah -> cek lagi masih perlu scroll atau tidak
  }, [itemCount])

  return (
    <div className={`cart-scroll-area${showHint ? ' cart-scroll-area--hint' : ''}`}>
      <ul className="cart-list" ref={listRef} onScroll={updateHint}>
        {children}
      </ul>
      {showHint && (
        <p className="cart-scroll-hint" aria-hidden="true">
          <span className="cart-scroll-hint-arrow">↓</span> Geser untuk lihat item lain
        </p>
      )}
    </div>
  )
}

export default function CustomerPage() {
  const [tableNumber] = useState(tableNumberFromUrl)
  const [tableKey] = useState(tableKeyFromUrl)
  // checking = link sedang diperiksa ke backend; valid = link QR cocok;
  // invalid = link diubah/tidak cocok (tampilkan 404); no-link = halaman
  // dibuka tanpa nomor meja (tampilkan ajakan scan QR, tanpa pilih meja).
  const [linkState, setLinkState] = useState('checking')
  const [verifiedTable, setVerifiedTable] = useState(null)
  const [categories, setCategories] = useState([])
  const [menu, setMenu] = useState([])
  const [loading, setLoading] = useState(true)
  const [loadError, setLoadError] = useState('')

  const [categoryId, setCategoryId] = useState('all')
  const [search, setSearch] = useState('')

  // Tanda kalau bar kategori masih bisa digeser ke kanan (masih ada pil
  // tersembunyi seperti Dessert/Snack): panah + pudar di ujung kanan bar.
  // Tanda hilang sendiri begitu pil terakhir sudah kelihatan.
  const pillsRef = useRef(null)
  const [pillsCanScrollRight, setPillsCanScrollRight] = useState(false)
  function updatePillsHint() {
    const el = pillsRef.current
    if (!el) return
    setPillsCanScrollRight(el.scrollWidth - el.scrollLeft - el.clientWidth > 8)
  }
  useEffect(() => {
    updatePillsHint()
    window.addEventListener('resize', updatePillsHint)
    return () => window.removeEventListener('resize', updatePillsHint)
  }, [categories, linkState])

  // Keranjang dan pesanan yang sudah di-checkout, disimpan per meja
  // di sessionStorage supaya tidak hilang kalau halaman di-refresh.
  const storageKey = (kind) => `salira:customer:table:${tableNumber || 'none'}:${kind}`
  const [cart, setCart] = useState(() => {
    try {
      return JSON.parse(sessionStorage.getItem(storageKey('cart'))) || []
    } catch {
      return []
    }
  })
  const [placedOrders, setPlacedOrders] = useState(() => {
    try {
      return JSON.parse(sessionStorage.getItem(storageKey('orders'))) || []
    } catch {
      return []
    }
  })

  // Modal tambah menu: menu yang dipilih, jumlah, varian, dan catatan.
  const [modalMenu, setModalMenu] = useState(null)
  const [modalQty, setModalQty] = useState(1)
  const [modalNote, setModalNote] = useState('')
  const [modalSelections, setModalSelections] = useState({})
  const [modalEditingKey, setModalEditingKey] = useState(null)

  const [checkingOut, setCheckingOut] = useState(false)
  const [maintenance, setMaintenance] = useState(false)
  useEffect(() => {
    const cek = () => getPublicSettings().then((s) => setMaintenance(Boolean(s.maintenance_mode))).catch(() => {})
    cek()
    const t = window.setInterval(cek, 15000)
    return () => window.clearInterval(t)
  }, [])
  const [checkoutError, setCheckoutError] = useState('')
  const [lastSuccess, setLastSuccess] = useState(null)
  // Selesai & Bayar di Kasir: popup konfirmasi + pesan terima kasih
  // setelah riwayat HP ini dihapus. Hanya state lokal HP ini; backend,
  // kasir, dan Admin tidak disentuh sama sekali.
  const [showFinishDialog, setShowFinishDialog] = useState(false)
  const [finishError, setFinishError] = useState('')
  // Halaman terima kasih setelah Selesai: menu hilang, link di tab ini
  // tidak bisa dipakai pesan lagi tanpa scan ulang. Server yang menjadi
  // sumber kebenaran: loadData mengisi state ini dari flag finished
  // backend, supaya tamu baru di tab yang sama tidak ikut terkunci
  // setelah meja dibayar dan dibuka lagi.
  const [finishedPage, setFinishedPage] = useState(false)
  // Gerbang peringatan untuk HP baru di meja yang sedang terisi:
  // HP yang belum pernah pesan di meja ini dan belum menekan "satu
  // meja" harus melewati peringatan dulu sebelum melihat menu.
  const [showJoinGate, setShowJoinGate] = useState(false)
  const [joinWrong, setJoinWrong] = useState(false)
  // Popup "Pesanan terkirim" setelah checkout: ditampilkan sebagai popup,
  // BUKAN dengan memindahkan sheet ke tab Tagihan. Tujuannya supaya
  // pelanggan tidak langsung berhadapan dengan tombol Selesai & Bayar
  // di Kasir dan salah tekan padahal masih mau pesan lagi.
  const [orderSentDialog, setOrderSentDialog] = useState(null)
  // Hak pelanggan: konfirmasi sebelum kirim, kosongkan keranjang,
  // batal 60 detik sesudah kirim.
  const [showSendDialog, setShowSendDialog] = useState(false)
  const [showClearCartDialog, setShowClearCartDialog] = useState(false)
  const [cancelOrderTarget, setCancelOrderTarget] = useState(null)
  const [cancellingOrder, setCancellingOrder] = useState(false)
  const [cancelError, setCancelError] = useState('')
  const [nowMs, setNowMs] = useState(() => Date.now())
  useEffect(() => {
    const t = window.setInterval(() => setNowMs(Date.now()), 1000)
    return () => window.clearInterval(t)
  }, [])

  // Sheet untuk HP: dibuka dari tombol Keranjang/Tagihan di kanan atas
  // header (selalu terlihat) atau bar bawah, supaya checkout dan total
  // tagihan tidak perlu scroll melewati seluruh daftar menu. Sheet punya
  // dua tab, Keranjang dan Tagihan. Di layar besar sheet tidak dipakai;
  // keranjang dan tagihan tetap di sidebar kanan.
  const [cartSheetOpen, setCartSheetOpen] = useState(false)
  const [sheetTab, setSheetTab] = useState('cart')
  function openSheet(tab) {
    setSheetTab(tab)
    setCartSheetOpen(true)
  }

  useEffect(() => {
    if (!cartSheetOpen) return undefined
    function onKeyDown(event) {
      if (event.key === 'Escape') setCartSheetOpen(false)
    }
    window.addEventListener('keydown', onKeyDown)
    return () => window.removeEventListener('keydown', onKeyDown)
  }, [cartSheetOpen])

  useEffect(() => {
    sessionStorage.setItem(storageKey('cart'), JSON.stringify(cart))
  }, [cart, tableNumber])

  useEffect(() => {
    sessionStorage.setItem(storageKey('orders'), JSON.stringify(placedOrders))
  }, [placedOrders, tableNumber])

  async function loadData() {
    setLoading(true)
    setLoadError('')
    // Tanpa nomor meja, tidak ada yang perlu dimuat: ajak scan QR saja.
    if (!tableNumber) {
      setLinkState('no-link')
      setLoading(false)
      return
    }
    try {
      // Periksa dulu link QR-nya ke backend. Kode yang tidak cocok
      // (404) berarti link diubah-ubah: tampilkan 404, jangan menu.
      const tableData = await verifyTable(tableNumber, tableKey)
      setVerifiedTable(tableData)
      setLinkState('valid')
      if (tableData.finished) {
        // Meja sudah Selesai (oleh HP ini atau HP lain semeja): tampilkan
        // halaman terima kasih, bukan menu. Berlaku juga untuk link lama
        // yang dibuka lagi setelah tamu pergi.
        sessionStorage.setItem(storageKey('finished'), '1')
        setFinishedPage(true)
      } else {
        // Meja sudah dibayar/dibuka lagi: kunci lokal lama tidak berlaku.
        const wasFinished = sessionStorage.getItem(storageKey('finished')) === '1'
        sessionStorage.removeItem(storageKey('finished'))
        setFinishedPage(false)
        let myOrders = []
        try {
          myOrders = JSON.parse(sessionStorage.getItem(storageKey('orders'))) || []
        } catch {
          myOrders = []
        }
        const joined = sessionStorage.getItem(storageKey('joined')) === '1'
        // Sesi lama selesai bila HP ini pernah menekan Selesai, atau semua
        // pesanan yang tersimpan di HP ini sudah lunas/batal. Pemeriksaan
        // kedua tetap jalan walaupun tamu berikutnya sudah punya tagihan
        // belum lunas: yang dinilai pesanan lama HP ini, bukan seluruh meja.
        let sessionCleared = false
        const clearLocalSession = () => {
          sessionStorage.removeItem(storageKey('cart'))
          sessionStorage.removeItem(storageKey('orders'))
          sessionStorage.removeItem(storageKey('joined'))
          clearIdemKey(`customer-checkout-${tableData.id}`)
          setCart([])
          setPlacedOrders([])
          setSearch('')
          setCategoryId('all')
          sessionCleared = true
        }
        if (wasFinished) {
          clearLocalSession()
        } else if (myOrders.length > 0) {
          try {
            const fresh = await getTableOrders(tableData.id, tableKey)
            const byId = new Map(fresh.map((o) => [o.id, o]))
            const allTerminal = myOrders.every((o) => {
              const latest = byId.get(o.id)
              return latest && (latest.status === 'lunas' || latest.status === 'batal')
            })
            if (allTerminal) clearLocalSession()
          } catch {
            // Gagal cek status: jangan hapus apa-apa.
          }
        }
        if (tableData.has_unpaid && (sessionCleared || (myOrders.length === 0 && !joined))) {
          setShowJoinGate(true)
        }
      }
      const [categoriesData, menuData] = await Promise.all([getCategories(), getMenu()])
      setCategories(categoriesData)
      setMenu(menuData)
    } catch (err) {
      if (err.status === 404) {
        setLinkState('invalid')
      } else {
        setLoadError(err.message)
      }
    } finally {
      setLoading(false)
    }
  }

  useEffect(() => {
    loadData()
    // Hanya saat pertama kali halaman dibuka.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  // Periksa status pesanan meja ini tiap 20 detik, supaya HP tahu kalau
  // dapur membatalkan pesanan: pesanan batal ditampilkan dicoret dengan
  // total 0 dan dikeluarkan dari total tagihan. Polling ringan: satu
  // request kecil per HP, hanya untuk meja ini, dan hanya kalau sudah
  // ada pesanan dari HP ini. Gagal sekali dibiarkan, interval berikutnya
  // mencoba lagi; link yang tidak valid tidak mengubah halaman 404 di sini
  // karena halaman ini sudah lolos pemeriksaan link di awal.
  useEffect(() => {
    // Pakai verifiedTable langsung di sini, bukan alias `table` di bawah:
    // alias itu baru dideklarasi setelah effect ini, dan memakainya di
    // daftar dependensi akan membuat halaman crash (layar kosong).
    if (linkState !== 'valid' || !verifiedTable || placedOrders.length === 0) return undefined
    let stopped = false
    async function refreshStatuses() {
      try {
        const fresh = await getTableOrders(verifiedTable.id, tableKey)
        if (stopped) return
        const byId = new Map(fresh.map((o) => [o.id, o]))
        setPlacedOrders((prev) => {
          let changed = false
          const next = prev.map((o) => {
            const latest = byId.get(o.id)
            if (!latest) return o
            // Ikut segar kalau kasir mengoreksi tagihan (Edit Tagihan):
            // item batal disembunyikan di bawah, item pengganti dan
            // total terbaru yang tampil di HP pelanggan.
            const merged = {
              ...o,
              status: latest.status,
              created_at: latest.created_at ?? o.created_at,
              source: latest.source ?? o.source,
              items: latest.items ?? o.items,
              subtotal: latest.subtotal ?? o.subtotal,
              tax_amount: latest.tax_amount ?? o.tax_amount,
              tax_breakdown: latest.tax_breakdown ?? o.tax_breakdown,
              tax_percent: latest.tax_percent ?? o.tax_percent,
              tax_enabled: latest.tax_enabled ?? o.tax_enabled,
              tax_included: latest.tax_included ?? o.tax_included,
              total: latest.total ?? o.total,
            }
            if (JSON.stringify(merged) === JSON.stringify(o)) return o
            changed = true
            return merged
          })
          return changed ? next : prev
        })
      } catch {
        // Biarkan tagihan lama; interval berikutnya mencoba lagi.
      }
    }
    const timer = window.setInterval(refreshStatuses, 5000)
    return () => {
      stopped = true
      window.clearInterval(timer)
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [linkState, verifiedTable, placedOrders.length])

  const table = verifiedTable

  const filteredMenu = useMemo(() => {
    const q = search.trim().toLowerCase()
    // Semua: abjad menyeluruh A-Z; kategori dipilih: abjad dalam kategori itu.
    return menu.filter((item) => {
      if (categoryId !== 'all' && item.category_id !== Number(categoryId)) return false
      if (!q) return true
      return (
        item.name.toLowerCase().includes(q) ||
        (item.description || '').toLowerCase().includes(q)
      )
    }).sort((a, b) => a.name.localeCompare(b.name, 'id', { sensitivity: 'base' }) || a.id - b.id)
  }, [menu, categoryId, search])

  const cartSubtotal = useMemo(
    () => cart.reduce((sum, line) => sum + line.unitPrice * line.qty, 0),
    [cart],
  )
  const cartCount = useMemo(() => cart.reduce((sum, line) => sum + line.qty, 0), [cart])
  const billTotals = useMemo(() => {
    // Pesanan yang dibatalkan dapur DAN yang sudah lunas di kasir tidak
    // masuk total tagihan yang belum dibayar: total di sini hanya untuk
    // pesanan yang masih harus dibayar, supaya HP tidak menampilkan
    // tagihan padahal kasir sudah membayarkannya.
    const active = placedOrders.filter((o) => o.status !== 'batal' && o.status !== 'lunas')
    return {
      subtotal: active.reduce((sum, o) => sum + (o.subtotal || 0), 0),
      tax: active.reduce((sum, o) => sum + (o.tax_amount || 0), 0),
      total: active.reduce((sum, o) => sum + (o.total || 0), 0),
    }
  }, [placedOrders])
  const cancelledCount = useMemo(
    () => placedOrders.filter((o) => o.status === 'batal').length,
    [placedOrders],
  )
  const paidCount = useMemo(
    () => placedOrders.filter((o) => o.status === 'lunas').length,
    [placedOrders],
  )

  // Selesai & Bayar di Kasir: kunci meja di SERVER dulu (meja tidak
  // bisa menerima pesanan baru sampai kasir melunasi atau membuka
  // kunci), baru hapus keranjang + riwayat pesanan HANYA di HP ini.
  // Tagihan di kasir dan history di Admin tetap utuh; pembayaran tetap
  // dilakukan di kasir. Kalau kunci server gagal, jangan hapus apa-apa
  // dan tampilkan errornya, supaya meja tidak dikira sudah selesai.
  async function finishOrdering() {
    setShowFinishDialog(false)
    setFinishError('')
    try {
      await finishTable(table.id, tableKey)
    } catch (err) {
      setFinishError(err.message || 'Gagal menyelesaikan meja, coba lagi.')
      return
    }
    setCart([])
    setPlacedOrders([])
    setLastSuccess(null)
    clearIdemKey(`customer-checkout-${table.id}`)
    sessionStorage.removeItem(storageKey('joined'))
    sessionStorage.setItem(storageKey('finished'), '1')
    setFinishedPage(true)
    setCartSheetOpen(false)
  }

  // Gerbang peringatan: HP ini satu meja dengan yang sedang memesan.
  function confirmJoinTable() {
    sessionStorage.setItem(storageKey('joined'), '1')
    setJoinWrong(false)
    setShowJoinGate(false)
  }

  function hasVariants(item) {
    return (item.variants || []).some((variant) => (variant.options || []).length > 0)
  }

  function openModal(item, editingLine = null) {
    if (item.stock === 0) return
    // Semua menu membuka popup detail dulu (foto, deskripsi, jumlah,
    // Batal/Tambah). Menu bervarian wajib memilih varian di popup dan
    // tidak ada pilihan yang terpilih diam-diam.
    setModalMenu(item)
    setModalEditingKey(editingLine?.key || null)
    setModalQty(editingLine?.qty || 1)
    setModalNote(editingLine?.note || '')
    const initial = {}
    for (const variant of item.variants || []) {
      if (variant.options.length > 1) {
        initial[variant.id] = editingLine
          ? (variant.options.find((option) => editingLine.optionIds?.includes(option.id))?.id ?? null)
          : null
      } else {
        initial[variant.id] = editingLine
          ? Boolean(editingLine.optionIds?.includes(variant.options[0]?.id))
          : false
      }
    }
    setModalSelections(initial)
    setCheckoutError('')
  }

  function editCartLine(line) {
    const item = menu.find((candidate) => candidate.id === line.menuId)
    if (item) openModal(item, line)
  }

  function closeModal() {
    setModalMenu(null)
    setModalEditingKey(null)
  }

  function modalSelectionComplete() {
    if (!modalMenu) return false
    return (modalMenu.variants || []).every((variant) =>
      variant.options.length <= 1 || typeof modalSelections[variant.id] === 'number')
  }

  function modalOptionIds() {
    if (!modalMenu) return []
    const ids = []
    for (const variant of modalMenu.variants || []) {
      const value = modalSelections[variant.id]
      if (typeof value === 'number') ids.push(value)
      else if (value === true && variant.options.length === 1) ids.push(variant.options[0].id)
    }
    return ids.sort((a, b) => a - b)
  }

  function modalUnitPrice() {
    if (!modalMenu) return 0
    let price = modalMenu.price
    for (const variant of modalMenu.variants || []) {
      for (const option of variant.options) {
        if (modalOptionIds().includes(option.id)) price += option.price_delta
      }
    }
    return price
  }

  function modalOptionLabels() {
    if (!modalMenu) return []
    const labels = []
    for (const variant of modalMenu.variants || []) {
      for (const option of variant.options) {
        if (modalOptionIds().includes(option.id)) {
          labels.push(`${variant.name}: ${option.name}`)
        }
      }
    }
    return labels
  }

  function addFromModal() {
    if (!modalMenu) return
    const optionIds = modalOptionIds()
    const note = modalNote.trim()
    const key = `${modalMenu.id}|${optionIds.join(',')}|${note}`
    const unitPrice = modalUnitPrice()
    const line = {
      key,
      menuId: modalMenu.id,
      name: modalMenu.name,
      unitPrice,
      qty: modalQty,
      note,
      optionIds,
      optionLabels: modalOptionLabels(),
      stock: modalMenu.stock,
    }
    setCart((prev) => {
      const withoutEdited = modalEditingKey
        ? prev.filter((l) => l.key !== modalEditingKey)
        : prev
      const existing = withoutEdited.find((l) => l.key === key)
      if (!existing) return [...withoutEdited, line]
      const max = line.stock >= 0 ? line.stock : 99
      return withoutEdited.map((l) =>
        l.key === key ? { ...l, qty: Math.min(max, l.qty + line.qty) } : l,
      )
    })
    closeModal()
  }

  function changeQty(key, delta) {
    setCart((prev) =>
      prev
        .map((line) => {
          if (line.key !== key) return line
          const max = line.stock >= 0 ? line.stock : 99
          return { ...line, qty: Math.max(0, Math.min(max, line.qty + delta)) }
        })
        .filter((line) => line.qty > 0),
    )
  }

  function removeLine(key) {
    setCart((prev) => prev.filter((line) => line.key !== key))
  }

  // Guard anti salah meja: sebelum popup kirim dibuka dan sekali lagi
  // sebelum benar-benar kirim, baca ulang ?table=&key= dari URL saat
  // ini dan cocokkan dengan meja yang terverifikasi saat halaman
  // dibuka (verifiedTable + kode QR awal). URL bisa berubah tanpa
  // halaman dimuat ulang (tombol Back, tab lama yang dibuka lagi) —
  // kalau beda, pesanan DIBLOKIR (tidak dikirim ke meja mana pun) dan
  // halaman dimuat ulang supaya yang tampil benar-benar meja di URL.
  function guardTableUrl() {
    if (!verifiedTable) return false
    if (tableNumberFromUrl() === verifiedTable.number && tableKeyFromUrl() === tableKey) {
      return true
    }
    setShowSendDialog(false)
    setCheckoutError(
      'Nomor meja di alamat halaman berubah dan tidak sama dengan meja yang sedang dibuka. ' +
        'Pesanan tidak dikirim; halaman dimuat ulang, periksa nomor mejamu lalu pesan lagi.',
    )
    window.setTimeout(() => window.location.reload(), 1500)
    return false
  }

  async function checkout() {
    setShowSendDialog(false)
    if (!table || cart.length === 0 || checkingOut) return
    if (!guardTableUrl()) return
    setCheckingOut(true)
    setCheckoutError('')
    setLastSuccess(null)
    try {
      const order = await createOrder({
        tableId: table.id,
        tableNumber: table.number,
        tableKey,
        items: cart.map((line) => ({
          menu_id: line.menuId,
          qty: line.qty,
          note: line.note,
          variant_option_ids: line.optionIds,
        })),
        idemKey: persistentIdemKey(`customer-checkout-${table.id}`),
      })
      clearIdemKey(`customer-checkout-${table.id}`)
      setPlacedOrders((prev) => [...prev, order])
      setCart([])
      setLastSuccess(order)
      setFinishError('')
      sessionStorage.setItem(storageKey('joined'), '1')
      // Sengaja TIDAK pindah ke tab Tagihan: pelanggan yang masih mau
      // pesan lagi tidak boleh langsung berhadapan dengan tombol
      // Selesai & Bayar di Kasir (rawan salah tekan). Popup di bawah
      // yang memberi tahu pesanan terkirim, dan pelanggan memilih
      // sendiri mau lanjut pesan atau lihat tagihan.
      setOrderSentDialog(order)
      // Stok berubah setelah checkout, muat ulang menu supaya
      // label "Sisa" dan tombol "Habis" selalu sesuai data terbaru.
      // Terpisah dari transaksi: gagal muat ulang bukan gagal pesan.
      try { setMenu(await getMenu()) } catch { /* pesanan sudah terkirim */ }
    } catch (err) {
      setCheckoutError(err.message)
      // Pesanan mungkin gagal karena stok: muat ulang menu juga.
      try {
        setMenu(await getMenu())
      } catch {
        // Biarkan menu lama kalau muat ulang gagal; pesan error di atas
        // yang menjelaskan kegagalan checkout-nya.
      }
    } finally {
      setCheckingOut(false)
    }
  }

  async function cancelPlacedOrder() {
    if (!cancelOrderTarget || cancellingOrder) return
    setCancellingOrder(true)
    setCancelError('')
    try {
      const updated = await cancelCustomerOrder(cancelOrderTarget.id, tableKey)
      setPlacedOrders((prev) => prev.map((o) => (o.id === updated.id ? { ...o, ...updated } : o)))
      setCancelOrderTarget(null)
      try { setMenu(await getMenu()) } catch { /* batal sudah tercatat */ }
    } catch (err) {
      setCancelOrderTarget(null)
      setCancelError(err.message || 'Gagal membatalkan, tanya staf ya.')
    } finally {
      setCancellingOrder(false)
    }
  }

  function maxQtyFor(menuItem) {
    return menuItem.stock >= 0 ? Math.max(1, menuItem.stock) : 99
  }

  // Isi keranjang dipakai di dua tempat yang sama isinya: kartu keranjang
  // di sidebar (layar besar) dan sheet keranjang di HP. Satu definisi
  // supaya keduanya tidak bisa berbeda.
  const cartBody = (
    <>
      {cart.length === 0 ? (
        <p className="muted">Keranjang masih kosong. Pilih menu untuk mulai memesan.</p>
      ) : (
        <>
          <p className="cart-unsent" role="status">
            Belum terkirim ke dapur. Masih bisa diubah atau dikosongkan.
          </p>
          <CartScrollArea itemCount={cartCount}>
            {cart.map((line) => (
              <li key={line.key} className="cart-line">
                <div className="cart-line-main">
                  <strong>{line.name}</strong>
                  {line.optionLabels.map((label) => (
                    <span key={label} className="cart-line-variant">
                      {label}
                    </span>
                  ))}
                  {line.note && <span className="cart-line-note">Catatan: {line.note}</span>}
                  <span className="cart-line-price">
                    {formatYen(line.unitPrice)} × {line.qty} ={' '}
                    {formatYen(line.unitPrice * line.qty)}
                  </span>
                </div>
                <div className="cart-line-actions">
                  <button
                    type="button"
                    aria-label={`Kurangi ${line.name}`}
                    onClick={() => changeQty(line.key, -1)}
                  >
                    −
                  </button>
                  <span>{line.qty}</span>
                  <button
                    type="button"
                    aria-label={`Tambah ${line.name}`}
                    onClick={() => changeQty(line.key, 1)}
                  >
                    +
                  </button>
                  <button type="button" className="edit-variant-button" onClick={() => editCartLine(line)}>
                    {hasVariants(menu.find((item) => item.id === line.menuId) || {}) ? 'Ubah varian' : 'Ubah'}
                  </button>
                  <button
                    type="button"
                    className="remove-button"
                    onClick={() => removeLine(line.key)}
                  >
                    Hapus
                  </button>
                </div>
              </li>
            ))}
          </CartScrollArea>
          <p className="cart-subtotal">
            Subtotal <strong>{formatYen(cartSubtotal)}</strong>
          </p>
          <p className="muted small">
            Pajak konsumsi dihitung saat checkout sesuai pengaturan, dan total pastinya
            tampil di tagihan setelah pesanan terkirim. Harga dihitung ulang
            server saat checkout.
          </p>
          {checkoutError && (
            <p className="alert alert--error" role="alert">
              {checkoutError}
            </p>
          )}
          <button
            type="button"
            className="checkout-button"
            disabled={checkingOut || maintenance}
            onClick={() => {
              if (guardTableUrl()) setShowSendDialog(true)
            }}
          >
            {maintenance ? 'Belum bisa memesan' : checkingOut ? 'Mengirim pesanan…' : `Kirim ke dapur · ${cartCount} item · ${formatYen(cartSubtotal)}`}
          </button>
          <button
            type="button"
            className="clear-cart-button"
            disabled={checkingOut}
            onClick={() => setShowClearCartDialog(true)}
          >
            Kosongkan keranjang
          </button>
        </>
      )}
    </>
  )

  // Isi tagihan dipakai di dua tempat yang sama isinya: kartu tagihan
  // di sidebar (layar besar) dan tab Tagihan di sheet HP.
  const billBody = (
    <>
      {finishError && (
        <p className="alert alert--error" role="alert">
          {finishError}
        </p>
      )}
      {cancelError && (
        <p className="alert alert--error" role="alert">{cancelError}</p>
      )}
      {paidCount > 0 && (
        <p className="alert alert--success" role="status">
          {paidCount} pesanan sudah dibayar di kasir.
        </p>
      )}
      {lastSuccess &&
        placedOrders.find((o) => o.id === lastSuccess.id)?.status !== 'batal' && (
          <p className="alert alert--success" role="status">
            Pesanan {lastSuccess.bill_code} terkirim ({routingLabel(lastSuccess.routing_mode)}
            ). Totalnya {formatYen(lastSuccess.total)}. Bayar di kasir setelah
            selesai makan.
          </p>
        )}
      {cancelledCount > 0 && (
        <p className="alert alert--error" role="status">
          {cancelledCount} pesanan dibatalkan dapur dan tidak ditagih. Stoknya
          sudah dikembalikan; pesan lagi kalau masih mau menu itu.
        </p>
      )}
      {placedOrders.length === 0 ? (
        <p className="muted">
          Belum ada pesanan. Setelah checkout, tagihan tampil di sini.
        </p>
      ) : (
        <>
          <ul className="bill-list">
            {placedOrders.map((order) => (
              <li
                key={order.id}
                className={
                  order.status === 'batal' || order.status === 'lunas'
                    ? 'bill-order bill-order--cancelled'
                    : 'bill-order'
                }
              >
                <span className={`order-status order-status--${order.status}`}>
                  {orderStatusLabel(order)}
                </span>
                <div className="bill-order-head">
                  {order.status === 'batal' || order.status === 'lunas' ? (
                    <strong>
                      <s>{order.bill_code}</s>
                    </strong>
                  ) : (
                    <strong>{order.bill_code}</strong>
                  )}
                  <span>
                    {order.status === 'batal' || order.status === 'lunas'
                      ? formatYen(0)
                      : formatYen(order.total)}
                  </span>
                </div>
                {order.status === 'batal' ? (
                  <span className="muted small">
                    Dibatalkan dapur · tidak ditagih · total awal {formatYen(order.total)}
                  </span>
                ) : order.status === 'lunas' ? (
                  <span className="muted small">
                    Sudah dibayar di kasir · tidak ditagih lagi · total awal {formatYen(order.total)}
                  </span>
                ) : (
                  <span className="muted small">
                    Subtotal {formatYen(order.subtotal)}
                    {order.tax_enabled
                      ? ` · Pajak konsumsi ${(order.tax_breakdown || []).length > 1 ? (order.tax_breakdown.map((g) => `${g.percent}% ${formatYen(g.tax_amount)}`).join(' + ')) : `${order.tax_percent}% ${formatYen(order.tax_amount)}`}${order.tax_included ? ' (sudah termasuk di harga)' : ''}`
                      : ' · Pajak konsumsi tidak aktif'}
                    {' · '}
                    {routingLabel(order.routing_mode)}
                  </span>
                )}
                {cancelSecondsLeft(order, nowMs) > 0 ? (
                  <button
                    type="button"
                    className="cancel-order-button"
                    onClick={() => setCancelOrderTarget(order)}
                  >
                    Batalkan pesanan · sisa {cancelSecondsLeft(order, nowMs)} detik
                  </button>
                ) : (order.status === 'baru' || order.status === 'dimasak') && (
                  <p className="muted small">Mau batal? Tanya staf ya.</p>
                )}
                <ul className="bill-items">
                  {(order.items || []).filter((item) => item.line_status !== 'voided' && item.status !== 'voided').map((item) => (
                    <li key={item.id}>
                      {item.name}{item.tax_rate_type === 'reduced' ? ' ※' : ''} × {item.qty} — {formatYen(item.subtotal)}
                      {item.note ? ` (catatan: ${item.note})` : ''}
                    </li>
                  ))}
                </ul>
              </li>
            ))}
          </ul>
          <p className="bill-total">
            Total belum dibayar{' '}
            <strong>{formatYen(billTotals.total)}</strong>
          </p>
          <p className="muted small">
            Subtotal {formatYen(billTotals.subtotal)} · Pajak konsumsi {formatYen(billTotals.tax)}.
            Hanya pesanan dari HP ini.
          </p>
          <button
            type="button"
            className="finish-button"
            onClick={() => setShowFinishDialog(true)}
          >
            Selesai &amp; Bayar di Kasir
          </button>
        </>
      )}
    </>
  )

  // Link tidak valid (kode QR tidak cocok): tampilkan 404, tanpa menu
  // dan tanpa pilihan meja.
  if (!loading && linkState === 'invalid') {
    return (
      <>
        <StaffNavbar current="customer" />
        <NotFoundPage />
      </>
    )
  }

  // Meja sudah Selesai: halaman terima kasih menggantikan seluruh menu.
  // Tidak ada keranjang, tidak ada tombol pesan, dan tombol Back tidak
  // mengembalikan menu karena halaman ini tidak menambah riwayat baru;
  // memesan lagi harus scan QR di meja (dan server menolak pesanan
  // sampai kasir melunasi atau membuka kunci meja).
  if (!loading && !loadError && linkState === 'valid' && finishedPage && table) {
    return (
      <div className="customer-page">
        <StaffNavbar current="customer" />
        <header className="topbar">
          <div className="topbar-inner">
            <span className="brand">Salira</span>
          </div>
        </header>
      <main className="customer-main">
          <section className="table-picker finished-page">
            <h2>Terima kasih sudah makan di Salira</h2>
            <p>
              Pesanan di Meja {table.number} sudah selesai. Silakan bayar di
              kasir dengan menyebutkan nomor mejamu. Riwayat pesanan di HP
              ini sudah dihapus; tagihan di kasir tetap tersimpan.
            </p>
            <p className="muted">
              Untuk memesan lagi, scan QR yang ada di meja.
            </p>
          </section>
        </main>
      </div>
    )
  }

  return (
    <div className="customer-page">
      <StaffNavbar current="customer" />
      <header className="topbar">
        <div className="topbar-inner">
          <span className="brand">Salira</span>
          {table && !showJoinGate && (
            <div className="cart-top-actions">
              <button
                type="button"
                className="cart-top-button"
                onClick={() => openSheet('cart')}
                aria-label={`Buka keranjang, ${cartCount} item`}
              >
                Keranjang{cartCount > 0 ? ` (${cartCount})` : ''}
              </button>
              <button
                type="button"
                className="bill-top-button"
                onClick={() => openSheet('bill')}
                aria-label={`Buka tagihan, total ${formatYen(billTotals.total)}`}
              >
                Tagihan
              </button>
            </div>
          )}
        </div>
      </header>

      <main className="customer-main">
        {maintenance && (
          <p className="maintenance-banner" role="status">
            <strong>準備中です</strong> · Belum bisa memesan
          </p>
        )}
        <ol className="steps">
          <li>Scan QR di meja</li>
          <li>Pilih menu</li>
          <li>Checkout</li>
          <li>Bayar di kasir</li>
        </ol>

        {loading && <p className="status-text">Memuat menu…</p>}

        {loadError && (
          <div className="alert alert--error" role="alert">
            <p>{loadError}</p>
            <button type="button" onClick={loadData}>
              Coba lagi
            </button>
          </div>
        )}

        {!loading && !loadError && linkState === 'no-link' && (
          <section className="table-picker">
            <h2>Scan QR di meja</h2>
            <p>
              Buka halaman ini lewat QR yang ada di mejamu untuk memesan.
              Kalau kamu sampai di sini tanpa scan, kembali ke mejamu dan
              scan QR-nya.
            </p>
          </section>
        )}

        {!loading && !loadError && table && showJoinGate && (
          <section className="table-picker join-gate">
            {joinWrong ? (
              <>
                <h2>Scan QR di mejamu</h2>
                <p>
                  Kamu mungkin membuka QR meja lain. Kembali ke mejamu dan
                  scan QR yang ada di mejamu sendiri untuk memesan.
                </p>
                <div className="join-gate-actions">
                  <button type="button" className="join-gate-confirm" onClick={() => setJoinWrong(false)}>
                    Kembali
                  </button>
                </div>
              </>
            ) : (
              <>
                <h2>Meja ini sedang ada pesanan berjalan</h2>
                <p>
                  Meja {table.number} sudah terisi dan sedang ada tagihan yang
                  belum dibayar. Pesanan yang kamu buat akan masuk ke tagihan
                  yang sama. Lanjutkan hanya kalau kamu memang duduk di meja
                  ini bersama mereka.
                </p>
                <div className="join-gate-actions">
                  <button type="button" className="join-gate-confirm" onClick={confirmJoinTable}>
                    Ya, saya satu meja dengan mereka
                  </button>
                  <button type="button" className="join-gate-cancel" onClick={() => setJoinWrong(true)}>
                    Bukan, saya salah meja
                  </button>
                </div>
              </>
            )}
          </section>
        )}

        {!loading && !loadError && table && !showJoinGate && (
          <div className="cust-layout">
            <section className="menu-column">
              <div className="phone-head">
                <span className="pill">Meja {table.number} · Tanpa Login</span>
                <h1>Selamat datang di Salira</h1>
                <p>Pilih menu, lalu checkout. Pesananmu langsung masuk ke dapur dan kasir.</p>
                <label className="search-box">
                  <span className="sr-only">Cari menu</span>
                  <input
                    type="search"
                    placeholder="Cari menu, mis. geprek…"
                    value={search}
                    onChange={(e) => setSearch(e.target.value)}
                  />
                </label>
              </div>

              {/* Bar kategori nempel di bawah header saat scroll; kotak
                  pencarian tetap di hero di atas dan ikut hilang saat
                  scroll, supaya bar nempelnya ramping. */}
              <div
                className={
                  pillsCanScrollRight ? 'category-bar category-bar--more' : 'category-bar'
                }
              >
                <div className="category-pills" ref={pillsRef} onScroll={updatePillsHint}>
                  <button
                    type="button"
                    className={categoryId === 'all' ? 'category-pill category-pill--active' : 'category-pill'}
                    onClick={() => setCategoryId('all')}
                  >
                    Semua
                  </button>
                  {categories.map((cat) => (
                    <button
                      key={cat.id}
                      type="button"
                      className={
                        categoryId === String(cat.id)
                          ? 'category-pill category-pill--active'
                          : 'category-pill'
                      }
                      onClick={() => setCategoryId(String(cat.id))}
                    >
                      {cat.name}
                    </button>
                  ))}
                </div>
              </div>

              {filteredMenu.length === 0 ? (
                <p className="status-text">Menu tidak ditemukan untuk pilihan ini.</p>
              ) : (
                <div className="menu-grid">
                  {filteredMenu.map((item) => (
                    <article key={item.id} className={item.stock === 0 ? 'menu-card menu-card--habis' : 'menu-card'}>
                      <div className="menu-photo-wrap">
                        <MenuPhoto menu={item} />
                        {item.stock === 0 && <span className="stiker-habis">HABIS</span>}
                      </div>
                      <div className="menu-card-body">
                        <span className="category-chip">{item.category}</span>
                        <h3>{item.name}</h3>
                        <p className="menu-desc">{cleanDesc(item.description)}</p>
                        <p className="menu-stock">{stockLabel(item)}</p>
                        <div className="menu-card-foot">
                          <strong className="menu-price">{formatYen(item.price)}</strong>
                          <button
                            type="button"
                            className="add-button"
                            disabled={item.stock === 0 || maintenance}
                            onClick={() => openModal(item)}
                          >
                            {item.stock === 0 ? 'Habis' : hasVariants(item) ? '+ Pilih' : '+ Tambah'}
                          </button>
                        </div>
                      </div>
                    </article>
                  ))}
                </div>
              )}
            </section>

            <aside className="side" id="keranjang">
              <section className="card cart-card">
                <h2>Keranjang — Meja {table.number}</h2>
                {cartBody}
              </section>

              <section className="card">
                <h2>Tagihan — Meja {table.number}</h2>
                {billBody}
              </section>
            </aside>
          </div>
        )}
      </main>

      {cart.length > 0 && table && (
        <button
          type="button"
          className="cart-bar"
          onClick={() => openSheet('cart')}
        >
          {cartCount} item · {formatYen(cartSubtotal)} — Lihat keranjang
        </button>
      )}

      {cartSheetOpen && table && (
        <div className="cart-sheet-overlay" onClick={() => setCartSheetOpen(false)}>
          <div
            className="cart-sheet"
            role="dialog"
            aria-modal="true"
            aria-label={`Keranjang dan tagihan Meja ${table.number}`}
            onClick={(e) => e.stopPropagation()}
          >
            <div className="cart-sheet-head">
              <h2>Meja {table.number}</h2>
              <button
                type="button"
                className="modal-close"
                onClick={() => setCartSheetOpen(false)}
                aria-label="Tutup"
              >
                ×
              </button>
            </div>
            <div className="sheet-tabs" role="tablist" aria-label="Keranjang dan tagihan">
              <button
                type="button"
                role="tab"
                aria-selected={sheetTab === 'cart'}
                className={sheetTab === 'cart' ? 'sheet-tab sheet-tab--active' : 'sheet-tab'}
                onClick={() => setSheetTab('cart')}
              >
                Keranjang{cartCount > 0 ? ` (${cartCount})` : ''}
              </button>
              <button
                type="button"
                role="tab"
                aria-selected={sheetTab === 'bill'}
                className={sheetTab === 'bill' ? 'sheet-tab sheet-tab--active' : 'sheet-tab'}
                onClick={() => setSheetTab('bill')}
              >
                Tagihan · {formatYen(billTotals.total)}
              </button>
            </div>
            {sheetTab === 'cart' ? (
              <>
                {cartBody}
                {lastSuccess && cart.length === 0 && (
                  <button
                    type="button"
                    className="checkout-button"
                    onClick={() => setCartSheetOpen(false)}
                  >
                    Tutup
                  </button>
                )}
              </>
            ) : (
              billBody
            )}
          </div>
        </div>
      )}

      {modalMenu && (
        <div className="modal-overlay" onClick={closeModal}>
          <div
            className="modal"
            role="dialog"
            aria-modal="true"
            aria-label={`Tambah ${modalMenu.name}`}
            onClick={(e) => e.stopPropagation()}
          >
            <div className="modal-head">
              <h2>{modalMenu.name}</h2>
              <button type="button" className="modal-close" onClick={closeModal} aria-label="Tutup">
                <svg viewBox="0 0 24 24" width="18" height="18" aria-hidden="true"><path d="M6 6l12 12M18 6L6 18" stroke="currentColor" strokeWidth="2.6" strokeLinecap="round" fill="none" /></svg>
              </button>
            </div>
            <div className="modal-body">
            {(modalMenu.variants || []).length > 0 && (
              <p className="variant-picker-prompt">Pilih dulu, baru masuk keranjang.</p>
            )}
            {(modalMenu.variants || []).map((variant) => (
              <fieldset key={variant.id} className="variant-group">
                <legend>{variant.name}</legend>
                {variant.options.length === 1 ? (
                  <label className="variant-option">
                    <input
                      type="checkbox"
                      checked={modalSelections[variant.id] === true}
                      onChange={(e) =>
                        setModalSelections((prev) => ({ ...prev, [variant.id]: e.target.checked }))
                      }
                    />
                    <span>
                      <strong>{variant.options[0].name}</strong>
                      <span className="variant-option-price">
                        {variant.options[0].price_delta >= 0 ? '+' : '−'}{formatYen(Math.abs(variant.options[0].price_delta))}
                      </span>
                    </span>
                  </label>
                ) : (
                  variant.options.map((option) => (
                    <label key={option.id} className={`variant-option${modalSelections[variant.id] === option.id ? ' variant-option--selected' : ''}`}>
                      <input
                        type="radio"
                        name={`variant-${variant.id}`}
                        checked={modalSelections[variant.id] === option.id}
                        onChange={() =>
                          setModalSelections((prev) => ({ ...prev, [variant.id]: option.id }))
                        }
                      />
                      <strong>{option.name}</strong>
                      <span className="variant-option-price">
                        {option.price_delta >= 0 ? '+' : '−'}{formatYen(Math.abs(option.price_delta))}
                      </span>
                    </label>
                  ))
                )}
              </fieldset>
            ))}

            <MenuPhoto menu={modalMenu} />
            <p className="modal-price">{formatYen(modalMenu.price)}</p>
            <p className="muted modal-desc">{cleanDesc(modalMenu.description) || 'Menu Salira, dibuat segar saat dipesan.'}</p>

            <label className="field">
              <span>Catatan untuk item ini (opsional)</span>
              <input
                type="text"
                placeholder={notePlaceholder(modalMenu)}
                value={modalNote}
                maxLength={200}
                onChange={(e) => setModalNote(e.target.value)}
              />
            </label>
            {modalMenu.stock > 0 && (
              <p className="muted small">Stok tersisa {modalMenu.stock} untuk menu ini.</p>
            )}
            </div>

            <div className="modal-foot">
              <div className="qty-stepper">
                <button
                  type="button"
                  aria-label="Kurangi jumlah"
                  disabled={modalQty <= 1}
                  onClick={() => setModalQty((q) => Math.max(1, q - 1))}
                >
                  −
                </button>
                <span className="qty-value">{modalQty}</span>
                <button
                  type="button"
                  aria-label="Tambah jumlah"
                  disabled={modalQty >= maxQtyFor(modalMenu)}
                  onClick={() => setModalQty((q) => Math.min(maxQtyFor(modalMenu), q + 1))}
                >
                  +
                </button>
              </div>
              <button type="button" className="modal-cancel-button" onClick={closeModal}>
                Batal
              </button>
              <button type="button" className="add-to-cart-button" disabled={maintenance || !modalSelectionComplete()} onClick={addFromModal}>
                {!modalSelectionComplete()
                  ? 'Pilih varian dulu'
                  : `${modalEditingKey ? 'Simpan' : 'Tambah ke keranjang'} · ${formatYen(modalUnitPrice() * modalQty)}`}
              </button>
            </div>
          </div>
        </div>
      )}

      <ConfirmDialog
        open={showSendDialog}
        title="Kirim ke dapur?"
        banner={table ? `MEJA ${table.number}` : ''}
        message={table ? `${cartCount} item · total ${formatYen(cartSubtotal)}.\nPastikan kamu duduk di Meja ${table.number} — pesanan masuk ke tagihan meja itu.\nSesudah terkirim kamu masih bisa batal gratis 60 detik selama dapur belum mulai masak.` : ''}
        confirmLabel="Ya, kirim"
        cancelLabel="Batal"
        busy={checkingOut}
        onConfirm={checkout}
        onCancel={() => setShowSendDialog(false)}
      />

      <ConfirmDialog
        open={showClearCartDialog}
        title="Kosongkan keranjang?"
        message={`${cartCount} item di keranjang akan dihapus. Pesanan yang sudah terkirim tidak berubah.`}
        confirmLabel="Ya, kosongkan"
        cancelLabel="Batal"
        danger
        onConfirm={() => { setCart([]); setCheckoutError(''); setShowClearCartDialog(false) }}
        onCancel={() => setShowClearCartDialog(false)}
      />

      <ConfirmDialog
        open={!!cancelOrderTarget}
        title="Batalkan pesanan?"
        message={cancelOrderTarget ? `Pesanan ${cancelOrderTarget.bill_code} total ${formatYen(cancelOrderTarget.total)} akan dibatalkan dan tidak ditagih.` : ''}
        confirmLabel="Ya, batalkan"
        cancelLabel="Tidak jadi"
        danger
        busy={cancellingOrder}
        onConfirm={cancelPlacedOrder}
        onCancel={() => setCancelOrderTarget(null)}
      />

      <ConfirmDialog
        open={showFinishDialog}
        title="Selesai memesan?"
        message={`Riwayat pesanan di HP ini akan dihapus, termasuk keranjang yang masih ada.\nTagihan di kasir tetap tersimpan — silakan bayar di kasir dengan menyebutkan nomor mejamu.`}
        confirmLabel="Ya, selesai"
        onConfirm={finishOrdering}
        onCancel={() => setShowFinishDialog(false)}
      />

      <ConfirmDialog
        open={!!orderSentDialog}
        title="Pesanan terkirim"
        message={
          orderSentDialog
            ? `Pesanan ${orderSentDialog.bill_code} terkirim (${routingLabel(orderSentDialog.routing_mode)}). Totalnya ${formatYen(orderSentDialog.total)}.\nBayar di kasir setelah selesai makan. Salah pesan? Batal gratis 60 detik di Tagihan selama dapur belum mulai masak.`
            : ''
        }
        confirmLabel="Lihat Tagihan"
        cancelLabel="Lanjut Pesan"
        onConfirm={() => {
          setOrderSentDialog(null)
          // Hanya pindah tab kalau sheet HP sedang terbuka; di layar
          // besar tagihan sudah terlihat di sidebar tanpa membuka sheet.
          if (cartSheetOpen) setSheetTab('bill')
        }}
        onCancel={() => {
          setOrderSentDialog(null)
          // Langsung ke daftar menu: sheet ditutup, jadi pelanggan tidak
          // mampir dulu ke keranjang kosong yang harus ditutup lagi.
          setCartSheetOpen(false)
        }}
      />
    </div>
  )
}
