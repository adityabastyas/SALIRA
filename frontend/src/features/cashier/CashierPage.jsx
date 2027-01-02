import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import ConfirmDialog from '../../components/ConfirmDialog.jsx'
import CompanyReceiptDialog from '../../components/CompanyReceiptDialog.jsx'
import StaffNavbar from '../../components/StaffNavbar.jsx'
import { downloadRecapPdf, periodLabel, periodSlug, printRecap, recapSalesRows } from '../../api/rekap.js'
import {
  ApiError,
  addBillShopItems,
  addBillMenuItems,
  deleteOrderItem,
  cancelBill,
  promoForProduct,
  clearStaffAuth,
  correctOrderItem,
  createManualOrder,
  createShopSale,
  persistentIdemKey,
  clearIdemKey,
  createTabehodai,
  quickCreateShopProduct,
  setMaintenanceMode,
  getActiveTabehodai,
  getShopCategories,
  getShopProducts,
  formatYen,
  getBills,
  getBillByCode,
  getCategories,
  getHistory,
  getHistoryDetail,
  getMenu,
  getSettings,
  getTableBill,
  getTables,
  loadStaffAuth,
  loginStaff,
  payBillByCode,
  removeBillShopItem,
  staffEventsUrl,
  unlockTable,
  updatePrinterSettings,
  updateStock,
} from '../../api/client.js'
import { playOrderSound, unlockSound } from '../../api/sound.js'
import { isTicketSuppressed, printKitchenTicket, printReceipt, printShopReceipt, printTabehodaiReceipt } from '../../api/print.js'
import { TAMBAH_MAKANAN_KE_DAPUR, notePlaceholder } from '../../api/features.js'
import { getBridgeStatus } from '../../api/bridge.js'
import { photoForMenu } from '../../api/menuPhotos.js'
import { CorrectionsList, HistoryDetailView, isVoidedLine, signedYen } from '../../components/BillAudit.jsx'
import './CashierPage.css'

// Tampilan kasir: tablet kasir, di rute /cashier. Harus login dulu
// (akun staf dari backend, token yang sama dengan layar dapur).
// Satu halaman, tiga tab: Tagihan, Pesanan Manual, History.
//
// Aturan tampilan, sesuai kesepakatan:
// - Tagihan = seluruh order yang belum lunas di satu meja, dibayar
//   sekaligus. Tax dihitung ulang backend dari pengaturan saat ini,
//   jadi angka yang ditampilkan adalah angka dari jawaban tagihan,
//   bukan jumlah total tiap order.
// - Buka tagihan lewat kode struk (scan barcode = ketik kode + Enter)
//   atau lewat nomor meja kalau kertasnya hilang.
// - Tax hanya dari pengaturan Admin; kasir tidak mengubah per tagihan.
// - Pesanan manual bisa dibuat akun kasir dan admin.
// - Setelah lunas, meja kembali kosong dan history tetap tersimpan.
// - Printer & laci diatur lewat pengaturan backend (saklar utama, mode
//   gabung/pisah, printer kasir HS-KH80UL, laci). Saklarnya boleh diubah
//   admin dan kasir dari halaman ini maupun Admin. Cetak struk dan
//   buka laci jalan lewat bridge di tablet kasir.

function statusLabel(status) {
  if (status === 'baru') return 'Baru Masuk'
  if (status === 'dimasak') return 'Sedang Dimasak'
  if (status === 'siap') return 'Siap'
  return status
}

function variantLabel(variant) {
  if (typeof variant === 'string') return variant
  if (!variant || typeof variant !== 'object') return ''
  if (variant.variant && variant.option) return `${variant.variant}: ${variant.option}`
  return variant.option || variant.name || ''
}

// Nasi Uduk ditegaskan di kasir (huruf besar + tebal) supaya kasir
// dan dapur sama-sama langsung melihat pilihan nasinya.
function isNasiUdukLabel(label) {
  return String(label || '').toLowerCase().includes('nasi uduk')
}
function udukLabel(label) {
  return isNasiUdukLabel(label) ? 'Nasi: NASI UDUK' : label
}

// Sama persis dengan CalcTaxTotal di backend (internal/db/db.go).
// excluded=true harga belum termasuk pajak: pajak ditambah di atas,
// round(subtotal*persen/100) seperti perilaku lama.
// excluded=false harga sudah termasuk pajak: total = subtotal,
// pajak = porsi di dalamnya, floor(total*persen/(100+persen))
// (内消費税 dibulatkan ke bawah, 切り捨て).
function calcTaxTotal(subtotal, percent, enabled, excluded = true) {
  if (!enabled || percent <= 0 || subtotal <= 0) return { tax: 0, total: subtotal }
  if (excluded) {
    const tax = Math.floor((subtotal * percent + 50) / 100)
    return { tax, total: subtotal + tax }
  }
  return { tax: Math.floor((subtotal * percent) / (100 + percent)), total: subtotal }
}

// Dua tarif: parts = [{rate_type, subtotal}], persen dari pengaturan.
// Pembulatan sekali per kelompok, sama dengan backend CalcTaxGroups.
function calcTaxGroups(parts, settings) {
  const enabled = settings?.tax_enabled ?? true
  const excluded = settings?.tax_excluded ?? true
  const percentFor = (rt) => (rt === 'reduced'
    ? (settings?.tax_percent_reduced ?? 8)
    : (settings?.tax_percent_standard ?? settings?.tax_percent ?? 10))
  const merged = new Map()
  for (const part of parts) {
    if (!part.subtotal) continue
    const rt = part.rate_type === 'reduced' ? 'reduced' : 'standard'
    const cur = merged.get(rt) || { rate_type: rt, percent: percentFor(rt), subtotal: 0 }
    cur.subtotal += part.subtotal
    merged.set(rt, cur)
  }
  const groups = ['standard', 'reduced'].filter((rt) => merged.has(rt)).map((rt) => {
    const g = merged.get(rt)
    return { ...g, tax_amount: calcTaxTotal(g.subtotal, g.percent, enabled, excluded).tax }
  })
  const tax = groups.reduce((n, g) => n + g.tax_amount, 0)
  const subtotal = groups.reduce((n, g) => n + g.subtotal, 0)
  return { groups, tax, total: excluded ? subtotal + tax : subtotal }
}

function taxBreakdownText(groups, included) {
  return (groups || []).map((g) => included
    ? `(${g.percent}%対象 ${formatYen(g.subtotal)} 内消費税${g.percent}% ${formatYen(g.tax_amount)})`
    : `${g.percent}%対象 ${formatYen(g.subtotal)} 消費税${g.percent}% ${formatYen(g.tax_amount)}`).join(' · ')
}

function parseAmount(text) {
  const digits = String(text || '').replace(/[^\d]/g, '')
  return digits ? Number(digits) : 0
}

function stockLabel(menu) {
  if (menu.stock === 0) return 'Habis'
  if (menu.stock > 0) return `Sisa ${menu.stock}`
  return 'Tersedia'
}


function ProductCard({ p, qty, onAdd, onRemove, maxQty = Infinity }) {
  const promo = promoForProduct(p, qty)
  const hasPromo = p.promo_enabled && p.promo_qty >= 2 && p.promo_price > 0 && p.promo_price < p.price * p.promo_qty
  return (
    <div className={qty > 0 ? 'shop-product shop-product--selected' : 'shop-product'}>
      <button type="button" className="shop-product-main" disabled={p.stock === 0 || qty >= maxQty} onClick={onAdd}>
        {p.image_url ? <img src={p.image_url} alt="" className="shop-product-img" /> : <span className="shop-product-placeholder">{p.name.charAt(0)}</span>}
        {qty > 0 && <span className="shop-product-badge">{qty}</span>}
        <strong className="shop-product-name">{p.name}</strong>
        <span className="shop-product-price">{formatYen(p.price)}</span>
        {hasPromo && (
          <span className="shop-product-promo">
            Promo {p.promo_qty} = {formatYen(p.promo_price)}
            {promo.discount > 0
              ? ` · hemat ${formatYen(promo.discount)}`
              : qty > 0 ? ` · tambah ${p.promo_qty - (qty % p.promo_qty)} lagi` : ''}
          </span>
        )}
        <span className="shop-product-stock">{p.stock === 0 ? 'Habis' : p.stock > 0 ? `Stok ${p.stock}` : 'Stok tersedia'}</span>
      </button>
      <div className="shop-stepper">
        <button type="button" aria-label={`Kurangi ${p.name}`} disabled={!qty} onClick={onRemove}>−</button>
        <strong>{qty || 0}</strong>
        <button type="button" aria-label={`Tambah ${p.name}`} disabled={p.stock === 0 || qty >= maxQty} onClick={onAdd}>+</button>
      </div>
    </div>
  )
}

export default function CashierPage() {
  const [auth, setAuth] = useState(loadStaffAuth)
  const [username, setUsername] = useState('')
  const [password, setPassword] = useState('')
  const [loggingIn, setLoggingIn] = useState(false)
  const [loginError, setLoginError] = useState('')

  const [tab, setTab] = useState('bills')
  const [maintenancePopup, setMaintenancePopup] = useState(null)
  const [maintenanceError, setMaintenanceError] = useState('')
  const [printerOpen, setPrinterOpen] = useState(false)
  const [printerConfirm, setPrinterConfirm] = useState(false)
  const [hodaiPeople, setHodaiPeople] = useState(1)
  const [hodaiPrice, setHodaiPrice] = useState('')
  const [hodaiCart, setHodaiCart] = useState({})
  const [hodaiPaid, setHodaiPaid] = useState('')
  const [hodaiActive, setHodaiActive] = useState([])
  const [hodaiMsg, setHodaiMsg] = useState('')
  const [hodaiBusy, setHodaiBusy] = useState(false)
  // Supermarket kecil: produk tanpa barcode, kasir mengetuk tombol.
  const [shopProducts, setShopProducts] = useState([])
  const [shopCategories, setShopCategories] = useState([])
  const [shopCategory, setShopCategory] = useState('all')
  const [shopCart, setShopCart] = useState({}) // product_id -> qty
  const [shopPaidText, setShopPaidText] = useState('')
  const [shopBusy, setShopBusy] = useState(false)
  // Konfirmasi ringkasan sebelum Toko/Tabehodai/Manual tercatat:
  // {kind, title, message, confirmLabel, payload?} atau null.
  const [saleConfirm, setSaleConfirm] = useState(null)
  const [shopMessage, setShopMessage] = useState('')
  const [shopError, setShopError] = useState('')
  const [quickName, setQuickName] = useState('')
  const [quickPrice, setQuickPrice] = useState('')
  const [quickQty, setQuickQty] = useState(1)
  const [bills, setBills] = useState([])
  const [billsReady, setBillsReady] = useState(false)
  const [settings, setSettings] = useState(null)
  const [tables, setTables] = useState([])
  const [menu, setMenu] = useState([])
  const [categories, setCategories] = useState([])
  const [loading, setLoading] = useState(false)
  const [loadError, setLoadError] = useState('')

  // Tagihan yang sedang dibuka + form bayar.
  const [billCodeInput, setBillCodeInput] = useState('')
  const [selectedBill, setSelectedBill] = useState(null)
  const [billError, setBillError] = useState('')
  const [openingBill, setOpeningBill] = useState(false)
  const [amountText, setAmountText] = useState('')
  const [paying, setPaying] = useState(false)
  const [payError, setPayError] = useState('')
  const [payConfirm, setPayConfirm] = useState(false)
  const [unlockConfirm, setUnlockConfirm] = useState(false)
  const [unlocking, setUnlocking] = useState(false)
  const [lastPayment, setLastPayment] = useState(null)
  const [lastReceipt, setLastReceipt] = useState(null)
  const [receiptNotice, setReceiptNotice] = useState('')
  const [companyTarget, setCompanyTarget] = useState(null)
  // Status bridge ESC/POS, sama maknanya dengan di KitchenPage:
  // 'unknown' | 'bridge' | 'browser' | 'off'.
  const [printerStatus, setPrinterStatus] = useState('unknown')

  const applyPrintResult = useCallback((result) => {
    if (!result) return
    setPrinterStatus(result.method === 'bridge' ? 'bridge' : 'browser')
  }, [])

  const refreshPrinterStatus = useCallback(async (gatesOn) => {
    if (!gatesOn) {
      setPrinterStatus('off')
      return
    }
    const status = await getBridgeStatus()
    setPrinterStatus(status.reachable && status.printer_connected ? 'bridge' : 'browser')
  }, [])
  // Bunyi: tersimpan per layar di localStorage kasir ini.
  const [muted, setMuted] = useState(
    () => localStorage.getItem('salira:cashier:sound_muted') === '1',
  )
  const mutedRef = useRef(muted)
  const seenOrderIdsRef = useRef(new Set())
  const billsLoadedOnceRef = useRef(false)
  const billCodeInputRef = useRef(null)

  // Kolom kode tagihan siap menerima scan barcode: fokus otomatis saat
  // tab Tagihan dibuka dan setelah pembayaran selesai (tagihan tertutup),
  // supaya kasir tidak perlu klik kolomnya dulu sebelum scan. Tidak
  // mencuri fokus saat tagihan sedang dibuka untuk dibayar.
  useEffect(() => {
    if (auth && tab === 'bills' && !selectedBill) {
      billCodeInputRef.current?.focus()
    }
  }, [auth, tab, selectedBill])

  // Saklar printer & laci (boleh diubah kasir dan admin). Draft diisi
  // dari settings saat pertama kali settings dimuat, supaya polling/SSE
  // tidak menimpa pilihan kasir yang sedang diubah.
  const [printerDraft, setPrinterDraft] = useState(null)
  const [savingPrinter, setSavingPrinter] = useState(false)
  const [printerMessage, setPrinterMessage] = useState('')

  // History.
  const [history, setHistory] = useState([])
  const [historyLoading, setHistoryLoading] = useState(false)
  const [historyError, setHistoryError] = useState('')
  const [historyTable, setHistoryTable] = useState('')
  const [historyFrom, setHistoryFrom] = useState('')
  const [historyTo, setHistoryTo] = useState('')
  // Filter lengkap (tanpa tombol hapus di Kasir): semua, hari, minggu
  // (Senin-Minggu), bulan, tahun, atau rentang tanggal.
  const [historyMode, setHistoryMode] = useState('semua')
  const [historyDay, setHistoryDay] = useState('')
  const [historyMonth, setHistoryMonth] = useState('')
  const [historyYear, setHistoryYear] = useState('')
  // Rekap history (cetak A4 / unduh PDF) mengikuti filter form saat
  // tombol ditekan; datanya diambil ulang dengan limit 500 supaya
  // batas 100 baris di layar tidak memotong rekap diam-diam.
  const [rekapLoading, setRekapLoading] = useState(null)
  const [historyOpen, setHistoryOpen] = useState({})
  const [shopSearch, setShopSearch] = useState('')
  const [hodaiSearch, setHodaiSearch] = useState('')
  const [hodaiCategory, setHodaiCategory] = useState('all')
  const [historySearch, setHistorySearch] = useState('')
  const [rekapMessage, setRekapMessage] = useState('')

  // Pesanan manual.
  const [manualTableId, setManualTableId] = useState('')
  const [manualSearch, setManualSearch] = useState('')
  const [manualCategoryId, setManualCategoryId] = useState('all')
  const [manualLines, setManualLines] = useState([])
  const [manualCartOpen, setManualCartOpen] = useState(false)
  const [sendToKitchen, setSendToKitchen] = useState(true)
  const [manualError, setManualError] = useState('')
  const [manualSuccess, setManualSuccess] = useState(null)
  const [creatingManual, setCreatingManual] = useState(false)
  const [modalMenu, setModalMenu] = useState(null)
  const [modalQty, setModalQty] = useState(1)
  const [modalNote, setModalNote] = useState('')
  const [modalSelections, setModalSelections] = useState({})
  // Modal varian yang sama dipakai pesanan manual dan Tambah Makanan.
  const [modalTarget, setModalTarget] = useState('manual') // 'manual' | 'billFood'

  // Edit Tagihan (koreksi item aktif) + barang toko di tagihan meja.
  // Semua perubahan tercatat di backend (item batal + corrections[])
  // dan jawaban API-nya adalah tagihan terbaru yang langsung dipakai.
  const [billNotice, setBillNotice] = useState('')
  const [correction, setCorrection] = useState(null) // {order, item}
  const [corrMenuId, setCorrMenuId] = useState('')
  const [corrQty, setCorrQty] = useState(1)
  const [corrSearch, setCorrSearch] = useState('')
  const [corrCategoryId, setCorrCategoryId] = useState('all')
  const [corrReason, setCorrReason] = useState('')
  const [corrBusy, setCorrBusy] = useState(false)
  const [corrError, setCorrError] = useState('')
  const [billShopOpen, setBillShopOpen] = useState(false)
  const [billShopLoading, setBillShopLoading] = useState(false)
  const [billShopSearch, setBillShopSearch] = useState('')
  const [billShopCategory, setBillShopCategory] = useState('all')
  // Pilihan barang toko untuk tagihan meja: product_id -> qty.
  // Banyak barang bisa dipilih sekaligus sebelum ditambah satu kali.
  const [billShopCart, setBillShopCart] = useState({})
  const [billShopBusy, setBillShopBusy] = useState(false)
  const [billShopError, setBillShopError] = useState('')
  const [billShopNotice, setBillShopNotice] = useState('')
  const [removeShopTarget, setRemoveShopTarget] = useState(null)
  const [removeShopReason, setRemoveShopReason] = useState('')
  const [removeShopBusy, setRemoveShopBusy] = useState(false)
  const [removeShopError, setRemoveShopError] = useState('')
  const [cancelBillOpen, setCancelBillOpen] = useState(false)
  const [cancelBillReason, setCancelBillReason] = useState('')
  const [cancelBillBusy, setCancelBillBusy] = useState(false)
  const [cancelBillError, setCancelBillError] = useState('')
  // Hapus item menu (void + audit) dan Tambah Makanan ke tagihan.
  const [deleteItemTarget, setDeleteItemTarget] = useState(null) // {order, item}
  const [deleteItemReason, setDeleteItemReason] = useState('')
  const [deleteItemNote, setDeleteItemNote] = useState('')
  const [deleteItemBusy, setDeleteItemBusy] = useState(false)
  const [deleteItemError, setDeleteItemError] = useState('')
  const [billFoodOpen, setBillFoodOpen] = useState(false)
  const [billFoodSearch, setBillFoodSearch] = useState('')
  const [billFoodCategoryId, setBillFoodCategoryId] = useState('all')
  // Baris Tambah Makanan: menu yang sama dengan varian berbeda
  // (Nasi Biasa vs Nasi Uduk) adalah baris terpisah.
  const [billFoodCart, setBillFoodCart] = useState([])
  const [billFoodBusy, setBillFoodBusy] = useState(false)
  const [billFoodError, setBillFoodError] = useState('')

  function handleAuthError(err) {
    if (err instanceof ApiError && err.status === 401) {
      clearStaffAuth()
      setAuth(null)
      setLoginError('Sesi habis atau token tidak valid. Login lagi.')
      return true
    }
    return false
  }

  const loadData = useCallback(async () => {
    setLoadError('')
    try {
      const [billsData, settingsData, tablesData, menuData, categoriesData] =
        await Promise.all([getBills(), getSettings(), getTables(), getMenu(), getCategories()])
      setBills(billsData)
      setBillsReady(true)
      setSettings(settingsData); try { localStorage.setItem('salira:contact', JSON.stringify({ phone: settingsData.restaurant_phone || '', address: settingsData.restaurant_address || '' })) } catch {}
      setTables(tablesData)
      setMenu(menuData)
      setCategories(categoriesData)
    } catch (err) {
      if (!handleAuthError(err)) setLoadError(err.message)
    }
    // handleAuthError didefinisikan di dalam komponen dan tidak stabil
    // antar-render; pemanggilan di sini aman karena hanya memakai
    // clearStaffAuth/setAuth/setLoginError yang stabil.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  function historyRange() {
    // Mode hari/minggu/bulan/tahun tanpa tanggal TIDAK berarti semua
    // history: pakai periode berjalan (hari/bulan/tahun ini, lokal).
    const now = new Date()
    const pad0 = (n) => String(n).padStart(2, '0')
    const today = `${now.getFullYear()}-${pad0(now.getMonth() + 1)}-${pad0(now.getDate())}`
    if (historyMode === 'hari') { const day = historyDay || today; return { from: day, to: day } }
    if (historyMode === 'minggu') {
      const d = new Date(`${historyDay || today}T00:00:00`)
      const day = (d.getDay() + 6) % 7
      const monday = new Date(d)
      monday.setDate(d.getDate() - day)
      const sunday = new Date(monday)
      sunday.setDate(monday.getDate() + 6)
      // Komponen tanggal lokal, bukan toISOString (UTC): di Jepang
      // (UTC+9) tengah malam lokal adalah hari UTC sebelumnya,
      // sehingga minggu Senin-Minggu bergeser jadi Minggu-Sabtu.
      const pad = (n) => String(n).padStart(2, '0')
      const fmt = (x) => `${x.getFullYear()}-${pad(x.getMonth() + 1)}-${pad(x.getDate())}`
      return { from: fmt(monday), to: fmt(sunday) }
    }
    if (historyMode === 'bulan') {
      const [y, m] = (historyMonth || today.slice(0, 7)).split('-').map(Number)
      const last = new Date(y, m, 0).getDate()
      const pad = (n) => String(n).padStart(2, '0')
      return { from: `${y}-${pad(m)}-01`, to: `${y}-${pad(m)}-${pad(last)}` }
    }
    if (historyMode === 'tahun') {
      const year = historyYear || String(now.getFullYear())
      return { from: `${year}-01-01`, to: `${year}-12-31` }
    }
    if (historyMode === 'rentang') return { from: historyFrom || undefined, to: historyTo || undefined }
    return {}
  }

  const loadHistoryData = useCallback(async () => {
    setHistoryError('')
    setHistoryLoading(true)
    try {
      const range = historyRange()
      const data = await getHistory({
        table: historyTable.trim() || undefined,
        from: range.from,
        to: range.to,
      })
      setHistory(data)
    } catch (err) {
      if (!handleAuthError(err)) setHistoryError(err.message)
    } finally {
      setHistoryLoading(false)
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [historyTable, historyFrom, historyTo, historyMode, historyDay, historyMonth, historyYear])

  // Cetak / unduh rekap dari filter form APA ADANYA saat tombol
  // ditekan (tidak harus menekan Tampilkan dulu), dengan data segar
  // limit 500. Tepat 500 baris berarti mungkin terpotong: rekap
  // tetap dibuat, tapi ada peringatan di dokumen dan di halaman.
  async function handleRecap(kind) {
    setHistoryError('')
    setRekapMessage('')
    setRekapLoading(kind)
    try {
      const range = historyRange()
      const rows = await getHistory({
        table: historyTable.trim() || undefined,
        from: range.from,
        to: range.to,
        limit: 500,
      })
      if (recapSalesRows(rows).length === 0) {
        setRekapMessage('Belum ada pembayaran untuk filter ini, tidak ada yang dicetak/diunduh.')
        return
      }
      const filter = {
        mode: historyMode,
        day: historyDay,
        month: historyMonth,
        year: historyYear,
        from: historyFrom,
        to: historyTo,
        table: historyTable,
      }
      const truncated = rows.length === 500
      const args = {
        rows,
        period: periodLabel(filter),
        slug: periodSlug(filter),
        printedBy: `${auth.user.username} (${auth.user.role})`,
        truncated,
      }
      if (kind === 'pdf') downloadRecapPdf(args)
      else if (kind === 'print-detail') {
        const details = {}
        for (const row of recapSalesRows(rows)) {
          try { details[row.payment_id] = (await getHistoryDetail(row.payment_id)).items } catch { details[row.payment_id] = [] }
        }
        printRecap({ ...args, details })
      } else printRecap(args)
      if (truncated) {
        setRekapMessage(
          'Rekap terpotong pada 500 pembayaran terbaru untuk filter ini. Persempit periode atau filter meja untuk rekap yang lengkap.',
        )
      }
    } catch (err) {
      if (!handleAuthError(err)) setHistoryError(err.message)
    } finally {
      setRekapLoading(null)
    }
  }

  useEffect(() => {
    if (!auth) return
    setLoading(true)
    loadData().finally(() => setLoading(false))
    const poll = window.setInterval(loadData, 30000)
    return () => window.clearInterval(poll)
  }, [auth, loadData])

  useEffect(() => {
    if (!auth) return
    const url = staffEventsUrl()
    if (!url) return
    const source = new EventSource(url)
    const onEvent = () => loadData()
    source.addEventListener('order_created', onEvent)
    source.addEventListener('order_status', onEvent)
    source.addEventListener('order_paid', onEvent)
    source.addEventListener('bill_updated', onEvent)
    source.addEventListener('table_cleared', onEvent)
    return () => source.close()
  }, [auth, loadData])

  // Status bridge diperiksa saat pengaturan dimuat/berubah.
  useEffect(() => {
    if (!auth || !settings) return
    void refreshPrinterStatus(
      Boolean(settings.printer_enabled && settings.cashier_printer_enabled),
    )
  }, [auth, settings, refreshPrinterStatus])

  useEffect(() => {
    if (auth && tab === 'history') loadHistoryData()
    if (auth && (tab === 'toko' || tab === 'tabehodai')) {
      Promise.all([getShopProducts(), getShopCategories()])
        .then(([products, cats]) => { setShopProducts(products); setShopCategories(cats) })
        .catch((err) => { if (!handleAuthError(err)) setShopError(err.message) })
    }
  }, [auth, tab, loadHistoryData])

  // Tagihan yang dipilih ikut segar kalau daftar tagihan berubah (SSE/poll):
  // kalau mejanya sudah lunas, pilihan dikosongkan.
  // Bunyi pesanan baru untuk kasir: tiap order yang benar-benar baru
  // di daftar tagihan dan routing-nya ke kasir (bukan hanya dapur),
  // kecuali pesanan manual yang dibuat kasir sendiri di layar ini.
  // Muat pertama setelah login hanya mencatat id yang sudah ada.
  useEffect(() => {
    if (!auth || !billsReady || !settings) return undefined
    const allOrders = bills.flatMap((b) => b.orders || [])
    if (!billsLoadedOnceRef.current) {
      allOrders.forEach((o) => seenOrderIdsRef.current.add(o.id))
      billsLoadedOnceRef.current = true
      // Antrian tiket: pesanan yang checkout saat layar Kasir tidak
      // terbuka (mis. sedang di Admin) tetap dicetak begitu Kasir
      // dibuka, urut dari yang paling lama. Yang sudah pernah
      // dicetak di perangkat ini tidak dicetak ulang.
      if (
        settings?.printer_enabled &&
        settings?.cashier_printer_enabled &&
        (settings?.ticket_print_mode || 'gabung') === 'gabung'
      ) {
        let printed = []
        try {
          printed = JSON.parse(localStorage.getItem('salira:printed-tickets') || '[]')
        } catch { printed = [] }
        const printedSet = new Set(printed)
        const queue = allOrders
          .filter(
            (o) =>
              !printedSet.has(o.id) &&
              o.routing_mode !== 'kasir' && !isTicketSuppressed(o) &&
              (o.status === 'baru' || o.status === 'dimasak') &&
              (o.items || []).some((item) => !isVoidedLine(item)),
          )
          .sort((a, b) => new Date(a.created_at) - new Date(b.created_at))
        // Cetak berurutan satu per satu; id baru dicatat sesudah
        // cetak berhasil, supaya kegagalan (bridge belum jalan
        // sesudah restart) dicoba lagi saat halaman dibuka lagi.
        void (async () => {
          for (const o of queue) {
            const result = await printKitchenTicket(o, { expectedRole: 'kasir', bridgeOnly: true })
            if (result?.ok && result.method === 'bridge') {
              printedSet.add(o.id)
              try {
                localStorage.setItem(
                  'salira:printed-tickets',
                  JSON.stringify([...printedSet].slice(-300)),
                )
              } catch { /* penyimpanan penuh: abaikan */ }
            }
          }
        })()
      }
      return undefined
    }
    const fresh = allOrders.filter(
      (o) =>
        !seenOrderIdsRef.current.has(o.id) &&
        o.routing_mode !== 'dapur' &&
        o.source !== 'kasir_manual',
    )
    // Tiket mode satu printer mencakup pesanan manual kasir juga,
    // jadi daftarnya dihitung sebelum id ditandai terlihat.
    const ticketFresh = allOrders.filter(
      (o) => !seenOrderIdsRef.current.has(o.id) && o.routing_mode !== 'kasir' && !isTicketSuppressed(o) &&
        (o.status === 'baru' || o.status === 'dimasak') &&
        (o.items || []).some((item) => !isVoidedLine(item)),
    )
    allOrders.forEach((o) => seenOrderIdsRef.current.add(o.id))
    if (fresh.length > 0) playOrderSound(mutedRef.current, 'kasir')
    // Mode satu printer: tiket pesanan dapur tercetak otomatis di
    // printer kasir begitu checkout, tanpa tombol. Laci tidak terbuka.
    if (
      settings?.printer_enabled &&
      settings?.cashier_printer_enabled &&
      (settings?.ticket_print_mode || 'gabung') === 'gabung'
    ) {
      ticketFresh.forEach((o) => {
        void printKitchenTicket(o, { expectedRole: 'kasir', bridgeOnly: true }).then((result) => {
          if (!result?.ok || result.method !== 'bridge') return
          try {
            const printed = JSON.parse(localStorage.getItem('salira:printed-tickets') || '[]')
            if (!printed.includes(o.id)) {
              printed.push(o.id)
              localStorage.setItem('salira:printed-tickets', JSON.stringify(printed.slice(-300)))
            }
          } catch { /* abaikan */ }
        })
      })
    }
    return undefined
  }, [bills, billsReady, auth, settings])

  useEffect(() => {
    if (!selectedBill) return
    const fresh = bills.find((b) => b.table_id === selectedBill.table_id)
    if (!fresh) setSelectedBill(null)
    else if (fresh !== selectedBill) setSelectedBill(fresh)
  }, [bills, selectedBill])

  const shopLines = useMemo(
    () => shopProducts.filter((p) => shopCart[p.id] > 0)
      .map((p) => {
        const promo = promoForProduct(p, shopCart[p.id])
        return { ...p, qty: shopCart[p.id], subtotal: promo.subtotal, gross_subtotal: promo.gross, promo_discount: promo.discount, promo_bundles: promo.bundles }
      }),
    [shopProducts, shopCart],
  )
  const shopSubtotal = shopLines.reduce((sum, l) => sum + l.subtotal, 0)
  const shopPromoDiscount = shopLines.reduce((sum, l) => sum + (l.promo_discount || 0), 0)
  const { groups: shopTaxGroups, tax: shopTax, total: shopTotal } = calcTaxGroups(
    shopLines.map((l) => ({ rate_type: l.tax_rate_type, subtotal: l.subtotal })), settings,
  )
  const shopPaid = parseAmount(shopPaidText)

  function shopAdd(product) {
    if (product.stock === 0) return
    setShopCart((prev) => {
      const next = (prev[product.id] || 0) + 1
      if (product.stock > 0 && next > product.stock) return prev
      return { ...prev, [product.id]: next }
    })
  }
  function shopSetQty(product, qty) {
    setShopCart((prev) => {
      const next = { ...prev }
      if (qty <= 0) delete next[product.id]
      else next[product.id] = product.stock > 0 ? Math.min(qty, product.stock) : qty
      return next
    })
  }
  function handleShopPay() {
    if (shopLines.length === 0 || shopBusy) return
    if (shopPaid < shopTotal) {
      setShopError(`Uang kurang ${formatYen(shopTotal - shopPaid)}.`)
      return
    }
    const lines = shopLines.map((l) => `${l.name} x ${l.qty} = ${formatYen(l.gross_subtotal)}${l.promo_discount ? `\nPromo ${l.name}: -${formatYen(l.promo_discount)}` : ''}`).join('\n')
    setSaleConfirm({
      kind: 'shop',
      title: 'Catat penjualan toko?',
      message: `${lines}\nTotal: ${formatYen(shopTotal)}\nDibayar: ${formatYen(shopPaid)}\nKembalian: ${formatYen(shopPaid - shopTotal)}`,
      confirmLabel: 'Ya, catat & bayar',
    })
  }
  async function confirmShopPay() {
    setSaleConfirm(null)
    setShopBusy(true); setShopError(''); setShopMessage('')
    try {
      const sale = await createShopSale(
        shopLines.map((l) => ({ product_id: l.id, qty: l.qty })), shopPaid, persistentIdemKey('shop'))
      // Sukses terkonfirmasi: kunci baru dibersihkan di sini.
      clearIdemKey('shop')
      if (settings?.printer_enabled && settings?.cashier_printer_enabled) {
        void printShopReceipt(sale, new Date().toLocaleString('id-ID'),
          { kickDrawer: Boolean(settings?.drawer_enabled) })
      }
      setShopMessage(`Penjualan toko ${sale.code} lunas. Total ${formatYen(sale.total)}, kembalian ${formatYen(sale.change)}.`)
      setShopCart({}); setShopPaidText('')
      setShopSearch(''); setShopCategory('all')
      setQuickName(''); setQuickPrice(''); setQuickQty(1)
      // Muat ulang produk terpisah: gagal muat ulang bukan gagal transaksi.
      try { setShopProducts(await getShopProducts()) } catch { /* transaksi sudah tercatat */ }
    } catch (err) {
      if (!handleAuthError(err)) setShopError(err.message)
    } finally { setShopBusy(false) }
  }

  const visibleBills = useMemo(
    () =>
      bills.filter((bill) =>
        (bill.orders || []).some((order) => order.routing_mode !== 'dapur') ||
        (bill.shop_items || []).some((item) => !isVoidedLine(item)),
      ),
    [bills],
  )

  const canManual = auth?.user?.role === 'kasir' || auth?.user?.role === 'admin'

  const filteredMenu = useMemo(() => {
    const q = manualSearch.trim().toLowerCase()
    // Semua: abjad menyeluruh A-Z; kategori dipilih: abjad dalam kategori itu.
    return menu.filter((item) => {
      if (manualCategoryId !== 'all' && item.category_id !== Number(manualCategoryId)) return false
      if (!q) return true
      return (
        item.name.toLowerCase().includes(q) ||
        (item.description || '').toLowerCase().includes(q)
      )
    }).sort((a, b) => a.name.localeCompare(b.name, 'id', { sensitivity: 'base' }) || a.id - b.id)
  }, [menu, manualCategoryId, manualSearch])

  const corrMenuOptions = useMemo(() => {
    const q = corrSearch.trim().toLowerCase()
    return menu.filter((item) => {
      if (corrCategoryId !== 'all' && item.category_id !== Number(corrCategoryId)) return false
      if (!q) return true
      return item.name.toLowerCase().includes(q) ||
        (item.description || '').toLowerCase().includes(q)
    }).sort((a, b) => a.name.localeCompare(b.name, 'id', { sensitivity: 'base' }) || a.id - b.id)
  }, [menu, corrCategoryId, corrSearch])

  const billFoodOptions = useMemo(() => {
    const q = billFoodSearch.trim().toLowerCase()
    return menu.filter((item) => {
      if (billFoodCategoryId !== 'all' && item.category_id !== Number(billFoodCategoryId)) return false
      if (!q) return true
      return item.name.toLowerCase().includes(q) ||
        (item.description || '').toLowerCase().includes(q)
    }).sort((a, b) => a.name.localeCompare(b.name, 'id', { sensitivity: 'base' }) || a.id - b.id)
  }, [menu, billFoodCategoryId, billFoodSearch])
  const billFoodCartLines = useMemo(
    () => billFoodCart.map((line) => ({ ...line, subtotal: line.unitPrice * line.qty })),
    [billFoodCart],
  )
  const billFoodCartQty = billFoodCartLines.reduce((sum, line) => sum + line.qty, 0)
  const billFoodCartSubtotal = billFoodCartLines.reduce((sum, line) => sum + line.subtotal, 0)

  const corrMenu = menu.find((item) => item.id === Number(corrMenuId)) || null
  const corrOldUnit = correction
    ? (correction.item.price_snapshot ?? correction.item.price ?? correction.item.unit_price ??
      (correction.item.qty ? Math.round(correction.item.subtotal / correction.item.qty) : correction.item.subtotal))
    : 0
  const corrOldSubtotal = correction ? Number(correction.item.subtotal || 0) : 0
  const corrNewSubtotal = corrMenu ? corrMenu.price * corrQty : 0
  const corrUnchanged = Boolean(correction && corrMenu &&
    correction.item.menu_id != null &&
    Number(corrMenuId) === Number(correction.item.menu_id) &&
    corrQty === correction.item.qty)

  const billShopOptions = useMemo(() => {
    const q = billShopSearch.trim().toLowerCase()
    return shopProducts.filter((product) =>
      (billShopCategory === 'all' || product.category_id === billShopCategory) &&
      product.name.toLowerCase().includes(q),
    ).sort((a, b) => a.name.localeCompare(b.name, 'id', { sensitivity: 'base' }) || a.id - b.id)
  }, [shopProducts, billShopCategory, billShopSearch])

  const billShopItems = (selectedBill?.shop_items || [])
  const billShopCartLines = useMemo(
    () => shopProducts
      .filter((product) => (billShopCart[product.id] || 0) > 0)
      .map((product) => {
        const qty = billShopCart[product.id]
        // Promo dihitung dari total produk yang sama di tagihan:
        // sudah ada 2 lalu tambah 1 harus langsung kena paket 3,
        // jadi harga tambahan = efektif sesudah - efektif sebelum.
        const existingQty = billShopItems
          .filter((item) => item.product_id === product.id && !isVoidedLine(item))
          .reduce((sum, item) => sum + Number(item.qty || 0), 0)
        const before = promoForProduct(product, existingQty)
        const after = promoForProduct(product, existingQty + qty)
        return {
          ...product,
          qty,
          subtotal: after.subtotal - before.subtotal,
          gross_subtotal: product.price * qty,
          promo_discount: after.discount - before.discount,
        }
      })
      .sort((a, b) => a.name.localeCompare(b.name, 'id', { sensitivity: 'base' }) || a.id - b.id),
    // billShopItems diturunkan dari selectedBill
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [shopProducts, billShopCart, selectedBill],
  )
  const billShopCartQty = billShopCartLines.reduce((sum, line) => sum + line.qty, 0)
  const billShopCartSubtotal = billShopCartLines.reduce((sum, line) => sum + line.subtotal, 0)
  const billShopSubtotal = billShopItems
    .filter((item) => !isVoidedLine(item))
    .reduce((sum, item) => sum + Number(item.subtotal || 0), 0)

  const manualSubtotal = useMemo(
    () => manualLines.reduce((sum, line) => sum + line.unitPrice * line.qty, 0),
    [manualLines],
  )

  // Preview bayar dihitung ulang di frontend dengan rumus yang sama
  // dengan backend, supaya kasir melihat angka final sebelum menekan
  // Bayar. Angka yang sah tetap jawaban backend setelah pembayaran.
  // Pajak hanya dari pengaturan Admin, sudah dihitung backend di
  // tagihan. Kasir tidak mengubah Tax per tagihan lagi.
  const payPreview = useMemo(() => {
    if (!selectedBill) return null
    const paid = parseAmount(amountText)
    return { taxAmount: selectedBill.tax_amount, total: selectedBill.total, paid, change: paid - selectedBill.total }
  }, [selectedBill, amountText])

  async function confirmUnlock() {
    if (!selectedBill || unlocking) return
    setUnlocking(true)
    try {
      await unlockTable(selectedBill.table_id)
      setSelectedBill({ ...selectedBill, finished: false })
      setUnlockConfirm(false)
      await loadData()
    } catch (err) {
      if (!handleAuthError(err)) setLoadError(err.message)
    } finally {
      setUnlocking(false)
    }
  }

  function openBill(bill) {
    setSelectedBill(bill)
    setBillError('')
    setBillNotice('')
    setPayError('')
    setLastPayment(null)
    setAmountText('')
  }

  // Tagihan terbaru dari jawaban koreksi/barang toko menggantikan
  // salinan di daftar DAN yang dipilih, supaya polling/SSE berikutnya
  // tidak menimpa dengan data lama. Uang dibayar dikosongkan karena
  // total berubah: kasir mengisi ulang / menekan Uang pas.
  function applyBill(bill, notice = '') {
    if (!bill) return
    setBills((prev) => {
      const index = prev.findIndex((b) => b.table_id === bill.table_id)
      if (index < 0) return [...prev, bill]
      const next = [...prev]
      next[index] = bill
      return next
    })
    setSelectedBill(bill)
    setAmountText('')
    setPayError('')
    if (notice) setBillNotice(notice)
  }

  function openCorrection(order, item) {
    setCorrection({ order, item })
    setCorrMenuId(item.menu_id != null ? String(item.menu_id) : '')
    setCorrQty(item.qty || 1)
    setCorrSearch('')
    setCorrCategoryId('all')
    setCorrReason('')
    setCorrError('')
  }

  async function confirmCorrection() {
    if (!correction || !corrMenu || corrBusy) return
    if (!corrReason.trim()) {
      setCorrError('Alasan koreksi wajib diisi.')
      return
    }
    const { order, item } = correction
    const idemKind = `bill-correct-${order.id}-${item.id}`
    setCorrBusy(true)
    setCorrError('')
    try {
      const bill = await correctOrderItem(order.id, item.id, {
        newMenuId: corrMenu.id,
        qty: corrQty,
        reason: corrReason.trim(),
        idemKey: persistentIdemKey(idemKind),
      })
      clearIdemKey(idemKind)
      setCorrection(null)
      applyBill(bill,
        `Tagihan diperbarui: ${item.name} × ${item.qty} menjadi ${corrMenu.name} × ${corrQty}. ` +
        `Total sekarang ${formatYen(bill.total)}. Isi uang dibayar lagi sesuai total baru.`)
    } catch (err) {
      if (!handleAuthError(err)) setCorrError(err.message)
    } finally {
      setCorrBusy(false)
    }
  }

  function openDeleteItem(order, item) {
    setDeleteItemTarget({ order, item })
    setDeleteItemReason('')
    setDeleteItemNote('')
    setDeleteItemError('')
  }

  async function confirmDeleteItem() {
    if (!deleteItemTarget || deleteItemBusy) return
    const reason = [deleteItemReason, deleteItemNote.trim()].filter(Boolean).join(' — ')
    if (!reason) {
      setDeleteItemError('Pilih alasan hapus dulu.')
      return
    }
    const { order, item } = deleteItemTarget
    const idemKind = `bill-delete-item-${order.id}-${item.id}`
    setDeleteItemBusy(true)
    setDeleteItemError('')
    try {
      const bill = await deleteOrderItem(order.id, item.id, {
        reason,
        idemKey: persistentIdemKey(idemKind),
      })
      clearIdemKey(idemKind)
      setDeleteItemTarget(null)
      applyBill(bill,
        `${item.name} × ${item.qty} dihapus dari tagihan, dapur diberi tahu. ` +
        `Total sekarang ${formatYen(bill.total)}. Isi uang dibayar lagi sesuai total baru.`)
    } catch (err) {
      if (!handleAuthError(err)) setDeleteItemError(err.message)
    } finally {
      setDeleteItemBusy(false)
    }
  }

  function openBillFoodPicker() {
    setBillFoodOpen(true)
    setBillFoodSearch('')
    setBillFoodCategoryId('all')
    setBillFoodCart([])
    setBillFoodError('')
  }

  function billFoodCap(item) {
    if (item.stock === 0) return 0
    if (item.stock < 0) return 99
    return item.stock
  }

  function billFoodQtyFor(item) {
    return billFoodCart
      .filter((line) => line.menuId === item.id)
      .reduce((sum, line) => sum + line.qty, 0)
  }

  function billFoodAdd(item) {
    if (billFoodBusy) return
    const cap = billFoodCap(item)
    if (cap <= 0 || billFoodQtyFor(item) >= cap) return
    setBillFoodError('')
    // Menu bervarian (termasuk grup Nasi: default Nasi Biasa, bisa
    // diganti Nasi Uduk +¥100) dipilih dulu di modal varian yang sama
    // dengan pesanan manual. Menu tanpa varian langsung masuk.
    if ((item.variants || []).length > 0) {
      openManualModal(item, 'billFood')
      return
    }
    const key = `${item.id}||`
    setBillFoodCart((prev) => {
      const existing = prev.find((line) => line.key === key)
      if (!existing) {
        return [...prev, {
          key, menuId: item.id, name: item.name, unitPrice: item.price,
          qty: 1, note: '', optionIds: [], optionLabels: [], stock: item.stock,
        }]
      }
      return prev.map((line) => (line.key === key ? { ...line, qty: line.qty + 1 } : line))
    })
  }

  function billFoodRemove(item) {
    if (billFoodBusy) return
    // Kurangi baris terakhir menu ini yang ditambahkan (ringkasan di
    // bawah menampilkan varian tiap baris, jadi terlihat yang berkurang).
    setBillFoodCart((prev) => {
      const index = prev.map((line) => line.menuId).lastIndexOf(item.id)
      if (index < 0) return prev
      return prev
        .map((line, i) => (i === index ? { ...line, qty: line.qty - 1 } : line))
        .filter((line) => line.qty > 0)
    })
    setBillFoodError('')
  }

  async function confirmAddBillFood() {
    if (!selectedBill || billFoodCartLines.length === 0 || billFoodBusy) return
    const lines = billFoodCartLines
    const items = lines.map((line) => ({
      menu_id: line.menuId,
      qty: line.qty,
      note: line.note || '',
      variant_option_ids: line.optionIds || [],
    })).sort((a, b) => a.menu_id - b.menu_id)
    const signature = items
      .map((item) => `${item.menu_id}:${item.qty}:${item.variant_option_ids.join('.')}:${item.note}`)
      .join(',')
    const idemKind = `bill-food-add-${selectedBill.table_id}-${signature}`
    setBillFoodBusy(true)
    setBillFoodError('')
    try {
      const bill = await addBillMenuItems(selectedBill.table_id, {
        items,
        idemKey: persistentIdemKey(idemKind),
      })
      clearIdemKey(idemKind)
      setBillFoodCart([])
      setBillFoodOpen(false)
      applyBill(bill,
        `${lines.length} jenis makanan (${billFoodCartQty} pcs, ${formatYen(billFoodCartSubtotal)}) ` +
        `masuk tagihan Meja ${bill.table_number}${TAMBAH_MAKANAN_KE_DAPUR ? ' dan dikirim ke dapur' : ''}. ` +
        `Total sekarang ${formatYen(bill.total)}. Isi uang dibayar lagi sesuai total baru.`)
      try { setMenu(await getMenu()) } catch { /* makanan sudah tercatat */ }
    } catch (err) {
      if (!handleAuthError(err)) setBillFoodError(err.message)
    } finally {
      setBillFoodBusy(false)
    }
  }

  function openBillShopPicker() {
    setBillShopOpen(true)
    setBillShopSearch('')
    setBillShopCategory('all')
    setBillShopCart({})
    setBillShopError('')
    setBillShopNotice('')
    setBillShopLoading(true)
    Promise.all([getShopProducts(), getShopCategories()])
      .then(([products, cats]) => { setShopProducts(products); setShopCategories(cats) })
      .catch((err) => { if (!handleAuthError(err)) setBillShopError(err.message) })
      .finally(() => setBillShopLoading(false))
  }

  // Batas qty pilihan: stok dikurangi barang yang sama yang sudah
  // aktif di tagihan meja ini. Stok tidak dilacak (-1) maks 99.
  function billShopCap(product) {
    if (product.stock === 0) return 0
    if (product.stock < 0) return 99
    const already = billShopItems
      .filter((item) => item.product_id === product.id && !isVoidedLine(item))
      .reduce((sum, item) => sum + Number(item.qty || 0), 0)
    return Math.max(0, product.stock - already)
  }

  function billShopAdd(product) {
    if (billShopBusy) return
    const cap = billShopCap(product)
    if (cap <= 0) return
    setBillShopCart((prev) => ({
      ...prev,
      [product.id]: Math.min(cap, (prev[product.id] || 0) + 1),
    }))
    setBillShopError('')
  }

  function billShopRemove(product) {
    if (billShopBusy) return
    setBillShopCart((prev) => {
      const qty = (prev[product.id] || 0) - 1
      const next = { ...prev }
      if (qty <= 0) delete next[product.id]
      else next[product.id] = qty
      return next
    })
    setBillShopError('')
  }

  async function confirmAddBillShop() {
    if (!selectedBill || billShopCartLines.length === 0 || billShopBusy) return
    const lines = billShopCartLines
    const items = lines
      .map((line) => ({ product_id: line.id, qty: line.qty }))
      .sort((a, b) => a.product_id - b.product_id)
    const itemCount = lines.reduce((sum, line) => sum + line.qty, 0)
    const subtotal = lines.reduce((sum, line) => sum + line.subtotal, 0)
    // Kunci anti-dobel mengikuti isi pilihan persis: klik ulang /
    // respons hilang dengan pilihan sama tidak menambah dua kali,
    // sedangkan pilihan yang diubah memakai kunci baru.
    const signature = items.map((item) => `${item.product_id}:${item.qty}`).join(',')
    const idemKind = `bill-shop-add-${selectedBill.table_id}-${signature}`
    setBillShopBusy(true)
    setBillShopError('')
    setBillShopNotice('')
    try {
      const bill = await addBillShopItems(selectedBill.table_id, {
        items,
        idemKey: persistentIdemKey(idemKind),
      })
      clearIdemKey(idemKind)
      setBillShopCart({})
      setBillShopOpen(false)
      applyBill(bill,
        `${lines.length} jenis barang toko (${itemCount} pcs, ${formatYen(subtotal)}) ` +
        `masuk tagihan Meja ${bill.table_number}. Total sekarang ${formatYen(bill.total)}. ` +
        'Isi uang dibayar lagi sesuai total baru.')
      try { setShopProducts(await getShopProducts()) } catch { /* barang sudah tercatat */ }
    } catch (err) {
      if (!handleAuthError(err)) setBillShopError(err.message)
    } finally {
      setBillShopBusy(false)
    }
  }

  function openRemoveShop(item) {
    setRemoveShopTarget(item)
    setRemoveShopReason('')
    setRemoveShopError('')
  }

  async function confirmRemoveShop() {
    if (!selectedBill || !removeShopTarget || removeShopBusy) return
    if (!removeShopReason.trim()) {
      setRemoveShopError('Alasan hapus wajib diisi.')
      return
    }
    const item = removeShopTarget
    const idemKind = `bill-shop-remove-${selectedBill.table_id}-${item.id}`
    setRemoveShopBusy(true)
    setRemoveShopError('')
    try {
      const bill = await removeBillShopItem(selectedBill.table_id, item.id, {
        reason: removeShopReason.trim(),
        idemKey: persistentIdemKey(idemKind),
      })
      clearIdemKey(idemKind)
      setRemoveShopTarget(null)
      applyBill(bill,
        `${item.name} × ${item.qty} dihapus dari tagihan. Total sekarang ${formatYen(bill.total)}. ` +
        'Isi uang dibayar lagi sesuai total baru.')
      try { setShopProducts(await getShopProducts()) } catch { /* penghapusan sudah tercatat */ }
    } catch (err) {
      if (!handleAuthError(err)) setRemoveShopError(err.message)
    } finally {
      setRemoveShopBusy(false)
    }
  }

  async function confirmCancelBill() {
    if (!selectedBill || cancelBillBusy) return
    if (!cancelBillReason.trim()) {
      setCancelBillError('Alasan batal wajib diisi.')
      return
    }
    const bill = selectedBill
    const idemKind = `bill-cancel-${bill.table_id}-${bill.bill_code}`
    setCancelBillBusy(true)
    setCancelBillError('')
    try {
      const result = await cancelBill(bill.table_id, {
        reason: cancelBillReason.trim(),
        idemKey: persistentIdemKey(idemKind),
        expectedTotal: bill.total,
      })
      clearIdemKey(idemKind)
      setCancelBillOpen(false)
      setCancelBillReason('')
      setSelectedBill(null)
      setAmountText('')
      setBillNotice(`Tagihan ${result.bill_code} Meja ${result.table_number} dibatalkan. Meja sudah terbuka dan dapur diberi tahu.`)
      await loadData()
      await loadHistoryData()
    } catch (err) {
      if (!handleAuthError(err)) setCancelBillError(err.message)
    } finally {
      setCancelBillBusy(false)
    }
  }

  async function openBillByCode(event) {
    event?.preventDefault()
    const code = billCodeInput.trim().toUpperCase()
    if (!code) return
    setOpeningBill(true)
    setBillError('')
    try {
      openBill(await getBillByCode(code))
      // Kosongkan supaya scan berikutnya tidak menempel di kode lama.
      setBillCodeInput('')
    } catch (err) {
      if (!handleAuthError(err)) {
        setBillError(err.message)
        // Pilih teks lama supaya scan ulang langsung menggantinya.
        billCodeInputRef.current?.select()
      }
    } finally {
      setOpeningBill(false)
    }
  }

  async function openBillByTable(tableId) {
    if (!tableId) return
    setOpeningBill(true)
    setBillError('')
    try {
      openBill(await getTableBill(Number(tableId)))
    } catch (err) {
      if (!handleAuthError(err)) setBillError(err.message)
    } finally {
      setOpeningBill(false)
    }
  }

  // Tombol Bayar hanya membuka popup konfirmasi; pembayaran beneran
  // jalan di confirmPay setelah kasir menekan "Bayar" di popup.
  async function handlePay() {
    if (!selectedBill || !payPreview || paying) return
    if (payPreview.paid < payPreview.total) {
      setPayError(
        `Uang kurang ${formatYen(payPreview.total - payPreview.paid)}. Total yang harus dibayar ${formatYen(payPreview.total)}.`,
      )
      return
    }
    setPayConfirm(true)
  }

  async function confirmPay() {
    if (!selectedBill || !payPreview || paying) return
    setPayConfirm(false)
    setPaying(true)
    setPayError('')
    try {
      const payload = {
        amount_paid: payPreview.paid,
        method: 'tunai',
        expected_total: payPreview.total,
        idempotency_key: persistentIdemKey('bill-pay'),
      }
      const payment = await payBillByCode(selectedBill.bill_code, payload)
      clearIdemKey('bill-pay')
    if (selectedBill) clearIdemKey(`bill-cancel-${selectedBill.table_id}-${selectedBill.bill_code}`)
      const billSnapshot = selectedBill
      const paymentTimeLabel = new Date().toLocaleString('id-ID')
      setLastPayment(payment)
      setLastReceipt({ bill: billSnapshot, payment, paymentTime: paymentTimeLabel })
      setReceiptNotice('')
      // Struk tercetak otomatis kalau saklar utama dan printer kasir
      // sama-sama ON; kalau tidak, kasir tetap bisa mencetak manual
      // dari tombol di panel sukses (yang menghormati saklar yang sama).
      if (!payment.duplicate && settings?.printer_enabled && settings?.cashier_printer_enabled) {
        void printReceipt(billSnapshot, payment, paymentTimeLabel, {
          kickDrawer: settings?.drawer_enabled !== false,
        }).then(applyPrintResult)
      }
      setSelectedBill(null)
      setAmountText('')
      await loadData()
      await loadHistoryData()
    } catch (err) {
      if (err instanceof ApiError && err.data?.shortfall != null) {
        setPayError(
          `Uang kurang ${formatYen(err.data.shortfall)}. Total yang harus dibayar ${formatYen(err.data.total)}.`,
        )
      } else if (!handleAuthError(err)) {
        setPayError(err.message)
      }
    } finally {
      setPaying(false)
    }
  }

  function toggleSound() {
    const next = !muted
    setMuted(next)
    mutedRef.current = next
    if (next) localStorage.setItem('salira:cashier:sound_muted', '1')
    else {
      localStorage.removeItem('salira:cashier:sound_muted')
      unlockSound()
      playOrderSound(false, 'kasir')
    }
  }

  function handlePrintReceipt() {
    if (!lastReceipt) return
    if (!(settings?.printer_enabled && settings?.cashier_printer_enabled)) {
      setReceiptNotice('Printer kasir nonaktif di pengaturan, struk tidak dicetak. Aktifkan dulu di Pengaturan (admin/kasir) kalau mau mencetak.')
      return
    }
    setReceiptNotice('')
    void printReceipt(lastReceipt.bill, lastReceipt.payment, lastReceipt.paymentTime, {
      manual: true,
      kickDrawer: false,
    }).then(applyPrintResult)
  }

  function handleLoginSubmit(event) {
    event.preventDefault()
    // Klik login membuka kunci suara browser untuk layar ini.
    unlockSound()
    event.preventDefault()
    setLoggingIn(true)
    setLoginError('')
    loginStaff({ username: username.trim(), password })
      .then((nextAuth) => {
        setAuth(nextAuth)
        setPassword('')
      })
      .catch((err) => setLoginError(err.message))
      .finally(() => setLoggingIn(false))
  }

  function handleLogout() {
    clearStaffAuth()
    // Sesi staf berikutnya tidak boleh mewarisi kunci anti-dobel transaksi
    // sebelumnya; transaksi berbeda bisa dikira duplikat transaksi lama.
    clearIdemKey('shop')
    clearIdemKey('tabehodai')
    clearIdemKey('manual')
    clearIdemKey('bill-pay')
    if (selectedBill) clearIdemKey(`bill-cancel-${selectedBill.table_id}-${selectedBill.bill_code}`)
    setAuth(null)
    setUsername(''); setPassword('')
    setTab('bills')
    setMaintenancePopup(null); setMaintenanceError(''); setPrinterOpen(false)
    // Toko + Produk Baru
    setShopCart({}); setShopPaidText(''); setShopCategory('all'); setShopSearch('')
    setShopMessage(''); setShopError(''); setSaleConfirm(null)
    setQuickName(''); setQuickPrice(''); setQuickQty(1)
    // Tabehodai
    setHodaiCart({}); setHodaiPeople(1); setHodaiPaid(''); setHodaiPrice('')
    setHodaiSearch(''); setHodaiCategory('all'); setHodaiMsg('')
    // Tagihan + bayar
    setBills([]); setBillsReady(false); setBillCodeInput(''); setSelectedBill(null)
    setBillError(''); setAmountText(''); setBillNotice('')
    setCorrection(null); setCorrError(''); setCorrReason('')
    setBillShopOpen(false); setBillShopProductId(null); setBillShopError(''); setBillShopNotice('')
    setRemoveShopTarget(null); setRemoveShopReason(''); setRemoveShopError('')
    setCancelBillOpen(false); setCancelBillReason(''); setCancelBillError('')
    setDeleteItemTarget(null); setDeleteItemReason(''); setDeleteItemNote(''); setDeleteItemError('')
    setBillFoodOpen(false); setBillFoodCart({}); setBillFoodError('')
    setPayError(''); setPayConfirm(false); setUnlockConfirm(false)
    setLastPayment(null); setLastReceipt(null); setReceiptNotice('')
    // Manual
    setManualLines([]); setManualTableId(''); setManualSearch(''); setManualCategoryId('all')
    setSendToKitchen(true); setManualCartOpen(false); setManualError(''); setManualSuccess(null)
    setModalMenu(null); setModalQty(1); setModalNote(''); setModalSelections({})
    // History + filter
    setHistory([]); setHistoryError(''); setHistoryTable(''); setHistoryFrom(''); setHistoryTo('')
    setHistoryMode('semua'); setHistoryDay(''); setHistoryMonth(''); setHistoryYear('')
    setHistoryOpen({}); setHistorySearch(''); setRekapMessage('')
    setPrinterDraft(null)
    setPrinterMessage('')
    setLoadError('')
    setLoginError('')
  }

  // Isi draft printer sekali saat settings pertama kali dimuat.
  useEffect(() => {
    if (settings && printerDraft === null) {
      setPrinterDraft({
        printer_enabled: settings.printer_enabled,
        drawer_enabled: settings.drawer_enabled,
        ticket_print_mode: settings.ticket_print_mode || 'gabung',
      })
    }
  }, [settings, printerDraft])

  function handleSavePrinter() {
    if (!printerDraft) return
    setPrinterConfirm(true)
  }

  async function confirmSavePrinter() {
    setPrinterConfirm(false)
    if (!printerDraft) return
    setSavingPrinter(true)
    setPrinterMessage('')
    try {
      const saved = await updatePrinterSettings(printerDraft)
      setSettings((prev) => ({ ...(prev || {}), ...saved }))
      setPrinterMessage('Saklar printer & laci disimpan.')
    } catch (err) {
      if (!handleAuthError(err)) setPrinterMessage(err.message)
    } finally {
      setSavingPrinter(false)
    }
  }

  // --- Pesanan manual: modal varian, sama polanya dengan pelanggan ---

  async function handleToggleStockHabis(item) {
    const habis = item.stock === 0
    try {
      await updateStock(item.id, habis ? -1 : 0)
      setMenu(await getMenu())
    } catch (err) { if (!handleAuthError(err)) setPrinterMessage(err.message) }
  }

  function openManualModal(item, target = 'manual') {
    if (item.stock === 0) return
    setModalTarget(target)
    setModalMenu(item)
    setModalQty(1)
    setModalNote('')
    const initial = {}
    for (const variant of item.variants || []) {
      if (variant.options.length > 1) initial[variant.id] = variant.options[0].id
      else initial[variant.id] = false
    }
    setModalSelections(initial)
    setManualError('')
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
        if (modalOptionIds().includes(option.id)) labels.push(`${variant.name}: ${option.name}`)
      }
    }
    return labels
  }

  // Batas qty modal: untuk Tambah Makanan, stok dikurangi yang sudah
  // ada di keranjang Tambah Makanan untuk menu yang sama.
  function modalMaxQty() {
    if (!modalMenu) return 99
    if (modalMenu.stock < 0) return 99
    if (modalTarget === 'billFood') {
      return Math.max(1, modalMenu.stock - billFoodQtyFor(modalMenu))
    }
    return Math.max(1, modalMenu.stock)
  }

  function addManualLine() {
    if (!modalMenu) return
    const optionIds = modalOptionIds()
    const note = modalNote.trim()
    const key = `${modalMenu.id}|${optionIds.join(',')}|${note}`
    const unitPrice = modalUnitPrice()
    if (modalTarget === 'billFood') {
      const qty = Math.min(modalQty, modalMaxQty())
      setBillFoodCart((prev) => {
        const existing = prev.find((line) => line.key === key)
        if (!existing) {
          return [...prev, {
            key, menuId: modalMenu.id, name: modalMenu.name, unitPrice,
            qty, note, optionIds, optionLabels: modalOptionLabels(), stock: modalMenu.stock,
          }]
        }
        return prev.map((line) => (line.key === key ? { ...line, qty: line.qty + qty } : line))
      })
      setModalMenu(null)
      return
    }
    setManualLines((prev) => {
      const existing = prev.find((l) => l.key === key)
      if (!existing) {
        return [
          ...prev,
          {
            key,
            menuId: modalMenu.id,
            name: modalMenu.name,
            unitPrice,
            qty: modalQty,
            note,
            optionIds,
            optionLabels: modalOptionLabels(),
            stock: modalMenu.stock,
          },
        ]
      }
      const max = modalMenu.stock >= 0 ? modalMenu.stock : 99
      return prev.map((l) =>
        l.key === key ? { ...l, qty: Math.min(max, l.qty + modalQty) } : l,
      )
    })
    setModalMenu(null)
  }

  function changeManualQty(key, delta) {
    setManualLines((prev) =>
      prev
        .map((line) => {
          if (line.key !== key) return line
          const max = line.stock >= 0 ? line.stock : 99
          return { ...line, qty: Math.max(0, Math.min(max, line.qty + delta)) }
        })
        .filter((line) => line.qty > 0),
    )
  }

  function submitManualOrder() {
    const tableId = Number(manualTableId)
    if (!tableId || manualLines.length === 0 || creatingManual) return
    const table = tables.find((tb) => tb.id === tableId)
    const lines = manualLines.map((l) => `${l.name} x ${l.qty} = ${formatYen(l.unitPrice * l.qty)}`).join('\n')
    setSaleConfirm({
      kind: 'manual',
      title: 'Buat pesanan manual?',
      message: `Meja ${table ? table.number : tableId}${sendToKitchen ? ' (dikirim ke dapur)' : ' (langsung siap dibayar)'}\n${lines}\nSubtotal: ${formatYen(manualSubtotal)} (pajak konsumsi dihitung server)`,
      confirmLabel: 'Ya, buat pesanan',
    })
  }
  async function confirmManualOrder() {
    const tableId = Number(manualTableId)
    if (!tableId || manualLines.length === 0 || creatingManual) return
    setSaleConfirm(null)
    setCreatingManual(true)
    setManualError('')
    setManualSuccess(null)
    try {
      const order = await createManualOrder({
        tableId,
        items: manualLines.map((line) => ({
          menu_id: line.menuId,
          qty: line.qty,
          note: line.note,
          variant_option_ids: line.optionIds,
        })),
        sendToKitchen,
        idemKey: persistentIdemKey('manual'),
      })
      clearIdemKey('manual')
      setManualSuccess(order)
      setManualLines([])
      setManualTableId('')
      setManualSearch('')
      setManualCategoryId('all')
      setSendToKitchen(true)
      setManualCartOpen(false)
      // Muat ulang terpisah: gagal muat ulang bukan gagal transaksi.
      try { await loadData(); setMenu(await getMenu()) } catch { /* pesanan sudah tercatat */ }
    } catch (err) {
      if (!handleAuthError(err)) setManualError(err.message)
    } finally {
      setCreatingManual(false)
    }
  }

  async function confirmTabehodai(payload) {
    setSaleConfirm(null)
    setHodaiBusy(true); setHodaiMsg('')
    try {
      const sale = await createTabehodai(payload.people, payload.paid, payload.price, payload.items, persistentIdemKey('tabehodai'))
      clearIdemKey('tabehodai')
      const fmt = (iso) => new Date(iso).toLocaleTimeString('id-ID', { hour: '2-digit', minute: '2-digit' })
      setHodaiMsg(`${sale.code}: ${sale.people} orang, mulai ${fmt(sale.started_at)}, selesai ${fmt(sale.ends_at)}. Kembalian ${formatYen(sale.change)}.`)
      if (settings?.printer_enabled && settings?.cashier_printer_enabled) {
        void printTabehodaiReceipt(sale, new Date().toLocaleString('id-ID'),
          { kickDrawer: Boolean(settings?.drawer_enabled) })
      }
      setHodaiPaid(''); setHodaiPeople(1); setHodaiCart({}); setHodaiPrice('')
      setHodaiSearch(''); setHodaiCategory('all')
      setSettings((prev) => ({ ...prev, tabehodai_price: payload.price }))
      getActiveTabehodai().then(setHodaiActive).catch(() => {})
      getShopProducts().then(setShopProducts).catch(() => {})
    } catch (err) { setHodaiMsg(err.message) } finally { setHodaiBusy(false) }
  }
  function confirmSale() {
    if (!saleConfirm) return
    if (saleConfirm.kind === 'shop') void confirmShopPay()
    else if (saleConfirm.kind === 'manual') void confirmManualOrder()
    else if (saleConfirm.kind === 'tabehodai') void confirmTabehodai(saleConfirm.payload)
  }

  if (!auth) {
    return (
      <div className="cashier-page">
        <header className="cashier-topbar">
          <div className="cashier-topbar-inner">
            <span className="cashier-brand">Salira</span>
            <StaffNavbar current="cashier" allowWhenLoggedOut />
          </div>
        </header>
        <main className="cashier-main cashier-main--narrow">
          <section className="cashier-login-card">
            <h1>Login Kasir</h1>
            <p className="cashier-muted">
              Masuk dengan akun kasir atau admin.
            </p>
            <form onSubmit={handleLoginSubmit}>
              <label className="cashier-field">
                <span>Username</span>
                <input
                  type="text"
                  autoComplete="username"
                  value={username}
                  onChange={(e) => setUsername(e.target.value)}
                  required
                />
              </label>
              <label className="cashier-field">
                <span>Password</span>
                <input
                  type="password"
                  autoComplete="current-password"
                  value={password}
                  onChange={(e) => setPassword(e.target.value)}
                  required
                />
              </label>
              {loginError && (
                <p className="cashier-alert cashier-alert--error" role="alert">
                  {loginError}
                </p>
              )}
              <button type="submit" className="cashier-login-button" disabled={loggingIn}>
                {loggingIn ? 'Masuk…' : 'Masuk'}
              </button>
            </form>
          </section>
        </main>
      </div>
    )
  }

  return (
    <div className="cashier-page" style={settings?.maintenance_mode ? { boxShadow: 'inset 0 0 0 6px #b3261e', minHeight: '100vh' } : undefined}>
      <header className="cashier-topbar">
        <div className="cashier-topbar-inner">
          <span className="cashier-brand">Salira</span>
          <StaffNavbar current="cashier" allowWhenLoggedOut />
          <div className="cashier-user">
            <span className="cashier-muted cashier-small">
              {auth.user.username} ({auth.user.role})
            </span>
            <button type="button" className="cashier-logout-button" onClick={toggleSound} aria-pressed={!muted}>
              {muted ? 'Suara: Mati' : 'Suara: Nyala'}
            </button>
            <button type="button" className="cashier-logout-button" onClick={handleLogout}>
              Keluar
            </button>
          </div>
        </div>
      </header>

      <main className="cashier-main">
        <div className="cashier-head" style={{ display: 'flex', alignItems: 'center', gap: 12, flexWrap: 'wrap' }}>
          <h1>Kasir</h1>
            <button type="button" title="Pelanggan bisa melihat menu, tapi tidak bisa memesan."
              style={{ marginLeft: 'auto', background: settings?.maintenance_mode ? '#8b1e24' : '#fff', color: settings?.maintenance_mode ? '#fff' : '#b3261e', border: '2px solid #b3261e', borderRadius: 999, padding: '6px 12px', fontWeight: 800, fontSize: 13, cursor: 'pointer', whiteSpace: 'nowrap' }}
              onClick={() => setMaintenancePopup(!settings?.maintenance_mode)}>
              Mode Perbaikan: {settings?.maintenance_mode ? 'MENYALA' : 'MATI'}
            </button>
        </div>

        {maintenancePopup !== null && (
          <div style={{ position: 'fixed', inset: 0, zIndex: 120, background: 'rgba(0,0,0,.45)', display: 'grid', placeItems: 'center', padding: 20 }} role="dialog" aria-modal="true">
            <div style={{ background: maintenancePopup ? '#8b1e24' : '#fff', color: maintenancePopup ? '#fff' : '#3d2314', borderRadius: 20, padding: 28, maxWidth: 420, textAlign: 'center', boxShadow: '0 20px 50px rgba(0,0,0,.35)' }}>
              <strong style={{ fontSize: 24 }}>{maintenancePopup ? 'Nyalakan Mode Perbaikan?' : 'Matikan Mode Perbaikan?'}</strong>
              <p>{maintenancePopup ? 'Pelanggan bisa melihat menu, tapi tidak bisa memesan.' : 'Pelanggan sudah bisa memesan lagi seperti biasa.'}</p>
              <div style={{ display: 'flex', gap: 12, justifyContent: 'center' }}>
                <button type="button" autoFocus onClick={() => setMaintenancePopup(null)} style={{ background: 'transparent', color: maintenancePopup ? '#fff' : '#8b1e24', border: `2px solid ${maintenancePopup ? '#fff' : '#8b1e24'}`, borderRadius: 999, padding: '10px 28px', fontWeight: 800, cursor: 'pointer' }}>Batal</button>
                <button type="button" onClick={async () => {
                  try {
                    await setMaintenanceMode(maintenancePopup)
                    setSettings((prev) => ({ ...prev, maintenance_mode: maintenancePopup }))
                    setMaintenancePopup(null)
                  } catch (err) { setMaintenancePopup(null); setMaintenanceError(err.message) }
                }} style={{ background: maintenancePopup ? '#fff' : '#8b1e24', color: maintenancePopup ? '#8b1e24' : '#fff', border: 'none', borderRadius: 999, padding: '10px 28px', fontWeight: 800, cursor: 'pointer' }}>{maintenancePopup ? 'Ya, Nyalakan' : 'Ya, Matikan'}</button>
              </div>
            </div>
          </div>
        )}
        <div className="cashier-tabs" role="tablist" aria-label="Bagian kasir">
          <button
            type="button"
            role="tab"
            aria-selected={tab === 'bills'}
            className={tab === 'bills' ? 'cashier-tab cashier-tab--active' : 'cashier-tab'}
            onClick={() => setTab('bills')}
          >
            Tagihan ({visibleBills.length})
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={tab === 'manual'}
            className={tab === 'manual' ? 'cashier-tab cashier-tab--active' : 'cashier-tab'}
            onClick={() => setTab('manual')}
          >
            Pesanan Manual
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={tab === 'toko'}
            className={tab === 'toko' ? 'cashier-tab cashier-tab--active' : 'cashier-tab'}
            onClick={() => setTab('toko')}
          >
            Toko
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={tab === 'tabehodai'}
            className={tab === 'tabehodai' ? 'cashier-tab cashier-tab--active' : 'cashier-tab'}
            onClick={() => { setTab('tabehodai'); getActiveTabehodai().then(setHodaiActive).catch(() => {}) }}
          >
            Tabehodai
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={tab === 'history'}
            className={tab === 'history' ? 'cashier-tab cashier-tab--active' : 'cashier-tab'}
            onClick={() => setTab('history')}
          >
            Riwayat
          </button>
        </div>

        {settings?.routing_mode === 'dapur' && (
          <p className="cashier-alert cashier-alert--warning" role="status">
            Pengiriman pesanan: Dapur saja. Pesanan baru tidak masuk kasir.
          </p>
        )}

        <section className="cashier-card" aria-label="Printer dan laci" style={{ padding: printerOpen ? undefined : '10px 16px' }}>
          <button
            type="button"
            onClick={() => setPrinterOpen((v) => !v)}
            aria-expanded={printerOpen}
            style={{ background: 'none', border: 'none', padding: '6px 0', font: 'inherit', fontWeight: 700, cursor: 'pointer', color: 'inherit' }}
          >
            {printerStatus === 'bridge'
              ? 'Printer siap'
              : printerStatus === 'browser'
                ? 'Printer lewat browser'
                : printerStatus === 'off'
                  ? 'Printer nonaktif'
                  : 'Memeriksa printer…'}
            {' · Pengaturan printer & laci '}{printerOpen ? '▴' : '▾'}
          </button>
          {printerOpen && (<>
          <p className="cashier-muted cashier-small">
            Saklar utama untuk semuanya. Kalau OFF, pembayaran tetap jalan,
            hanya tidak ada cetak dan laci tidak terbuka. Pengaturan lengkap
            (mode gabung/pisah, model printer) ada di Admin &gt; Pengaturan.
            Printer kasir: {settings?.cashier_printer_model || 'HS-KH80UL'} ({settings?.cashier_printer_width_mm || 80}mm,{' '}
            {settings?.cashier_printer_connection || 'usb'}). Status printer:{' '}
            {printerStatus === 'bridge'
              ? 'siap'
              : printerStatus === 'off'
                ? 'nonaktif'
                : printerStatus === 'browser'
                  ? 'lewat browser'
                  : 'memeriksa…'}
          </p>
          {printerDraft && (
            <div className="cashier-row-actions">
              <label className="cashier-check">
                <input
                  type="checkbox"
                  checked={printerDraft.printer_enabled}
                  onChange={(e) => setPrinterDraft({ ...printerDraft, printer_enabled: e.target.checked })}
                />
                Printer &amp; laci aktif
              </label>
              <label className="cashier-check">
                <input
                  type="checkbox"
                  checked={printerDraft.drawer_enabled}
                  onChange={(e) => setPrinterDraft({ ...printerDraft, drawer_enabled: e.target.checked })}
                />
                Laci aktif
              </label>
              <label className="cashier-field">
                <span>Tiket pesanan dapur dicetak di</span>
                <select
                  value={printerDraft.ticket_print_mode || 'gabung'}
                  onChange={(e) => setPrinterDraft({ ...printerDraft, ticket_print_mode: e.target.value })}
                >
                  <option value="gabung">Dapur + kasir satu printer (di kasir)</option>
                  <option value="dapur">Printer dapur sendiri</option>
                  <option value="kasir">Tidak dicetak, hanya struk kasir</option>
                </select>
              </label>
              <button type="button" onClick={handleSavePrinter} disabled={savingPrinter}>
                {savingPrinter ? 'Menyimpan…' : 'Simpan saklar'}
              </button>
            </div>
          )}
          {printerMessage && <p className="cashier-muted cashier-small">{printerMessage}</p>}
          </>)}
        </section>

        {loadError && (
          <div className="cashier-alert cashier-alert--error" role="alert">
            <p>{loadError}</p>
            <button type="button" onClick={loadData}>
              Coba lagi
            </button>
          </div>
        )}

        {tab === 'bills' && (
          <div className="cashier-bills-layout">
            <section className="cashier-card">
              <h2>Tagihan belum lunas</h2>
              <form className="cashier-code-form" onSubmit={openBillByCode}>
                <label className="cashier-field">
                  <span>Kode tagihan (scan barcode struk)</span>
                  <input
                    ref={billCodeInputRef}
                    type="text"
                    placeholder="Contoh: SLR-5-001"
                    value={billCodeInput}
                    onChange={(e) => setBillCodeInput(e.target.value)}
                  />
                </label>
                <button type="submit" disabled={openingBill || !billCodeInput.trim()}>
                  {openingBill ? 'Membuka…' : 'Buka tagihan'}
                </button>
              </form>
              <label className="cashier-field">
                <span>Atau pilih meja (kalau kertas struk hilang)</span>
                <select
                  value=""
                  onChange={(e) => openBillByTable(e.target.value)}
                  disabled={openingBill}
                >
                  <option value="">Pilih meja…</option>
                  {tables.map((t) => (
                    <option key={t.id} value={t.id}>
                      Meja {t.number} ({t.status})
                    </option>
                  ))}
                </select>
              </label>
              {billError && (
                <p className="cashier-alert cashier-alert--error" role="alert">
                  {billError}
                </p>
              )}
              {loading && bills.length === 0 && <p className="cashier-muted">Memuat tagihan…</p>}
              {!loading && visibleBills.length === 0 && (
                <p className="cashier-muted">Belum ada tagihan.</p>
              )}
              <ul className="cashier-bill-list">
                {visibleBills.map((bill) => (
                  <li key={bill.table_id}>
                    <button
                      type="button"
                      className={
                        selectedBill?.table_id === bill.table_id
                          ? 'cashier-bill-button cashier-bill-button--selected'
                          : 'cashier-bill-button'
                      }
                      onClick={() => openBill(bill)}
                    >
                      <span className="cashier-bill-main">
                        <strong>Meja {bill.table_number}</strong>
                        <span className="cashier-muted cashier-small">
                          {bill.bill_code} · {(bill.orders || []).length} pesanan
                          {bill.finished ? ' · Sudah selesai' : ''}
                        </span>
                      </span>
                      <strong>{formatYen(bill.total)}</strong>
                    </button>
                  </li>
                ))}
              </ul>
              <button type="button" className="cashier-refresh-button" onClick={loadData}>
                Muat ulang
              </button>
            </section>

            <section className="cashier-card">
              <h2>Detail tagihan</h2>
              {lastPayment && (
                <p className="cashier-alert cashier-alert--success" role="status">
                  Pembayaran berhasil: {lastPayment.bill_code} (Meja{' '}
                  {lastPayment.table_number}). Total {formatYen(lastPayment.total)},
                  dibayar {formatYen(lastPayment.amount_paid)}, kembalian{' '}
                  {formatYen(lastPayment.change)}. Meja sudah kosong.{' '}
                  {settings?.printer_enabled
                    ? 'Struk tercetak otomatis.'
                    : 'Printer & laci nonaktif — tidak ada cetak dan laci tidak terbuka.'}
                </p>
              )}
              {lastPayment && lastReceipt && (
                <div>
                  <button type="button" className="cashier-refresh-button" onClick={handlePrintReceipt}>
                    Cetak struk
                  </button>
                  <button
                    type="button"
                    className="cashier-refresh-button"
                    onClick={() => setCompanyTarget({
                      historyId: lastReceipt.payment.payment_id,
                      billCode: lastReceipt.bill.bill_code,
                      tableNumber: lastReceipt.bill.table_number,
                      total: lastReceipt.payment.total ?? lastReceipt.bill.total,
                      bill: lastReceipt.bill,
                      payment: lastReceipt.payment,
                      paymentTime: lastReceipt.paymentTime,
                    })}
                  >
                    Cetak Struk Perusahaan
                  </button>
                  {receiptNotice && (
                    <p className="cashier-muted cashier-small" role="status">
                      {receiptNotice}
                    </p>
                  )}
                </div>
              )}
              {!selectedBill ? (
                <p className="cashier-muted">
                  Pilih tagihan dari daftar, ketik kode struknya, atau pilih
                  nomor mejanya. Struk kertas tidak wajib; barcode hanya jalan
                  pintas.
                </p>
              ) : (
                <>
                  <p>
                    <strong>Meja {selectedBill.table_number}</strong> ·{' '}
                    {selectedBill.bill_code}
                  </p>
                  {billNotice && (
                    <p className="cashier-alert cashier-alert--success" role="status">
                      {billNotice}
                    </p>
                  )}
                  {selectedBill.finished && (
                    <>
                      <p className="cashier-alert cashier-alert--warning" role="status">
                        Pelanggan sudah Selesai &amp; Bayar di Kasir:
                        QR pelanggan terkunci, tetapi kasir tetap bisa
                        Tambah Makanan, Tambah Barang Toko, dan Edit
                        selama belum lunas, tanpa membuka kunci. Buka
                        kunci hanya kalau pelanggan mau pesan lagi
                        lewat QR.
                      </p>
                      <button
                        type="button"
                        className="cashier-refresh-button"
                        onClick={() => setUnlockConfirm(true)}
                      >
                        Buka kunci meja
                      </button>
                    </>
                  )}
                  <ul className="cashier-bill-items">
                    {(selectedBill.orders || []).map((order) => (
                      <li key={order.id} className="cashier-bill-order">
                        <div className="cashier-bill-order-head">
                          <strong>{order.bill_code}</strong>
                          <span className="cashier-muted cashier-small">
                            {statusLabel(order.status)}
                          </span>
                        </div>
                        <ul>
                          {(order.items || []).map((item) => {
                            const voided = isVoidedLine(item)
                            return (
                              <li key={item.id} className="cashier-bill-item">
                                <span className={voided ? 'bill-audit-voided' : undefined}>
                                  {item.name} × {item.qty} — {formatYen(item.subtotal)}
                                  {(item.variants || [])
                                    .map(variantLabel)
                                    .filter(Boolean)
                                    .map((label, labelIndex) => (
                                      <span
                                        key={`${label}-${labelIndex}`}
                                        className={isNasiUdukLabel(label)
                                          ? 'cashier-variant-uduk'
                                          : 'cashier-muted cashier-small'}
                                      >
                                        {' '}
                                        ({udukLabel(label)})
                                      </span>
                                    ))}
                                  {item.note ? ` (catatan: ${item.note})` : ''}
                                </span>
                                {voided ? (
                                  <span className="bill-audit-batal">Batal</span>
                                ) : (
                                  <span className="cashier-bill-item-actions">
                                    <button
                                      type="button"
                                      className="cashier-edit-bill-button"
                                      onClick={() => openCorrection(order, item)}
                                    >
                                      Edit
                                    </button>
                                    <button
                                      type="button"
                                      className="cashier-delete-item-button"
                                      onClick={() => openDeleteItem(order, item)}
                                    >
                                      Hapus
                                    </button>
                                  </span>
                                )}
                              </li>
                            )
                          })}
                        </ul>
                      </li>
                    ))}
                  </ul>
                  <div className="cashier-bill-shop">
                    <div className="cashier-bill-shop-head">
                      <h3>Makanan</h3>
                      <button
                        type="button"
                        className="cashier-edit-bill-button cashier-edit-bill-button--add"
                        onClick={openBillFoodPicker}
                      >
                        Tambah Makanan
                      </button>
                    </div>
                    <p className="cashier-muted cashier-small">
                      Makanan tambahan masuk dapur dan dibayar sekali bersama tagihan meja ini.
                    </p>
                  </div>
                  <div className="cashier-bill-shop">
                    <div className="cashier-bill-shop-head">
                      <h3>Barang Toko</h3>
                      <button
                        type="button"
                        className="cashier-edit-bill-button cashier-edit-bill-button--add"
                        onClick={openBillShopPicker}
                      >
                        Tambah Barang Toko
                      </button>
                    </div>
                    {billShopItems.length === 0 ? (
                      <p className="cashier-muted cashier-small">
                        Belum ada barang toko di tagihan ini. Barang yang
                        ditambahkan dibayar sekali bersama pesanan meja.
                      </p>
                    ) : (
                      <ul className="cashier-bill-shop-list">
                        {billShopItems.map((item) => {
                          const voided = isVoidedLine(item)
                          const unit = item.price_snapshot ?? item.price ?? item.unit_price ??
                            (item.qty ? Math.round(item.subtotal / item.qty) : item.subtotal)
                          return (
                            <li key={item.id ?? `${item.product_id}-${item.name}`} className="cashier-bill-item">
                              <span className={voided ? 'bill-audit-voided' : undefined}>
                                {item.name} × {item.qty} @ {formatYen(unit)} — {formatYen(item.subtotal)}
                              </span>
                              {voided ? (
                                <span className="bill-audit-batal">Batal</span>
                              ) : (
                                <button
                                  type="button"
                                  className="cashier-remove-button"
                                  disabled={item.id == null}
                                  onClick={() => openRemoveShop(item)}
                                >
                                  Hapus
                                </button>
                              )}
                            </li>
                          )
                        })}
                      </ul>
                    )}
                  </div>
                  <CorrectionsList corrections={selectedBill.corrections} />
                  <dl className="cashier-totals">
                    {billShopSubtotal > 0 && (
                      <div>
                        <dt>Barang toko (termasuk subtotal)</dt>
                        <dd>{formatYen(billShopSubtotal)}</dd>
                      </div>
                    )}
                    {(selectedBill.promo_lines || []).map((line, index) => (
                      <div key={index} className="cashier-promo-line">
                        <dt>Promo {line.name} ({line.bundles} paket × {line.promo_qty} = {formatYen(line.promo_price)})</dt>
                        <dd>-{formatYen(line.discount)}</dd>
                      </div>
                    ))}
                    <div>
                      <dt>Subtotal</dt>
                      <dd>{formatYen(selectedBill.subtotal)}</dd>
                    </div>
                    <div>
                      <dt>
                        Pajak konsumsi
                        {selectedBill.tax_enabled
                          ? `${selectedBill.tax_included ? ' (sudah termasuk di harga)' : ''}${(selectedBill.tax_breakdown || []).length > 1 ? ` — ${taxBreakdownText(selectedBill.tax_breakdown, selectedBill.tax_included)}` : ` ${(selectedBill.tax_breakdown?.[0]?.percent ?? selectedBill.tax_percent)}%`}`
                          : ' (tidak aktif)'}
                      </dt>
                      <dd>{formatYen(payPreview?.taxAmount || 0)}</dd>
                    </div>
                    <div className="cashier-totals-total">
                      <dt>Total yang harus dibayar</dt>
                      <dd>{formatYen(payPreview?.total || 0)}</dd>
                    </div>
                  </dl>


                  <label className="cashier-field">
                    <span>Uang dibayar (tunai, ¥)</span>
                    <input
                      type="text"
                      inputMode="numeric"
                      placeholder="Contoh: 50000"
                      value={amountText}
                      onChange={(e) => setAmountText(e.target.value)}
                    />
                  </label>
                  <div className="cashier-quick-amounts">
                    <button type="button" onClick={() => setAmountText(String(payPreview?.total || 0))}>
                      Uang pas
                    </button>
                    {[1000, 5000, 10000].map((amount) => (
                      <button key={amount} type="button" onClick={() => setAmountText(String(parseAmount(amountText) + amount))}>
                        {formatYen(amount)}
                      </button>
                    ))}
                  </div>
                  {payPreview && payPreview.paid > 0 && (
                    <p className="cashier-change">
                      Kembalian:{' '}
                      <strong>
                        {payPreview.change >= 0
                          ? formatYen(payPreview.change)
                          : `kurang ${formatYen(-payPreview.change)}`}
                      </strong>
                    </p>
                  )}
                  {payError && (
                    <p className="cashier-alert cashier-alert--error" role="alert">
                      {payError}
                    </p>
                  )}
                  <div className="cashier-bill-sticky-footer">
                    <div className="cashier-bill-sticky-summary">
                      <span>Subtotal {formatYen(selectedBill.subtotal)} · Pajak {formatYen(payPreview?.taxAmount || 0)}</span>
                      <strong>Total {formatYen(payPreview?.total || 0)}</strong>
                    </div>
                    <button
                      type="button"
                      className="cashier-pay-button"
                      disabled={paying || !payPreview || payPreview.paid <= 0}
                      onClick={handlePay}
                    >
                      {paying ? 'Menyimpan…' : `Bayar · ${formatYen(payPreview?.total || 0)}`}
                    </button>
                  </div>
                  <p className="cashier-muted cashier-small">
                    Pembayaran ini melunasi semua pesanan{billShopSubtotal > 0 ? ' dan barang toko' : ''} di meja ini
                    sekaligus.{settings?.printer_enabled
                      ? ''
                      : ' Printer & laci nonaktif: tidak ada cetak, laci tidak terbuka.'}
                  </p>
                  <div className="cashier-danger-zone">
                    <button
                      type="button"
                      className="cashier-danger-button"
                      disabled={paying || cancelBillBusy}
                      onClick={() => { setCancelBillReason(''); setCancelBillError(''); setCancelBillOpen(true) }}
                    >
                      Batalkan Tagihan
                    </button>
                    <span className="cashier-muted cashier-small">
                      Hanya untuk tagihan belum bayar. Dapur diberi tahu, meja terbuka, tercatat di History.
                    </span>
                  </div>
                </>
              )}
            </section>
          </div>
        )}

        {tab === 'manual' && (
          <div className="cashier-manual-layout">
            <section className="cashier-card">
              <h2>Pesanan manual</h2>
              {!canManual ? (
                <p className="cashier-alert cashier-alert--warning" role="status">
                  Kamu login sebagai {auth.user.role}. Pesanan manual hanya
                  bisa dibuat akun kasir (backend menolak admin). Login ulang
                  dengan akun kasir untuk memakai bagian ini.
                </p>
              ) : (
                <p className="cashier-muted">
                  Untuk pesanan dari buku kertas. Pilih meja, tambahkan menu
                  seperti di pelanggan, lalu kirim ke dapur atau langsung
                  siap dibayar.
                </p>
              )}
              {tables.length === 0 && (
                <p className="cashier-alert cashier-alert--warning" role="status">
                  Belum ada meja. Buat meja dulu di Admin tab Meja, baru pesanan
                  manual bisa dibuat.
                </p>
              )}
              <label className="cashier-field">
                <span>Meja</span>
                <select
                  value={manualTableId}
                  onChange={(e) => setManualTableId(e.target.value)}
                  disabled={!canManual}
                >
                  <option value="">Pilih meja…</option>
                  {tables.map((t) => (
                    <option key={t.id} value={t.id}>
                      Meja {t.number} ({t.status})
                    </option>
                  ))}
                </select>
              </label>
              <label className="cashier-field">
                <span>Cari menu</span>
                <input
                  type="search"
                  placeholder="Cari menu, mis. geprek…"
                  value={manualSearch}
                  onChange={(e) => setManualSearch(e.target.value)}
                  disabled={!canManual}
                />
              </label>
              <div className="cashier-category-pills">
                <button
                  type="button"
                  className={
                    manualCategoryId === 'all'
                      ? 'cashier-category-pill cashier-category-pill--active'
                      : 'cashier-category-pill'
                  }
                  onClick={() => setManualCategoryId('all')}
                  disabled={!canManual}
                >
                  Semua
                </button>
                {categories.map((cat) => (
                  <button
                    key={cat.id}
                    type="button"
                    className={
                      manualCategoryId === String(cat.id)
                        ? 'cashier-category-pill cashier-category-pill--active'
                        : 'cashier-category-pill'
                    }
                    onClick={() => setManualCategoryId(String(cat.id))}
                    disabled={!canManual}
                  >
                    {cat.name}
                  </button>
                ))}
              </div>
              {filteredMenu.length === 0 ? (
                <p className="cashier-muted">Menu tidak ditemukan untuk pilihan ini.</p>
              ) : (
                <div className="cashier-manual-grid">
                  {filteredMenu.map((item) => (
                    <div key={item.id} className="cashier-manual-card-wrap">
                    <button
                      type="button"
                      className="cashier-manual-card"
                      disabled={!canManual || item.stock === 0}
                      onClick={() => openManualModal(item)}
                    >
                      <img
                        className="cashier-manual-photo"
                        src={photoForMenu(item)}
                        alt=""
                        loading="lazy"
                      />
                      <span className="cashier-manual-name">{item.name}</span>
                      <span className="cashier-manual-meta">
                        {item.category} · {stockLabel(item)}
                      </span>
                      <span className="cashier-manual-price">
                        {formatYen(item.price)}
                      </span>
                    </button>
                    <button type="button" className={item.stock === 0 ? 'cashier-stock-toggle cashier-stock-toggle--tersedia' : 'cashier-stock-toggle'} onClick={() => handleToggleStockHabis(item)}>
                      {item.stock === 0 ? 'Tersedia lagi' : 'Stok Habis'}
                    </button>
                    </div>
                  ))}
                </div>
              )}
            </section>

            <section className={`cashier-card cashier-manual-cart${manualCartOpen ? ' cashier-manual-cart--open' : ''}`}>
              <h2>Item pesanan manual</h2>
              <button type="button" className="cashier-manual-cart-close" onClick={() => setManualCartOpen(false)}>Tutup keranjang</button>
              {manualSuccess && (
                <p className="cashier-alert cashier-alert--success" role="status">
                  Pesanan manual {manualSuccess.bill_code} terkirim (
                  {manualSuccess.status === 'siap'
                    ? 'langsung siap dibayar'
                    : 'dikirim ke dapur'}
                  ). Totalnya {formatYen(manualSuccess.total)}.
                </p>
              )}
              {manualLines.length === 0 ? (
                <p className="cashier-muted">
                  Belum ada item. Klik menu di sebelah kiri untuk menambahkannya.
                </p>
              ) : (
                <>
                  <ul className="cashier-cart-list">
                    {manualLines.map((line) => (
                      <li key={line.key} className="cashier-cart-line">
                        <div>
                          <strong>{line.name}</strong>
                          {line.optionLabels.map((label, labelIndex) => (
                            <span
                              key={`${label}-${labelIndex}`}
                              className={isNasiUdukLabel(label)
                                ? 'cashier-variant-uduk'
                                : 'cashier-muted cashier-small'}
                            >
                              {' '}
                              ({udukLabel(label)})
                            </span>
                          ))}
                          {line.note && (
                            <span className="cashier-muted cashier-small"> Catatan: {line.note}</span>
                          )}
                          <span className="cashier-cart-price">
                            {formatYen(line.unitPrice)} × {line.qty} ={' '}
                            {formatYen(line.unitPrice * line.qty)}
                          </span>
                        </div>
                        <div className="cashier-cart-actions">
                          <button type="button" onClick={() => changeManualQty(line.key, -1)} aria-label={`Kurangi ${line.name}`}>
                            −
                          </button>
                          <span>{line.qty}</span>
                          <button type="button" onClick={() => changeManualQty(line.key, 1)} aria-label={`Tambah ${line.name}`}>
                            +
                          </button>
                          <button
                            type="button"
                            className="cashier-remove-button"
                            onClick={() =>
                              setManualLines((prev) => prev.filter((l) => l.key !== line.key))
                            }
                          >
                            Hapus
                          </button>
                        </div>
                      </li>
                    ))}
                  </ul>
                  <p>
                    Subtotal <strong>{formatYen(manualSubtotal)}</strong>
                  </p>
                  <p className="cashier-muted cashier-small">
                    Pajak konsumsi dihitung server saat pesanan dibuat, sesuai pengaturan.
                  </p>
                </>
              )}
              <label className="cashier-check">
                <input
                  type="checkbox"
                  checked={sendToKitchen}
                  onChange={(e) => setSendToKitchen(e.target.checked)}
                  disabled={!canManual}
                />
                <span>Kirim ke dapur (kalau dimatikan, pesanan langsung siap dibayar)</span>
              </label>
              {manualError && (
                <p className="cashier-alert cashier-alert--error" role="alert">
                  {manualError}
                </p>
              )}
              <button
                type="button"
                className="cashier-pay-button"
                disabled={!canManual || !manualTableId || manualLines.length === 0 || creatingManual}
                onClick={submitManualOrder}
              >
                {creatingManual ? 'Menyimpan…' : 'Buat pesanan manual'}
              </button>
            </section>
            {manualLines.length > 0 && !manualCartOpen && (
              <button type="button" className="cashier-manual-cart-bar" onClick={() => setManualCartOpen(true)}>
                Lihat keranjang · {manualLines.reduce((n, l) => n + l.qty, 0)} item · {formatYen(manualSubtotal)}
              </button>
            )}
          </div>
        )}


        {tab === 'tabehodai' && (() => {
          const price = hodaiPrice === '' ? (settings?.tabehodai_price ?? 2000) : Number(hodaiPrice || 0)
          const extrasLines = shopProducts.filter((p) => hodaiCart[p.id] > 0)
            .map((p) => ({ ...p, qty: hodaiCart[p.id], ...promoForProduct(p, hodaiCart[p.id]) }))
          const extras = extrasLines.reduce((n, p) => n + p.subtotal, 0)
          const extrasPromo = extrasLines.reduce((n, p) => n + (p.discount || 0), 0)
          // Tabehodai sendiri tanpa pajak (keputusan lama); yang
          // kena pajak hanya extras toko, tarifnya masing-masing.
          const { groups: hodaiTaxGroups, tax, total: extrasTotal } = calcTaxGroups(
            extrasLines.map((p) => ({ rate_type: p.tax_rate_type, subtotal: p.subtotal })),
            settings,
          )
          const total = hodaiPeople * price + extrasTotal
          const taxIncluded = settings?.tax_excluded === false
          return (
          <section className="cashier-card" aria-label="Tabehodai">
            <h2>Tabehodai — 90 menit</h2>
            <p className="cashier-muted">Tanpa meja. Tabehodai tanpa pajak, barang toko tambahan kena tarifnya masing-masing. Bayar sekali, satu struk.</p>
            <div className="cashier-cart-actions" style={{ fontSize: 20 }}>
              <button type="button" onClick={() => setHodaiPeople(Math.max(1, hodaiPeople - 1))}>−</button>
              <strong>{hodaiPeople} orang</strong>
              <button type="button" onClick={() => setHodaiPeople(Math.min(100, hodaiPeople + 1))}>+</button>
            </div>
            <label className="cashier-field">
              <span>Harga per orang (yen)</span>
              <input type="number" inputMode="numeric" value={hodaiPrice} onChange={(e) => setHodaiPrice(e.target.value)} placeholder={String(settings?.tabehodai_price ?? 2000)} />
            </label>
            <h3>Tambahan Barang Toko</h3>
            <label className="cashier-field"><span>Cari barang</span>
              <input type="search" value={hodaiSearch} onChange={(e) => setHodaiSearch(e.target.value)} placeholder="Ketik nama barang" />
            </label>
            <div className="cashier-row-actions">
              <button type="button" className={hodaiCategory === 'all' ? 'cashier-tab cashier-tab--active' : 'cashier-tab'} onClick={() => setHodaiCategory('all')}>Semua</button>
              {shopCategories.map((c) => (
                <button key={c.id} type="button" className={hodaiCategory === c.id ? 'cashier-tab cashier-tab--active' : 'cashier-tab'} onClick={() => setHodaiCategory(c.id)}>{c.name}</button>
              ))}
            </div>
            <div className="shop-grid">
              {shopProducts
                .filter((p) => (hodaiCategory === 'all' || p.category_id === hodaiCategory) && p.name.toLowerCase().includes(hodaiSearch.trim().toLowerCase()))
                .sort((a, b) => a.name.localeCompare(b.name, 'id', { sensitivity: 'base' }) || a.id - b.id)
                .map((p) => (
                  <ProductCard key={p.id} p={p} qty={hodaiCart[p.id] || 0}
                    onAdd={() => setHodaiCart((prev) => ({ ...prev, [p.id]: (prev[p.id] || 0) + 1 }))}
                    onRemove={() => setHodaiCart((prev) => ({ ...prev, [p.id]: Math.max(0, (prev[p.id] || 0) - 1) }))} />
                ))}
            </div>
            {extrasLines.length > 0 && (
              <ul className="cashier-cart-list">
                {extrasLines.map((p) => (
                  <li key={p.id} className="cashier-cart-line">
                    <span>{p.name} x {p.qty}{p.discount ? ` · promo -${formatYen(p.discount)}` : ''}</span>
                    <strong>{formatYen(p.subtotal)}</strong>
                    <button type="button" onClick={() => setHodaiCart((prev) => ({ ...prev, [p.id]: Math.max(0, (prev[p.id] || 0) - 1) }))}>−</button>
                  </li>
                ))}
              </ul>
            )}
            <p>Tabehodai {formatYen(hodaiPeople * price)}{extras > 0 ? ` + barang ${formatYen(extras)}${extrasPromo ? ` (promo -${formatYen(extrasPromo)})` : ''}` : ''}{tax > 0 ? (taxIncluded ? ` (pajak konsumsi di dalam harga ${formatYen(tax)})` : ` + pajak konsumsi ${formatYen(tax)}`) : ''}</p>
            <p>Total <strong>{formatYen(total)}</strong></p>
            <label className="cashier-field">
              <span>Uang dibayar (yen)</span>
              <input type="number" inputMode="numeric" value={hodaiPaid} onChange={(e) => setHodaiPaid(e.target.value)} placeholder={String(total)} />
            </label>
            <div className="cashier-quick-amounts">
              <button type="button" onClick={() => setHodaiPaid(String(total))}>Uang pas</button>
              {[1000, 5000, 10000].map((a) => <button key={a} type="button" onClick={() => setHodaiPaid(String((Number(hodaiPaid) || 0) + a))}>{formatYen(a)}</button>)}
            </div>
            {hodaiPaid !== '' && Number(hodaiPaid) >= total && (
              <p>Kembalian <strong>{formatYen(Number(hodaiPaid) - total)}</strong></p>
            )}
            {hodaiPaid !== '' && Number(hodaiPaid) < total && (
              <p className="cashier-alert cashier-alert--warning">Uang kurang {formatYen(total - Number(hodaiPaid))}</p>
            )}
            {hodaiMsg && <p className="cashier-alert cashier-alert--success" role="status">{hodaiMsg}</p>}
            <button type="button" className="cashier-pay-button cashier-sticky-pay" disabled={hodaiBusy}
              onClick={() => {
                // Uang kosong TIDAK dianggap uang pas: wajib isi
                // nominal atau tekan tombol Uang Pas dulu.
                if (hodaiPaid === '') { setHodaiMsg('Isi uang dibayar dulu, atau tekan Uang Pas.'); return }
                if (Number(hodaiPaid) < total) { setHodaiMsg(`Uang kurang ${formatYen(total - Number(hodaiPaid))}.`); return }
                const items = extrasLines.map((p) => ({ product_id: p.id, qty: p.qty }))
                const extraLines = extrasLines.map((p) => `${p.name} x ${p.qty} = ${formatYen(p.gross)}${p.discount ? `\nPromo ${p.name}: -${formatYen(p.discount)}` : ''}`).join('\n')
                setSaleConfirm({
                  kind: 'tabehodai',
                  title: 'Catat tabehodai?',
                  message: `${hodaiPeople} orang x ${formatYen(price)} = ${formatYen(hodaiPeople * price)}${extraLines ? `\n${extraLines}` : ''}${tax > 0 ? `\nPajak konsumsi${taxIncluded ? ' (di dalam harga)' : ''}: ${formatYen(tax)}${hodaiTaxGroups.length > 1 ? ` (${taxBreakdownText(hodaiTaxGroups, taxIncluded)})` : ''}` : ''}\nTotal: ${formatYen(total)}\nDibayar: ${formatYen(Number(hodaiPaid))}\nKembalian: ${formatYen(Number(hodaiPaid) - total)}`,
                  confirmLabel: 'Ya, catat & bayar',
                  payload: { people: hodaiPeople, paid: Number(hodaiPaid), price, items },
                })
              }}>
              {hodaiBusy ? 'Menyimpan…' : 'Daftar & Bayar Tabehodai'}
            </button>
            <h3>Sedang berjalan</h3>
            {hodaiActive.length === 0 ? <p className="cashier-muted">Tidak ada tabehodai berjalan.</p> : (
              <ul className="cashier-cart-list">
                {hodaiActive.map((s) => {
                  const sisa = Math.max(0, Math.round((new Date(s.ends_at) - Date.now()) / 60000))
                  return <li key={s.id} className="cashier-cart-line"><span>{s.code} · {s.people} orang</span><strong>selesai {new Date(s.ends_at).toLocaleTimeString('id-ID', { hour: '2-digit', minute: '2-digit' })} (sisa {sisa} menit)</strong></li>
                })}
              </ul>
            )}
          </section>
          )
        })()}

        {tab === 'toko' && (
          <section className="cashier-card" aria-label="Supermarket kecil">
            <h2>Toko — Supermarket Kecil</h2>
            <p className="cashier-muted cashier-small">
              Ketuk produk yang sudah diambil pelanggan.
            </p>
            <div className="cashier-row-actions">
              <button type="button" className={shopCategory === 'all' ? 'cashier-tab cashier-tab--active' : 'cashier-tab'} onClick={() => setShopCategory('all')}>Semua</button>
              {shopCategories.map((c) => (
                <button key={c.id} type="button" className={shopCategory === c.id ? 'cashier-tab cashier-tab--active' : 'cashier-tab'} onClick={() => setShopCategory(c.id)}>{c.name}</button>
              ))}
            </div>
            <label className="cashier-field"><span>Cari barang</span>
              <input type="search" value={shopSearch} onChange={(e) => setShopSearch(e.target.value)} placeholder="Ketik nama barang" />
            </label>
            <div className="shop-grid">
              {shopProducts
                .filter((p) => (shopCategory === 'all' || p.category_id === shopCategory) && p.name.toLowerCase().includes(shopSearch.trim().toLowerCase()))
                .sort((a, b) => a.name.localeCompare(b.name, 'id', { sensitivity: 'base' }) || a.id - b.id)
                .map((p) => (
                  <ProductCard key={p.id} p={p} qty={shopCart[p.id] || 0}
                    onAdd={() => shopAdd(p)}
                    onRemove={() => { const line = shopLines.find((l) => l.id === p.id); if (line) shopSetQty(line, line.qty - 1) }} />
                ))}
            </div>
            {shopProducts.length === 0 && <p className="cashier-muted">Belum ada produk toko aktif.</p>}
            <h3>Produk Baru</h3>
            <p className="cashier-muted cashier-small">Barang baru datang dan belum terdaftar? Ketik nama dan harga, langsung masuk keranjang dan terdaftar jadi produk toko.</p>
            <label className="cashier-field">
              <span>Nama barang</span>
              <input type="text" list="salira-shop-names" value={quickName} onChange={(e) => {
                setQuickName(e.target.value)
                const found = shopProducts.find((p) => p.name.toLowerCase() === e.target.value.toLowerCase())
                if (found) setQuickPrice(String(found.price))
              }} placeholder="Ketik nama, saran muncul sendiri" />
              <datalist id="salira-shop-names">
                {shopProducts.map((p) => <option key={p.id} value={p.name} />)}
              </datalist>
            </label>
            <label className="cashier-field">
              <span>Harga (yen)</span>
              <input type="number" inputMode="numeric" value={quickPrice} onChange={(e) => setQuickPrice(e.target.value)} placeholder="Contoh: 500" />
            </label>
            <div className="cashier-cart-actions">
              <button type="button" onClick={() => setQuickQty(Math.max(1, quickQty - 1))}>−</button>
              <strong>{quickQty} pcs</strong>
              <button type="button" onClick={() => setQuickQty(quickQty + 1)}>+</button>
            </div>
            <button type="button" disabled={!quickName.trim() || quickPrice === ''}
              onClick={async () => {
                try {
                  const product = await quickCreateShopProduct(quickName.trim(), Number(quickPrice))
                  setShopProducts((prev) => {
                    const rest = prev.filter((p) => p.id !== product.id)
                    return [...rest, { ...product, category_id: product.category_id ?? 'baru', image_url: '', tax_rate_type: product.tax_rate_type || 'reduced' }]
                  })
                  setShopCart((prev) => ({ ...prev, [product.id]: (prev[product.id] || 0) + quickQty }))
                  setQuickName(''); setQuickPrice(''); setQuickQty(1)
                } catch (err) { setShopError(err.message) }
              }}>
              Masukkan ke Keranjang
            </button>
            <h3>Keranjang</h3>
            {shopLines.length === 0 && <p className="cashier-muted">Keranjang kosong.</p>}
            <ul className="cashier-history-list">
              {shopLines.map((l) => (
                <li key={l.id} className="cashier-history-row">
                  <div className="cashier-history-head">
                    <strong>{l.name}</strong>
                    <span>{formatYen(l.price)} x {l.qty}{l.promo_discount ? ` · promo -${formatYen(l.promo_discount)}` : ''}</span>
                    <span>{formatYen(l.subtotal)}</span>
                  </div>
                  <div className="cashier-row-actions">
                    <button type="button" onClick={() => shopSetQty(l, l.qty - 1)}>-</button>
                    <button type="button" onClick={() => shopAdd(l)}>+</button>
                    <button type="button" onClick={() => shopSetQty(l, 0)}>Hapus</button>
                  </div>
                </li>
              ))}
            </ul>
            <p>{shopPromoDiscount > 0 ? <>Promo <strong>-{formatYen(shopPromoDiscount)}</strong> · </> : null}Subtotal {formatYen(shopSubtotal)} · Pajak konsumsi{settings?.tax_excluded === false ? ' (di dalam harga)' : ''} {formatYen(shopTax)}{shopTaxGroups.length > 1 ? ` (${taxBreakdownText(shopTaxGroups, settings?.tax_excluded === false)})` : ''} · <strong>Total {formatYen(shopTotal)}</strong></p>
            <label className="cashier-field">
              <span>Uang tunai diterima (yen)</span>
              <input type="text" inputMode="numeric" placeholder="Contoh: 2000" value={shopPaidText} onChange={(e) => setShopPaidText(e.target.value)} />
            </label>
            <div className="cashier-quick-amounts">
              <button type="button" onClick={() => setShopPaidText(String(shopTotal))}>Uang pas</button>
              {[1000, 5000, 10000].map((a) => <button key={a} type="button" onClick={() => setShopPaidText(String(parseAmount(shopPaidText) + a))}>{formatYen(a)}</button>)}
            </div>
            {shopPaid > 0 && shopPaid >= shopTotal && <p>Kembalian {formatYen(shopPaid - shopTotal)}</p>}
            {shopPaid > 0 && shopPaid < shopTotal && <p className="cashier-alert cashier-alert--error">Kurang {formatYen(shopTotal - shopPaid)}</p>}
            <button type="button" className="cashier-pay-button cashier-sticky-pay" disabled={shopBusy || shopLines.length === 0} onClick={handleShopPay}>
              {shopBusy ? 'Memproses…' : 'Bayar Tunai & Cetak Struk'}
            </button>
            {shopMessage && <p role="status">{shopMessage}</p>}
            {shopError && <p className="cashier-alert cashier-alert--error" role="alert">{shopError}</p>}
          </section>
        )}

        {tab === 'history' && (
          <section className="cashier-card">
            <h2>Riwayat pembayaran</h2>
            <p className="cashier-muted cashier-small">
              Hapus riwayat hanya bisa di Admin.</p>
            <form
              className="cashier-history-filters"
              onSubmit={(e) => {
                e.preventDefault()
                loadHistoryData()
              }}
            >
              <label className="cashier-field">
                <span>Periode</span>
                <select value={historyMode} onChange={(e) => setHistoryMode(e.target.value)}>
                  <option value="semua">Semua</option>
                  <option value="hari">Hari / tanggal</option>
                  <option value="minggu">Minggu (Senin-Minggu)</option>
                  <option value="bulan">Bulan</option>
                  <option value="tahun">Tahun</option>
                  <option value="rentang">Rentang tanggal</option>
                </select>
              </label>
              {(historyMode === 'hari' || historyMode === 'minggu') && (
                <label className="cashier-field">
                  <span>Tanggal</span>
                  <input type="date" value={historyDay} onChange={(e) => setHistoryDay(e.target.value)} />
                </label>
              )}
              {historyMode === 'bulan' && (
                <label className="cashier-field">
                  <span>Bulan</span>
                  <input type="month" value={historyMonth} onChange={(e) => setHistoryMonth(e.target.value)} />
                </label>
              )}
              {historyMode === 'tahun' && (
                <label className="cashier-field">
                  <span>Tahun</span>
                  <input type="number" min="2000" max="2100" value={historyYear} onChange={(e) => setHistoryYear(e.target.value)} placeholder="2026" />
                </label>
              )}
              {historyMode === 'rentang' && (
                <>
                  <label className="cashier-field">
                    <span>Dari tanggal</span>
                    <input type="date" value={historyFrom} onChange={(e) => setHistoryFrom(e.target.value)} />
                  </label>
                  <label className="cashier-field">
                    <span>Sampai tanggal</span>
                    <input type="date" value={historyTo} onChange={(e) => setHistoryTo(e.target.value)} />
                  </label>
                </>
              )}
              <label className="cashier-field">
                <span>Nomor meja (kosong = semua)</span>
                <input
                  type="text"
                  inputMode="numeric"
                  placeholder="Contoh: 5"
                  value={historyTable}
                  onChange={(e) => setHistoryTable(e.target.value)}
                />
              </label>
              <button type="submit" disabled={historyLoading}>
                {historyLoading ? 'Memuat…' : 'Tampilkan'}
              </button>
              <button
                type="button"
                disabled={rekapLoading !== null}
                onClick={() => handleRecap('print')}
              >
                {rekapLoading === 'print' ? 'Menyiapkan…' : 'Cetak rekap'}
              </button>
              <button
                type="button"
                disabled={rekapLoading !== null}
                onClick={() => handleRecap('print-detail')}
              >
                {rekapLoading === 'print-detail' ? 'Menyiapkan…' : 'Cetak rekap lengkap'}
              </button>
              <button
                type="button"
                disabled={rekapLoading !== null}
                onClick={() => handleRecap('pdf')}
              >
                {rekapLoading === 'pdf' ? 'Menyiapkan…' : 'Unduh PDF'}
              </button>
            </form>
            {rekapMessage && (
              <p className="cashier-alert" role="status">
                {rekapMessage}
              </p>
            )}
            {historyError && (
              <p className="cashier-alert cashier-alert--error" role="alert">
                {historyError}
              </p>
            )}
            {historyLoading && history.length === 0 && <p className="cashier-muted">Memuat riwayat…</p>}
            {!historyLoading && history.length === 0 && (
              <p className="cashier-muted">Belum ada pembayaran untuk filter ini.</p>
            )}
            <label className="cashier-field"><span>Cari nomor / kode</span>
              <input type="search" value={historySearch} onChange={(e) => setHistorySearch(e.target.value)} placeholder="Contoh: SLR-1" />
            </label>
            <ul className="cashier-history-list">
              {history.filter((row) => row.bill_code.toLowerCase().includes(historySearch.trim().toLowerCase())).map((row) => (
                <li key={row.payment_id} className="cashier-history-row">
                  <div className="cashier-history-head">
                    <strong>{row.bill_code}</strong>
                    <span>{row.source === 'toko' ? 'Toko' : row.source === 'tabehodai' ? 'Tabehodai' : row.source === 'batal' ? `Batal · Meja ${row.table_number}` : `Meja ${row.table_number}`}{row.corrected ? ' · Terkoreksi' : ''}</span>
                    <span>{row.source === 'batal' ? 'Dibatalkan' : formatYen(row.total)}</span>
                  </div>
                  <span className="cashier-muted cashier-small">
                    {new Date(row.created_at).toLocaleString('id-ID')} · Kasir: {row.cashier} ·{' '}
                    Dibayar {formatYen(row.amount_paid)} · Kembalian{' '}
                    {formatYen(row.change_amount)} · Pajak konsumsi {row.tax_percent}%{' '}
                    {formatYen(row.tax_amount)}{row.promo_discount ? ` · Promo -${formatYen(row.promo_discount)}` : ''}
                  </span>
                  {row.tax_note && (
                    <span className="cashier-muted cashier-small">{row.source === 'batal' ? 'Alasan batal' : 'Catatan pajak'}: {row.tax_note}</span>
                  )}
                  <button type="button" onClick={async () => {
                    if (historyOpen[row.payment_id]) { setHistoryOpen((prev) => ({ ...prev, [row.payment_id]: null })); return }
                    try { const d = await getHistoryDetail(row.payment_id); setHistoryOpen((prev) => ({ ...prev, [row.payment_id]: d })) }
                    catch (err) { setHistoryOpen((prev) => ({ ...prev, [row.payment_id]: { items: [{ name: err.message, qty: 0, price: 0, subtotal: 0 }], corrections: [] } })) }
                  }}>{historyOpen[row.payment_id] ? 'Tutup isi pesanan ▴' : 'Lihat isi pesanan ▾'}</button>
                  {historyOpen[row.payment_id] && (
                    <HistoryDetailView detail={historyOpen[row.payment_id]} />
                  )}
                  {row.source !== 'batal' && (
                    <button
                      type="button"
                      onClick={() => setCompanyTarget({
                        historyId: row.payment_id,
                        billCode: row.bill_code,
                        tableNumber: row.table_number,
                        total: row.total,
                        row,
                      })}
                    >
                      Cetak Struk Perusahaan
                    </button>
                  )}
                </li>
              ))}
            </ul>
          </section>
        )}
      </main>
      {companyTarget && (
        <CompanyReceiptDialog
          target={companyTarget}
          printerOff={!(settings?.printer_enabled && settings?.cashier_printer_enabled)}
          onClose={() => setCompanyTarget(null)}
          onDone={(result, name) => {
            applyPrintResult(result)
            setReceiptNotice(`Struk perusahaan ${name} tercetak, laci tidak dibuka.`)
          }}
        />
      )}

      {modalMenu && (
        <div
          className={`cashier-modal-overlay${modalTarget === 'billFood' ? ' cashier-modal-overlay--top' : ''}`}
          onClick={() => setModalMenu(null)}
        >
          <div
            className="cashier-modal"
            role="dialog"
            aria-modal="true"
            aria-label={`Tambah ${modalMenu.name}`}
            onClick={(e) => e.stopPropagation()}
          >
            <div className="cashier-modal-head">
              <h2>{modalMenu.name}</h2>
              <button type="button" className="cashier-modal-close" onClick={() => setModalMenu(null)} aria-label="Tutup">
                ×
              </button>
            </div>
            <p className="cashier-muted">{modalMenu.description}</p>
            {(modalMenu.variants || []).map((variant) => (
              <fieldset key={variant.id} className="cashier-variant-group">
                <legend>{variant.name}</legend>
                {variant.options.length === 1 ? (
                  <label className="cashier-variant-option">
                    <input
                      type="checkbox"
                      checked={modalSelections[variant.id] === true}
                      onChange={(e) =>
                        setModalSelections((prev) => ({ ...prev, [variant.id]: e.target.checked }))
                      }
                    />
                    <span>
                      {variant.options[0].name}
                      {variant.options[0].price_delta > 0 &&
                        ` (+${formatYen(variant.options[0].price_delta)})`}
                    </span>
                  </label>
                ) : (
                  variant.options.map((option) => (
                    <label key={option.id} className="cashier-variant-option">
                      <input
                        type="radio"
                        name={`variant-${variant.id}`}
                        checked={modalSelections[variant.id] === option.id}
                        onChange={() =>
                          setModalSelections((prev) => ({ ...prev, [variant.id]: option.id }))
                        }
                      />
                      <span>
                        {option.name}
                        {option.price_delta > 0 &&
                          ` (+${formatYen(option.price_delta)})`}
                      </span>
                    </label>
                  ))
                )}
              </fieldset>
            ))}
            <label className="cashier-field">
              <span>Catatan untuk item ini (opsional)</span>
              <input
                type="text"
                placeholder={notePlaceholder(modalMenu)}
                value={modalNote}
                maxLength={200}
                onChange={(e) => setModalNote(e.target.value)}
              />
            </label>
            <div className="cashier-modal-foot">
              <div className="cashier-qty-stepper">
                <button
                  type="button"
                  aria-label="Kurangi jumlah"
                  disabled={modalQty <= 1}
                  onClick={() => setModalQty((q) => Math.max(1, q - 1))}
                >
                  −
                </button>
                <span>{modalQty}</span>
                <button
                  type="button"
                  aria-label="Tambah jumlah"
                  disabled={modalQty >= modalMaxQty()}
                  onClick={() => setModalQty((q) => Math.min(modalMaxQty(), q + 1))}
                >
                  +
                </button>
              </div>
              <button type="button" className="cashier-pay-button" onClick={addManualLine}>
                Tambah · {formatYen(modalUnitPrice() * modalQty)}
              </button>
            </div>
          </div>
        </div>
      )}
      {correction && (
        <div className="cashier-modal-overlay cashier-modal-overlay--wide" onClick={() => { if (!corrBusy) setCorrection(null) }}>
          <div
            className="cashier-modal cashier-modal--wide"
            role="dialog"
            aria-modal="true"
            aria-label="Edit Tagihan"
            onClick={(e) => e.stopPropagation()}
          >
            <div className="cashier-modal-head">
              <h2>Edit Tagihan</h2>
              <button type="button" className="cashier-modal-close" disabled={corrBusy} onClick={() => setCorrection(null)} aria-label="Tutup">
                ×
              </button>
            </div>
            <div className="cashier-modal-scroll">
            <p className="cashier-muted">
              Item lama menjadi <strong>Batal</strong> (dicoret, tetap tercatat
              untuk audit) dan diganti item pilihan di bawah ini.
            </p>
            <div className="cashier-correction-preview">
              <div>
                <span>Harga lama</span>
                <strong>
                  {correction.item.name} × {correction.item.qty} @ {formatYen(corrOldUnit)} = {formatYen(corrOldSubtotal)}
                </strong>
                {(correction.item.variants || []).map(variantLabel).filter(Boolean).length > 0 && (
                  <span className="cashier-muted cashier-small">
                    Varian lama ({(correction.item.variants || []).map(variantLabel).filter(Boolean).join(', ')})
                    tidak ikut ke item pengganti.
                  </span>
                )}
                {correction.item.note && (
                  <span className="cashier-muted cashier-small">Catatan lama: {correction.item.note}</span>
                )}
              </div>
              <div>
                <span>Harga baru</span>
                <strong>
                  {corrMenu
                    ? `${corrMenu.name} × ${corrQty} @ ${formatYen(corrMenu.price)} = ${formatYen(corrNewSubtotal)}`
                    : 'Pilih menu pengganti dulu'}
                </strong>
              </div>
              <div>
                <span>Selisih</span>
                <strong className={corrMenu && corrNewSubtotal - corrOldSubtotal !== 0 ? 'cashier-correction-diff' : undefined}>
                  {corrMenu ? signedYen(corrNewSubtotal - corrOldSubtotal) : '—'}
                </strong>
              </div>
            </div>
            <label className="cashier-field">
              <span>Cari menu pengganti</span>
              <input
                type="search"
                placeholder="Cari menu, mis. geprek…"
                value={corrSearch}
                onChange={(e) => setCorrSearch(e.target.value)}
              />
            </label>
            <div className="cashier-category-pills">
              <button
                type="button"
                className={corrCategoryId === 'all' ? 'cashier-category-pill cashier-category-pill--active' : 'cashier-category-pill'}
                onClick={() => setCorrCategoryId('all')}
              >
                Semua
              </button>
              {categories.map((cat) => (
                <button
                  key={cat.id}
                  type="button"
                  className={corrCategoryId === String(cat.id) ? 'cashier-category-pill cashier-category-pill--active' : 'cashier-category-pill'}
                  onClick={() => setCorrCategoryId(String(cat.id))}
                >
                  {cat.name}
                </button>
              ))}
            </div>
            {corrMenuOptions.length === 0 ? (
              <p className="cashier-muted">Menu tidak ditemukan untuk pilihan ini.</p>
            ) : (
              <div className="cashier-manual-grid cashier-correction-grid">
                {corrMenuOptions.map((item) => (
                  <button
                    key={item.id}
                    type="button"
                    className={Number(corrMenuId) === item.id
                      ? 'cashier-manual-card cashier-manual-card--selected'
                      : 'cashier-manual-card'}
                    disabled={item.stock === 0 && Number(correction.item.menu_id) !== item.id}
                    aria-pressed={Number(corrMenuId) === item.id}
                    onClick={() => setCorrMenuId(String(item.id))}
                  >
                    <img className="cashier-manual-photo" src={photoForMenu(item)} alt="" loading="lazy" />
                    <span className="cashier-manual-name">{item.name}</span>
                    <span className="cashier-manual-meta">{item.category} · {stockLabel(item)}</span>
                    <span className="cashier-manual-price">{formatYen(item.price)}</span>
                  </button>
                ))}
              </div>
            )}
            <label className="cashier-field">
              <span>Alasan koreksi (wajib)</span>
              <input
                type="text"
                placeholder="Contoh: pelanggan ganti menu / salah input"
                value={corrReason}
                maxLength={200}
                onChange={(e) => setCorrReason(e.target.value)}
              />
            </label>
            {corrUnchanged && (
              <p className="cashier-muted cashier-small">
                Menu dan jumlah sama dengan item lama, belum ada yang berubah.
              </p>
            )}
            {corrError && (
              <p className="cashier-alert cashier-alert--error" role="alert">{corrError}</p>
            )}
            </div>
            <div className="cashier-modal-foot">
              <div className="cashier-qty-stepper" aria-label="Jumlah item pengganti">
                <button type="button" aria-label="Kurangi jumlah" disabled={corrQty <= 1 || corrBusy} onClick={() => setCorrQty((q) => Math.max(1, q - 1))}>
                  −
                </button>
                <span>{corrQty}</span>
                <button type="button" aria-label="Tambah jumlah" disabled={corrQty >= 99 || corrBusy} onClick={() => setCorrQty((q) => Math.min(99, q + 1))}>
                  +
                </button>
              </div>
              <button type="button" className="cashier-cancel-button" disabled={corrBusy} onClick={() => setCorrection(null)}>
                Batal
              </button>
              <button
                type="button"
                className="cashier-pay-button"
                disabled={corrBusy || !corrMenu || !corrReason.trim() || corrUnchanged}
                onClick={confirmCorrection}
              >
                {corrBusy ? 'Menyimpan…' : `Simpan Koreksi · ${signedYen(corrNewSubtotal - corrOldSubtotal)}`}
              </button>
            </div>
          </div>
        </div>
      )}


      {deleteItemTarget && (
        <div className="cashier-modal-overlay" onClick={() => { if (!deleteItemBusy) setDeleteItemTarget(null) }}>
          <div className="cashier-modal" role="dialog" aria-modal="true" aria-label="Hapus item dari tagihan" onClick={(e) => e.stopPropagation()}>
            <div className="cashier-modal-head">
              <h2>Hapus Item?</h2>
              <button type="button" className="cashier-modal-close" disabled={deleteItemBusy} onClick={() => setDeleteItemTarget(null)} aria-label="Tutup">×</button>
            </div>
            <p>
              <strong>{deleteItemTarget.item.name} × {deleteItemTarget.item.qty}</strong>{' '}
              ({formatYen(deleteItemTarget.item.subtotal)}) dihapus dari tagihan.
              Item menjadi Batal dan tetap tercatat untuk audit, dapur diberi tahu,
              total dihitung ulang.
            </p>
            <div className="cashier-reason-chips" role="group" aria-label="Alasan hapus">
              {['Salah input', 'Tamu batal', 'Stok habis', 'Sudah disajikan lain'].map((reason) => (
                <button
                  key={reason}
                  type="button"
                  className={deleteItemReason === reason ? 'cashier-category-pill cashier-category-pill--active' : 'cashier-category-pill'}
                  aria-pressed={deleteItemReason === reason}
                  onClick={() => { setDeleteItemReason(reason); setDeleteItemError('') }}
                >
                  {reason}
                </button>
              ))}
            </div>
            <label className="cashier-field">
              <span>Catatan tambahan (boleh kosong)</span>
              <input type="text" placeholder="Contoh: tamu ganti menu" value={deleteItemNote} maxLength={200} onChange={(e) => setDeleteItemNote(e.target.value)} />
            </label>
            {deleteItemError && <p className="cashier-alert cashier-alert--error" role="alert">{deleteItemError}</p>}
            <div className="cashier-modal-foot">
              <button type="button" className="cashier-cancel-button" disabled={deleteItemBusy} onClick={() => setDeleteItemTarget(null)}>Batal</button>
              <button type="button" className="cashier-danger-button" disabled={deleteItemBusy || !deleteItemReason} onClick={confirmDeleteItem}>
                {deleteItemBusy ? 'Menghapus…' : 'Hapus Item'}
              </button>
            </div>
          </div>
        </div>
      )}

      {billFoodOpen && selectedBill && (
        <div className="cashier-modal-overlay cashier-modal-overlay--wide" onClick={() => { if (!billFoodBusy) setBillFoodOpen(false) }}>
          <div className="cashier-modal cashier-modal--wide" role="dialog" aria-modal="true" aria-label="Tambah Makanan ke tagihan" onClick={(e) => e.stopPropagation()}>
            <div className="cashier-modal-head">
              <h2>Tambah Makanan</h2>
              <button type="button" className="cashier-modal-close" disabled={billFoodBusy} onClick={() => setBillFoodOpen(false)} aria-label="Tutup">×</button>
            </div>
            <div className="cashier-modal-scroll">
            <p className="cashier-muted">
              Ke tagihan Meja {selectedBill.table_number} ({selectedBill.bill_code}),
              total sekarang {formatYen(selectedBill.total)}. Ketuk banyak makanan
              sekaligus, atur jumlahnya, lalu tekan Tambah Semua. Makanan masuk dapur.
            </p>
            <label className="cashier-field">
              <span>Cari makanan</span>
              <input type="search" placeholder="Ketik nama menu" value={billFoodSearch} onChange={(e) => setBillFoodSearch(e.target.value)} />
            </label>
            <div className="cashier-category-pills">
              <button type="button" className={billFoodCategoryId === 'all' ? 'cashier-category-pill cashier-category-pill--active' : 'cashier-category-pill'} onClick={() => setBillFoodCategoryId('all')}>Semua</button>
              {categories.map((cat) => (
                <button key={cat.id} type="button" className={billFoodCategoryId === String(cat.id) ? 'cashier-category-pill cashier-category-pill--active' : 'cashier-category-pill'} onClick={() => setBillFoodCategoryId(String(cat.id))}>{cat.name}</button>
              ))}
            </div>
            {billFoodOptions.length === 0 && <p className="cashier-muted">Menu tidak ditemukan untuk pilihan ini.</p>}
            <div className="shop-grid bill-shop-grid">
              {billFoodOptions.map((item) => (
                <ProductCard
                  key={item.id}
                  p={item}
                  qty={billFoodQtyFor(item)}
                  maxQty={billFoodCap(item)}
                  onAdd={() => billFoodAdd(item)}
                  onRemove={() => billFoodRemove(item)}
                />
              ))}
            </div>
            {billFoodError && <p className="cashier-alert cashier-alert--error" role="alert">{billFoodError}</p>}
            </div>
            <div className="cashier-modal-foot bill-shop-modal-foot">
              <div className="bill-shop-selection" aria-live="polite">
                {billFoodCartLines.length === 0 ? (
                  <span>Belum ada makanan dipilih</span>
                ) : (
                  <>
                    <strong>{billFoodCartLines.length} jenis · {billFoodCartQty} pcs · {formatYen(billFoodCartSubtotal)}</strong>
                    <span>{billFoodCartLines.map((line) => `${line.name}${line.optionLabels?.length ? ` (${line.optionLabels.map(udukLabel).join(', ')})` : ''} × ${line.qty}`).join(', ')}</span>
                  </>
                )}
              </div>
              <button type="button" className="cashier-cancel-button" disabled={billFoodBusy} onClick={() => setBillFoodOpen(false)}>Batal</button>
              <button type="button" className="cashier-pay-button" disabled={billFoodBusy || billFoodCartLines.length === 0} onClick={confirmAddBillFood}>
                {billFoodBusy ? 'Menambahkan…' : billFoodCartLines.length > 0 ? `Tambah Semua ke Tagihan · ${billFoodCartQty} pcs = ${formatYen(billFoodCartSubtotal)}` : 'Pilih makanan dulu'}
              </button>
            </div>
          </div>
        </div>
      )}

      {billShopOpen && selectedBill && (
        <div className="cashier-modal-overlay cashier-modal-overlay--wide" onClick={() => { if (!billShopBusy) setBillShopOpen(false) }}>
          <div
            className="cashier-modal cashier-modal--wide"
            role="dialog"
            aria-modal="true"
            aria-label="Tambah Barang Toko ke tagihan"
            onClick={(e) => e.stopPropagation()}
          >
            <div className="cashier-modal-head">
              <h2>Tambah Barang Toko</h2>
              <button type="button" className="cashier-modal-close" disabled={billShopBusy} onClick={() => setBillShopOpen(false)} aria-label="Tutup">
                ×
              </button>
            </div>
            <div className="cashier-modal-scroll">
            <p className="cashier-muted">
              Ke tagihan Meja {selectedBill.table_number} ({selectedBill.bill_code}),
              total sekarang {formatYen(selectedBill.total)}. Ketuk banyak barang
              sekaligus, atur jumlahnya di tiap kartu, lalu tekan Tambah Semua.
              Dibayar sekali bersama pesanan meja.
            </p>
            <label className="cashier-field">
              <span>Cari barang</span>
              <input
                type="search"
                placeholder="Ketik nama barang"
                value={billShopSearch}
                onChange={(e) => setBillShopSearch(e.target.value)}
              />
            </label>
            <div className="cashier-category-pills">
              <button
                type="button"
                className={billShopCategory === 'all' ? 'cashier-category-pill cashier-category-pill--active' : 'cashier-category-pill'}
                onClick={() => setBillShopCategory('all')}
              >
                Semua
              </button>
              {shopCategories.map((cat) => (
                <button
                  key={cat.id}
                  type="button"
                  className={billShopCategory === cat.id ? 'cashier-category-pill cashier-category-pill--active' : 'cashier-category-pill'}
                  onClick={() => setBillShopCategory(cat.id)}
                >
                  {cat.name}
                </button>
              ))}
            </div>
            {billShopLoading && <p className="cashier-muted">Memuat barang toko…</p>}
            {!billShopLoading && billShopOptions.length === 0 && (
              <p className="cashier-muted">Barang tidak ditemukan untuk pilihan ini.</p>
            )}
            <div className="shop-grid bill-shop-grid">
              {billShopOptions.map((product) => (
                <ProductCard
                  key={product.id}
                  p={product}
                  qty={billShopCart[product.id] || 0}
                  maxQty={billShopCap(product)}
                  onAdd={() => billShopAdd(product)}
                  onRemove={() => billShopRemove(product)}
                />
              ))}
            </div>
            {billShopNotice && (
              <p className="cashier-alert cashier-alert--success" role="status">{billShopNotice}</p>
            )}
            {billShopError && (
              <p className="cashier-alert cashier-alert--error" role="alert">{billShopError}</p>
            )}
            </div>
            <div className="cashier-modal-foot bill-shop-modal-foot">
              <div className="bill-shop-selection" aria-live="polite">
                {billShopCartLines.length === 0 ? (
                  <span>Belum ada barang dipilih</span>
                ) : (
                  <>
                    <strong>
                      {billShopCartLines.length} jenis · {billShopCartQty} pcs · {formatYen(billShopCartSubtotal)}
                    </strong>
                    <span>
                      {billShopCartLines.map((line) => `${line.name} × ${line.qty}`).join(', ')}
                    </span>
                  </>
                )}
              </div>
              <button type="button" className="cashier-cancel-button" disabled={billShopBusy} onClick={() => setBillShopOpen(false)}>
                Batal
              </button>
              <button
                type="button"
                className="cashier-pay-button"
                disabled={billShopBusy || billShopCartLines.length === 0}
                onClick={confirmAddBillShop}
              >
                {billShopBusy
                  ? 'Menambahkan…'
                  : billShopCartLines.length > 0
                    ? `Tambah Semua ke Tagihan · ${billShopCartQty} pcs = ${formatYen(billShopCartSubtotal)}`
                    : 'Pilih barang dulu'}
              </button>
            </div>
          </div>
        </div>
      )}

      {removeShopTarget && (
        <div className="cashier-modal-overlay" onClick={() => { if (!removeShopBusy) setRemoveShopTarget(null) }}>
          <div
            className="cashier-modal"
            role="dialog"
            aria-modal="true"
            aria-label="Hapus barang toko dari tagihan"
            onClick={(e) => e.stopPropagation()}
          >
            <div className="cashier-modal-head">
              <h2>Hapus Barang Toko?</h2>
              <button type="button" className="cashier-modal-close" disabled={removeShopBusy} onClick={() => setRemoveShopTarget(null)} aria-label="Tutup">
                ×
              </button>
            </div>
            <p>
              <strong>{removeShopTarget.name} × {removeShopTarget.qty}</strong>{' '}
              ({formatYen(removeShopTarget.subtotal)}) dihapus dari tagihan
              sebelum bayar. Penghapusan ini tercatat di riwayat koreksi.
            </p>
            <label className="cashier-field">
              <span>Alasan hapus (wajib)</span>
              <input
                type="text"
                placeholder="Contoh: pelanggan batal ambil / salah ketuk"
                value={removeShopReason}
                maxLength={200}
                onChange={(e) => setRemoveShopReason(e.target.value)}
              />
            </label>
            {removeShopError && (
              <p className="cashier-alert cashier-alert--error" role="alert">{removeShopError}</p>
            )}
            <div className="cashier-modal-foot">
              <button type="button" className="cashier-cancel-button" disabled={removeShopBusy} onClick={() => setRemoveShopTarget(null)}>
                Batal
              </button>
              <button
                type="button"
                className="cashier-danger-button"
                disabled={removeShopBusy || !removeShopReason.trim()}
                onClick={confirmRemoveShop}
              >
                {removeShopBusy ? 'Menghapus…' : 'Hapus dari Tagihan'}
              </button>
            </div>
          </div>
        </div>
      )}

      {cancelBillOpen && selectedBill && (
        <div className="cashier-modal-overlay" onClick={() => { if (!cancelBillBusy) setCancelBillOpen(false) }}>
          <div className="cashier-modal" role="dialog" aria-modal="true" aria-label="Batalkan tagihan" onClick={(e) => e.stopPropagation()}>
            <div className="cashier-modal-head">
              <h2>Batalkan Tagihan?</h2>
              <button type="button" className="cashier-modal-close" disabled={cancelBillBusy} onClick={() => setCancelBillOpen(false)} aria-label="Tutup">×</button>
            </div>
            <p>
              Tagihan <strong>{selectedBill.bill_code}</strong> Meja {selectedBill.table_number}
              {' '}sebesar <strong>{formatYen(selectedBill.total)}</strong> dibatalkan seluruhnya.
              Dapur diberi tahu, meja kembali terbuka, stok toko tidak berkurang.
              Pembatalan tercatat di History dengan nama dan alasan.
            </p>
            <label className="cashier-field">
              <span>Alasan batal (wajib)</span>
              <input type="text" placeholder="Contoh: tamu pergi / salah meja" value={cancelBillReason} maxLength={200} onChange={(e) => setCancelBillReason(e.target.value)} />
            </label>
            {cancelBillError && <p className="cashier-alert cashier-alert--error" role="alert">{cancelBillError}</p>}
            <div className="cashier-modal-foot">
              <button type="button" className="cashier-cancel-button" disabled={cancelBillBusy} onClick={() => setCancelBillOpen(false)}>Batal</button>
              <button type="button" className="cashier-danger-button" disabled={cancelBillBusy || !cancelBillReason.trim()} onClick={confirmCancelBill}>
                {cancelBillBusy ? 'Membatalkan…' : 'Konfirmasi Batalkan Tagihan'}
              </button>
            </div>
          </div>
        </div>
      )}

      <ConfirmDialog
        open={!!maintenanceError}
        title="Mode Perbaikan gagal diubah"
        message={maintenanceError}
        confirmLabel="OK"
        onConfirm={() => setMaintenanceError('')}
        onCancel={() => setMaintenanceError('')}
      />
      <ConfirmDialog
        open={unlockConfirm && !!selectedBill}
        title="Buka kunci meja?"
        message={
          selectedBill
            ? `Meja ${selectedBill.table_number} akan bisa menerima pesanan lagi. Lakukan ini hanya kalau pelanggan salah tekan Selesai dan memang masih mau memesan.`
            : ''
        }
        confirmLabel="Buka kunci"
        busy={unlocking}
        onConfirm={confirmUnlock}
        onCancel={() => setUnlockConfirm(false)}
      />
      <ConfirmDialog
        open={!!saleConfirm}
        title={saleConfirm ? saleConfirm.title : ''}
        message={saleConfirm ? saleConfirm.message : ''}
        confirmLabel={saleConfirm ? saleConfirm.confirmLabel : 'Ya, lanjutkan'}
        cancelLabel="Batal"
        busy={shopBusy || hodaiBusy || creatingManual}
        onConfirm={confirmSale}
        onCancel={() => setSaleConfirm(null)}
      />
      <ConfirmDialog
        open={printerConfirm}
        title="Simpan saklar printer & laci?"
        message="Pengaturan saklar printer, laci, dan tiket langsung berlaku di kasir."
        confirmLabel="Ya, simpan"
        busy={savingPrinter}
        onConfirm={confirmSavePrinter}
        onCancel={() => setPrinterConfirm(false)}
      />
      <ConfirmDialog
        open={payConfirm && !!selectedBill && !!payPreview}
        title="Bayar tagihan?"
        message={
          selectedBill && payPreview
            ? `Bayar tagihan ${selectedBill.bill_code} (Meja ${selectedBill.table_number})?${billShopSubtotal > 0 ? `\nTermasuk barang toko: ${formatYen(billShopSubtotal)}` : ''}${selectedBill.promo_discount ? `\nPromo: -${formatYen(selectedBill.promo_discount)}` : ''}\nTotal: ${formatYen(payPreview.total)}\nDibayar: ${formatYen(payPreview.paid)}\nKembalian: ${formatYen(payPreview.change)}`
            : ''
        }
        confirmLabel="Bayar"
        busy={paying}
        onConfirm={confirmPay}
        onCancel={() => setPayConfirm(false)}
      />
    </div>
  )
}
