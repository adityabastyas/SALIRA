import { useCallback, useEffect, useRef, useState } from 'react'
import {
  ApiError,
  changeOwnPassword,
  clearStaffAuth,
  createCategory,
  createMenu,
  deleteCategory,
  createShopCategory,
  createShopProduct,
  deleteShopProduct,
  getShopCategories,
  getShopProducts,
  updateShopProduct,
  createTable,
  createUser,
  deleteHistoryItem,
  cancelBill,
  correctHistory,
  getBills,
  persistentIdemKey,
  clearIdemKey,
  getHistoryDetail,
  deleteHistoryRange,
  deleteMenu,
  deleteTable,
  formatYen,
  getAdminMenu,
  getCategories,
  getHistory,
  installRiceVariant,
  getSettings,
  getAdminTables,
  setMaintenanceMode,
  getUsers,
  loadStaffAuth,
  loginStaff,
  resetUserPassword,
  tableQRUrl,
  updateMenu,
  updatePrinterSettings,
  updateSettings,
  updateStock,
  unlockTable,
  updateTable,
  uploadMenuPhoto,
  updateUser,
} from '../../api/client.js'
import MenuPhoto from '../../components/MenuPhoto.jsx'
import StaffNavbar from '../../components/StaffNavbar.jsx'
import { downloadRecapPdf, periodLabel, periodSlug, printRecap, recapSalesRows } from '../../api/rekap.js'
import { photoForMenu } from '../../api/menuPhotos.js'
import ConfirmDialog from '../../components/ConfirmDialog.jsx'
import CompanyReceiptDialog from '../../components/CompanyReceiptDialog.jsx'
import { HistoryDetailView } from '../../components/BillAudit.jsx'
import './AdminPage.css'

// Admin: rute /admin, KHUSUS role admin. Akun kasir yang login hanya
// melihat pesan khusus admin dan tombol keluar, tanpa isi Admin.
// Lima tab: Meja (tambah/ubah nama/nonaktifkan/hapus permanen meja tanpa
// history + QR), Menu (tambah/ubah/nonaktifkan, varian, stok, upload
// foto), Pengaturan (routing + pajak konsumsi + printer & laci), User (tambah user,
// ubah role, nonaktifkan, reset password, ganti password sendiri), dan
// History (filter hari/minggu/bulan/tahun/rentang + hapus history,
// admin saja; kasir melihat history tanpa tombol hapus di halaman Kasir).
// Hapus permanen meja hanya untuk meja tanpa pesanan/history sama sekali;
// meja dengan history hanya dinonaktifkan. Tidak ada hapus user permanen:
// user dinonaktifkan supaya history tetap utuh.
// Tidak ada hapus user permanen: user dinonaktifkan supaya history
// pembayaran tetap utuh. Pengaman akun sendiri dan admin aktif terakhir
// ditegakkan backend; frontend menonaktifkan tombol yang sama untuk
// akun yang sedang login.

function parseAmount(text) {
  const digits = String(text || '').replace(/[^0-9]/g, '')
  return digits === '' ? null : Number(digits)
}

// Kandidat varian Nasi (28 Des): menu AKTIF yang namanya/kategorinya
// mengandung "nasi", atau paket lauk+nasi yang namanya mengandung
// ayam bakar/goreng, bebek bakar/goreng, ikan bakar, sate, atau lele
// goreng. Menu bakso/mie/bihun/bubur/minuman (termasuk es/kopi/teh/
// jus) dan nasi polos itu sendiri ("Nasi", "Nasi Putih", "Nasi Biasa",
// "Nasi Uduk") tidak ikut. Kata "es" hanya sebagai kata utuh supaya
// "Nasi Rendang Spesial" tidak terbuang. Backend memeriksa ulang
// aturan yang sama, jadi daftar ini hanya untuk popup konfirmasi.
const RICE_EXCLUDED_WORDS = ['bakso', 'mie', 'bihun', 'bubur', 'minuman', 'kopi', 'teh', 'jus']
const RICE_PLAIN_NAMES = ['nasi', 'nasi putih', 'nasi biasa', 'nasi uduk']
const RICE_PACKAGE_WORDS = [
  'ayam bakar', 'ayam goreng', 'bebek bakar', 'bebek goreng',
  'ikan bakar', 'sate', 'lele goreng',
]

function isRiceVariantCandidate(item) {
  if (!item.is_active) return false
  const name = String(item.name || '').trim().toLowerCase()
  const category = String(item.category || '').trim().toLowerCase()
  if (RICE_PLAIN_NAMES.includes(name)) return false
  const haystack = `${name} ${category}`
  if (RICE_EXCLUDED_WORDS.some((word) => haystack.includes(word))) return false
  if (/(^|[^a-z])es([^a-z]|$)/.test(haystack)) return false
  if (name.includes('nasi') || category.includes('nasi')) return true
  return RICE_PACKAGE_WORDS.some((word) => name.includes(word))
}

function hasRiceVariant(item) {
  return (item.variants || []).some(
    (variant) => String(variant.name || '').trim().toLowerCase() === 'nasi',
  )
}

function emptyVariant() {
  return { name: '', options: [{ name: '', priceDeltaText: '' }] }
}

function emptyMenuForm(firstCategoryId) {
  return {
    id: null,
    category_id: firstCategoryId || '',
    name: '',
    description: '',
    priceText: '',
    stockMode: 'untracked',
    stockText: '',
    is_active: true,
    tax_rate_type: 'standard',
    image_url: '',
    variants: [],
  }
}

export default function AdminPage() {
  const [auth, setAuth] = useState(() => loadStaffAuth())
  const [username, setUsername] = useState('')
  const [password, setPassword] = useState('')
  const [loggingIn, setLoggingIn] = useState(false)
  const [loginError, setLoginError] = useState('')

  const [tab, setTab] = useState('meja')
  // Supermarket kecil: katalog terpisah dari menu restoran.
  const [shopProducts, setShopProducts] = useState([])
  const [shopCategories, setShopCategories] = useState([])
  const [shopForm, setShopForm] = useState({ id: null, category_id: '', name: '', price: '', stock: '-1', image_url: '', is_active: true, tax_rate_type: 'reduced', promo_enabled: false, promo_qty: '3', promo_price: '' })
  const [newShopCategory, setNewShopCategory] = useState('')
  const [categoryPopup, setCategoryPopup] = useState(null) // 'menu' | 'toko' | null
  const [newCategoryName, setNewCategoryName] = useState('')
  const menuFormRef = useRef(null)
  const shopFormRef = useRef(null)
  const shopPhotoInputRef = useRef(null)
  const [shopPopup, setShopPopup] = useState('')
  const [shopPhotoKey, setShopPhotoKey] = useState(0)
  const [historyOpen, setHistoryOpen] = useState({})
  const [shopSearch, setShopSearch] = useState('')
  const [shopFilterCategory, setShopFilterCategory] = useState('all')
  const [shopFilterStatus, setShopFilterStatus] = useState('aktif')
  const [shopFilterStock, setShopFilterStock] = useState('all')
  const [shopBusy, setShopBusy] = useState(false)
  const [tables, setTables] = useState([])
  const [categories, setCategories] = useState([])
  const [menu, setMenu] = useState([])
  const [settings, setSettings] = useState(null)
  const [maintenancePopup, setMaintenancePopup] = useState(null)
  const [maintenanceError, setMaintenanceError] = useState('')
  const [users, setUsers] = useState([])
  const [loading, setLoading] = useState(false)
  const [loadError, setLoadError] = useState('')
  const [notice, setNotice] = useState('')
  const [actionError, setActionError] = useState('')
  // Popup konfirmasi generik: {title, message, confirmLabel, danger, run}
  // run adalah fungsi yang jalan kalau admin menekan tombol konfirmasi.
  const [confirmDialog, setConfirmDialog] = useState(null)
  // Tampilan bawaan bersih: data nonaktif disembunyikan, tetap di database.
  const [showInactiveTables, setShowInactiveTables] = useState(false)
  const [showInactiveMenu, setShowInactiveMenu] = useState(false)
  const [showInactiveUsers, setShowInactiveUsers] = useState(false)

  async function runConfirm() {
    const cfg = confirmDialog
    setConfirmDialog(null)
    if (cfg) await cfg.run()
  }

  const [tableNumber, setTableNumber] = useState('')
  const [tableName, setTableName] = useState('')
  const [savingTable, setSavingTable] = useState(false)
  const [editingTableId, setEditingTableId] = useState(null)
  const [editingTableName, setEditingTableName] = useState('')
  const [savingTableEdit, setSavingTableEdit] = useState(false)

  const [menuSearch, setMenuSearch] = useState('')
  const [menuCategory, setMenuCategory] = useState('all')
  const [installingRice, setInstallingRice] = useState(false)
  const [menuForm, setMenuForm] = useState(null)
  const [menuFormError, setMenuFormError] = useState('')
  const [savingMenu, setSavingMenu] = useState(false)
  // Foto menu: file baru yang dipilih (belum di-upload sampai disimpan),
  // preview-nya (URL blob atau foto tersimpan), dan tanda foto lama
  // sengaja dihapus supaya kembali ke foto bawaan/tanpa foto.
  const [menuPhotoFile, setMenuPhotoFile] = useState(null)
  const [menuPhotoPreview, setMenuPhotoPreview] = useState('')
  const [menuPhotoRemoved, setMenuPhotoRemoved] = useState(false)

  // History pembayaran (tab History, admin saja). Filter lengkap:
  // semua, hari, minggu (Senin-Minggu), bulan, tahun, atau rentang.
  const [history, setHistory] = useState([])
  const [historyLoading, setHistoryLoading] = useState(false)
  const [historyError, setHistoryError] = useState('')
  const [historyMode, setHistoryMode] = useState('semua')
  const [historyDay, setHistoryDay] = useState('')
  const [historyMonth, setHistoryMonth] = useState('')
  const [historyYear, setHistoryYear] = useState('')
  const [historyFrom, setHistoryFrom] = useState('')
  const [historyTo, setHistoryTo] = useState('')
  const [historyTable, setHistoryTable] = useState('')
  const [rekapLoading, setRekapLoading] = useState(null)
  const [adminBills, setAdminBills] = useState([])
  const [adminBillsLoading, setAdminBillsLoading] = useState(false)
  const [cancelTarget, setCancelTarget] = useState(null)
  const [cancelReason, setCancelReason] = useState('')
  const [cancelBusy, setCancelBusy] = useState(false)
  const [cancelError, setCancelError] = useState('')
  const [historyCorrection, setHistoryCorrection] = useState(null)
  const [companyTarget, setCompanyTarget] = useState(null)
  const [correctionBusy, setCorrectionBusy] = useState(false)
  const [correctionError, setCorrectionError] = useState('')

  const [settingsForm, setSettingsForm] = useState({
    routing_mode: 'keduanya',
    tax_enabled: true,
    tax_excluded: true,
    taxPercentText: '10',
    taxReducedPercentText: '8',
    restaurant_phone: '',
    restaurant_address: '',
  })
  const [savingSettings, setSavingSettings] = useState(false)

  // Pengaturan printer & laci. Default mengikuti hardware kasir yang ada:
  // HS-KH80UL 80mm ESC/POS USB di atas laci uang; printer dapur belum
  // terpasang. Pengaturan ini boleh diubah admin dan kasir.
  const [printerForm, setPrinterForm] = useState({
    printer_enabled: true,
    printer_mode: 'gabung',
    cashier_printer_enabled: true,
    cashier_printer_model: 'HS-KH80UL',
    cashier_printer_connection: 'usb',
    cashier_printer_width_mm: 80,
    kitchen_printer_enabled: false,
    kitchen_printer_model: '',
    kitchen_printer_connection: 'usb',
    kitchen_printer_width_mm: 80,
    drawer_enabled: true,
    ticket_print_mode: 'gabung',
  })
  const [savingPrinter, setSavingPrinter] = useState(false)

  const [newUsername, setNewUsername] = useState('')
  const [newPassword, setNewPassword] = useState('')
  const [newRole, setNewRole] = useState('kasir')
  const [savingUser, setSavingUser] = useState(false)
  const [roleDrafts, setRoleDrafts] = useState({})
  const [resetTargetId, setResetTargetId] = useState(null)
  const [resetPassword, setResetPassword] = useState('')
  const [currentPassword, setCurrentPassword] = useState('')
  const [newOwnPassword, setNewOwnPassword] = useState('')
  const [confirmOwnPassword, setConfirmOwnPassword] = useState('')
  const [savingOwnPassword, setSavingOwnPassword] = useState(false)

  const isAdmin = auth?.user?.role === 'admin'

  const handleAuthError = useCallback((err) => {
    if (err instanceof ApiError && err.status === 401) {
      clearStaffAuth()
      setAuth(null)
      setLoginError('Sesi habis atau token tidak valid. Login lagi.')
      return true
    }
    return false
  }, [])

  const loadData = useCallback(async () => {
    setLoading(true)
    setLoadError('')
    try {
      const [freshTables, freshCategories, freshMenu, freshSettings, freshUsers] =
        await Promise.all([getAdminTables(), getCategories(), getAdminMenu(), getSettings(), getUsers()])
      setTables(freshTables)
      setCategories(freshCategories)
      setMenu(freshMenu)
      setSettings(freshSettings)
      try { localStorage.setItem('salira:contact', JSON.stringify({ phone: freshSettings.restaurant_phone || '', address: freshSettings.restaurant_address || '' })) } catch {}
      setUsers(freshUsers)
      setRoleDrafts(Object.fromEntries(freshUsers.map((u) => [u.id, u.role])))
      setSettingsForm({
        routing_mode: freshSettings.routing_mode,
        tax_enabled: freshSettings.tax_enabled,
        tax_excluded: freshSettings.tax_excluded ?? true,
        taxPercentText: String(freshSettings.tax_percent_standard ?? freshSettings.tax_percent),
        taxReducedPercentText: String(freshSettings.tax_percent_reduced ?? 8),
        restaurant_phone: freshSettings.restaurant_phone || '',
        restaurant_address: freshSettings.restaurant_address || '',
      })
      setPrinterForm({
        printer_enabled: freshSettings.printer_enabled,
        printer_mode: freshSettings.printer_mode,
        cashier_printer_enabled: freshSettings.cashier_printer_enabled,
        cashier_printer_model: freshSettings.cashier_printer_model || '',
        cashier_printer_connection: freshSettings.cashier_printer_connection,
        cashier_printer_width_mm: freshSettings.cashier_printer_width_mm,
        kitchen_printer_enabled: freshSettings.kitchen_printer_enabled,
        kitchen_printer_model: freshSettings.kitchen_printer_model || '',
        kitchen_printer_connection: freshSettings.kitchen_printer_connection,
        kitchen_printer_width_mm: freshSettings.kitchen_printer_width_mm,
        drawer_enabled: freshSettings.drawer_enabled,
        ticket_print_mode: freshSettings.ticket_print_mode || 'gabung',
      })
    } catch (err) {
      if (!handleAuthError(err)) {
        setLoadError(err.message)
      }
    } finally {
      setLoading(false)
    }
  }, [handleAuthError])

  useEffect(() => {
    if (auth && isAdmin) loadData()
  }, [auth, isAdmin, loadData])

  // Pengaturan dimuat ulang berkala dan saat tab aktif lagi, supaya
  // Mode Perbaikan tidak basi di tab Admin yang lama terbuka. Hanya
  // status pengaturan yang diperbarui; isian form yang sedang diketik
  // tidak ditimpa.
  useEffect(() => {
    if (!auth || !isAdmin) return undefined
    let alive = true
    async function refreshSettings() {
      try {
        const fresh = await getSettings()
        if (alive) setSettings(fresh)
      } catch { /* diam: muat berikutnya mencoba lagi */ }
    }
    const timer = setInterval(refreshSettings, 30000)
    function onVisible() { if (document.visibilityState === 'visible') refreshSettings() }
    document.addEventListener('visibilitychange', onVisible)
    window.addEventListener('focus', refreshSettings)
    return () => {
      alive = false
      clearInterval(timer)
      document.removeEventListener('visibilitychange', onVisible)
      window.removeEventListener('focus', refreshSettings)
    }
  }, [auth, isAdmin])

  async function handleLogin(event) {
    event?.preventDefault()
    setLoggingIn(true)
    setLoginError('')
    try {
      const freshAuth = await loginStaff({ username, password })
      setAuth(freshAuth)
      setPassword('')
    } catch (err) {
      setLoginError(err.message)
    } finally {
      setLoggingIn(false)
    }
  }

  function handleLogout() {
    clearStaffAuth()
    setAuth(null)
    setUsername('')
    setPassword('')
    setTab('meja')
    setNotice(''); setActionError(''); setLoadError(''); setConfirmDialog(null)
    setMaintenancePopup(null); setMaintenanceError('')
    // Form meja/menu/toko
    setTableNumber(''); setTableName(''); setEditingTableId(null); setEditingTableName('')
    setMenuSearch(''); setMenuCategory('all'); setMenuForm(null); setMenuFormError('')
    setMenuPhotoFile(null); setMenuPhotoPreview(''); setMenuPhotoRemoved(false)
    setShopForm({ id: null, category_id: '', name: '', price: '', stock: '-1', image_url: '', is_active: true, tax_rate_type: 'reduced', promo_enabled: false, promo_qty: '3', promo_price: '' })
    setNewShopCategory(''); setCategoryPopup(null); setNewCategoryName('')
    setShopPopup(''); setShopPhotoKey((k) => k + 1)
    setShopSearch(''); setShopFilterCategory('all'); setShopFilterStatus('aktif'); setShopFilterStock('all')
    setShowInactiveTables(false); setShowInactiveMenu(false); setShowInactiveUsers(false)
    // History + filter
    setHistory([]); setHistoryError(''); setHistoryOpen({})
    setHistoryMode('semua'); setHistoryDay(''); setHistoryMonth(''); setHistoryYear('')
    setHistoryFrom(''); setHistoryTo(''); setHistoryTable('')
    setAdminBills([]); setCancelTarget(null); setCancelReason(''); setCancelError('')
    setHistoryCorrection(null); setCorrectionError('')
    // Draft pengaturan yang belum disimpan tidak diwariskan ke admin
    // berikutnya; login berikutnya memuat nilai sah dari server.
    setSettings(null)
    setSettingsForm({
      routing_mode: 'keduanya',
      tax_enabled: true,
      taxPercentText: '10',
      taxReducedPercentText: '8',
      restaurant_phone: '',
      restaurant_address: '',
    })
    setPrinterForm({
      printer_enabled: true,
      printer_mode: 'gabung',
      cashier_printer_enabled: true,
      cashier_printer_model: 'HS-KH80UL',
      cashier_printer_connection: 'usb',
      cashier_printer_width_mm: 80,
      kitchen_printer_enabled: false,
      kitchen_printer_model: '',
      kitchen_printer_connection: 'usb',
      kitchen_printer_width_mm: 80,
      drawer_enabled: true,
      ticket_print_mode: 'gabung',
    })
    // User + password
    setNewUsername(''); setNewPassword(''); setNewRole('kasir'); setRoleDrafts({})
    setResetTargetId(null); setResetPassword('')
    setCurrentPassword(''); setNewOwnPassword(''); setConfirmOwnPassword('')
    setLoginError('')
  }

  function showError(err) {
    if (!handleAuthError(err)) setActionError(err.message)
  }

  // Rentang tanggal (YYYY-MM-DD) dari mode filter history yang dipilih.
  function historyRange() {
    // Mode hari/minggu/bulan/tahun tanpa tanggal TIDAK berarti semua
    // history: pakai periode berjalan (hari/bulan/tahun ini, lokal).
    const now = new Date()
    const pad0 = (n) => String(n).padStart(2, '0')
    const today = `${now.getFullYear()}-${pad0(now.getMonth() + 1)}-${pad0(now.getDate())}`
    if (historyMode === 'hari') { const day = historyDay || today; return { from: day, to: day } }
    if (historyMode === 'minggu') {
      const d = new Date(`${historyDay || today}T00:00:00`)
      const day = (d.getDay() + 6) % 7 // Senin = 0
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

  async function loadShop() {
    try {
      const [products, cats] = await Promise.all([getShopProducts(true), getShopCategories()])
      setShopProducts(products); setShopCategories(cats)
      setShopForm((prev) => prev.category_id || cats.length === 0 ? prev : { ...prev, category_id: String(cats[0].id) })
    } catch (err) { showError(err) }
  }
  async function handleSaveShopProduct(event, confirmed = false) {
    event?.preventDefault(); setShopBusy(true); setActionError(''); setNotice('')
    try {
      const payload = {
        category_id: Number(shopForm.category_id),
        name: shopForm.name.trim(),
        price: Number(shopForm.price),
        stock: Number(shopForm.stock),
        image_url: shopForm.image_url.trim(),
        is_active: shopForm.is_active,
        tax_rate_type: shopForm.tax_rate_type || 'reduced',
        promo_enabled: Boolean(shopForm.promo_enabled),
        promo_qty: Number(shopForm.promo_qty || 0),
        promo_price: Number(shopForm.promo_price || 0),
      }
      if (!payload.category_id || !payload.name || !(payload.price >= 0)) {
        setActionError('Kategori, nama, dan harga produk toko wajib benar.'); return
      }
      if (payload.promo_enabled && (payload.promo_qty < 2 || payload.promo_price <= 0 || payload.promo_price >= payload.price * payload.promo_qty)) {
        setActionError('Promo paket harus lebih murah daripada harga satuan dikali jumlah paket.'); return
      }
    if (!confirmed) {
      setConfirmDialog({ title: shopForm.id ? 'Simpan perubahan produk?' : 'Tambah produk toko?', message: `Produk "${payload.name}" disimpan${payload.is_active ? ' dan tampil di kasir' : ' sebagai nonaktif (tersembunyi dari tampilan)'}.`, confirmLabel: shopForm.id ? 'Ya, simpan' : 'Ya, tambah', run: () => handleSaveShopProduct(null, true) })
      return
    }
      if (shopForm.id) await updateShopProduct(shopForm.id, payload)
      else await createShopProduct(payload)
      setNotice('Produk toko disimpan.'); setShopPopup('Produk toko disimpan.')
      if (shopPhotoInputRef.current) shopPhotoInputRef.current.value = ''
      setShopPhotoKey((k) => k + 1)
      setShopForm({ id: null, category_id: shopForm.category_id, name: '', price: '', stock: '-1', image_url: '', is_active: true, tax_rate_type: 'reduced', promo_enabled: false, promo_qty: '3', promo_price: '' })
      await loadShop()
    } catch (err) { showError(err) } finally { setShopBusy(false) }
  }
  async function handleShopPhoto(file) {
    if (!file) return
    try {
      const uploaded = await uploadMenuPhoto(file)
      setShopForm((prev) => ({ ...prev, image_url: uploaded.image_url }))
    } catch (err) { showError(err) }
  }

  const loadAdminHistory = useCallback(async () => {
    setHistoryError('')
    setHistoryLoading(true)
    try {
      const range = historyRange()
      const data = await getHistory({
        table: historyTable.trim() || undefined,
        from: range.from,
        to: range.to,
        limit: 500,
      })
      setHistory(data)
    } catch (err) {
      if (!handleAuthError(err)) setHistoryError(err.message)
    } finally {
      setHistoryLoading(false)
    }
  }, [historyMode, historyDay, historyMonth, historyYear, historyFrom, historyTo, historyTable])

  // Muat history saat tab History dibuka atau filternya berubah.
  // handleAuthError/loadData didefinisikan di bawah; pemanggilan ini
  // hanya jalan setelah render, jadi tidak masalah urutannya.
  useEffect(() => {
    if (auth && auth.user?.role === 'admin' && tab === 'history') loadAdminHistory()
    if (auth && auth.user?.role === 'admin' && tab === 'toko') loadShop()
    if (auth && auth.user?.role === 'admin' && tab === 'tagihan') loadAdminBills()
  }, [auth, tab, loadAdminHistory])

  // Cetak / unduh rekap dari filter form APA ADANYA saat tombol
  // ditekan, dengan data segar limit 500. Tepat 500 baris berarti
  // mungkin terpotong: rekap tetap dibuat, tapi ada peringatan di
  // dokumen dan pemberitahuan di halaman. Hapus history tidak berubah.
  async function handleRecap(kind) {
    setHistoryError('')
    setNotice('')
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
        setNotice('Belum ada pembayaran untuk filter ini, tidak ada yang dicetak/diunduh.')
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
      else printRecap(args)
      if (truncated) {
        setNotice(
          'Rekap terpotong pada 500 pembayaran terbaru untuk filter ini. Persempit periode atau filter meja untuk rekap yang lengkap.',
        )
      }
    } catch (err) {
      showError(err)
    } finally {
      setRekapLoading(null)
    }
  }

  async function loadAdminBills() {
    setAdminBillsLoading(true)
    try { setAdminBills(await getBills()) } catch (err) { showError(err) } finally { setAdminBillsLoading(false) }
  }

  async function confirmCancelAdminBill() {
    if (!cancelTarget || cancelBusy) return
    if (!cancelReason.trim()) { setCancelError('Alasan batal wajib diisi.'); return }
    const bill = cancelTarget
    const idemKind = `bill-cancel-${bill.table_id}-${bill.bill_code}`
    setCancelBusy(true); setCancelError('')
    try {
      const result = await cancelBill(bill.table_id, {
        reason: cancelReason.trim(),
        idemKey: persistentIdemKey(idemKind),
        expectedTotal: bill.total,
      })
      clearIdemKey(idemKind)
      setCancelTarget(null); setCancelReason('')
      setNotice(`Tagihan ${result.bill_code} Meja ${result.table_number} dibatalkan. Dapur diberi tahu dan meja terbuka.`)
      await loadAdminBills()
    } catch (err) {
      if (!handleAuthError(err)) setCancelError(err.message)
    } finally { setCancelBusy(false) }
  }

  async function openHistoryCorrection(row) {
    setCorrectionError('')
    try {
      const detail = await getHistoryDetail(row.payment_id)
      const items = (detail.items || [])
        .filter((item) => item.line_status !== 'voided' && item.status !== 'batal')
        .map((item) => ({ ...item, qtyText: String(item.qty), priceText: String(item.price_snapshot ?? item.price ?? item.unit_price ?? 0) }))
      const date = new Date(row.created_at)
      const pad = (n) => String(n).padStart(2, '0')
      setHistoryCorrection({
        row,
        detail,
        items,
        date: `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())}`,
        amountPaid: String(row.amount_paid || 0),
        reason: '',
      })
    } catch (err) { showError(err) }
  }

  async function confirmHistoryCorrection() {
    if (!historyCorrection || correctionBusy) return
    if (!historyCorrection.reason.trim()) { setCorrectionError('Alasan koreksi wajib diisi.'); return }
    const { row } = historyCorrection
    const idemKind = `history-correct-${row.payment_id}`
    setCorrectionBusy(true); setCorrectionError('')
    try {
      const result = await correctHistory(row.payment_id, {
        reason: historyCorrection.reason.trim(),
        idempotency_key: persistentIdemKey(idemKind),
        date: historyCorrection.date,
        amount_paid: Number(historyCorrection.amountPaid || 0),
        items: historyCorrection.items.map((item) => ({
          id: item.id,
          source: item.source || '',
          order_id: item.order_id || 0,
          menu_id: item.menu_id || 0,
          product_id: item.product_id || 0,
          name: item.name,
          qty: Number(item.qtyText || 0),
          price: Number(item.priceText || 0),
          note: item.note || '',
          tax_rate_type: item.tax_rate_type || 'standard',
          tax_percent: item.tax_percent || 0,
          promo_enabled: Boolean(item.promo_enabled),
          promo_qty: item.promo_qty || 0,
          promo_price: item.promo_price || 0,
        })),
      })
      clearIdemKey(idemKind)
      setHistoryCorrection(null)
      setHistoryOpen((prev) => ({ ...prev, [row.payment_id]: null }))
      await loadAdminHistory()
      setNotice(`History ${row.bill_code} terkoreksi: ${formatYen(result.before_total)} menjadi ${formatYen(result.total)}. Data lama tersimpan di riwayat koreksi.`)
    } catch (err) {
      if (!handleAuthError(err)) setCorrectionError(err.message)
    } finally { setCorrectionBusy(false) }
  }

  async function handleDeleteHistoryItem(row) {
    setConfirmDialog({
      title: `Hapus riwayat ${row.bill_code}?`,
      message: `Catatan pembayaran ${row.bill_code} (${row.source === 'toko' ? 'Toko' : row.source === 'tabehodai' ? 'Tabehodai' : `Meja ${row.table_number}`}, total ${formatYen(row.total)}) akan dihapus permanen dan tidak bisa dikembalikan.\nPesanannya tetap tersimpan sebagai lunas; yang hilang hanya catatan pembayaran ini.`,
      confirmLabel: 'Hapus riwayat',
      danger: true,
      run: async () => {
        setActionError('')
        setNotice('')
        try {
          await deleteHistoryItem(row.payment_id)
          await loadAdminHistory()
          setNotice(`Riwayat ${row.bill_code} dihapus.`)
        } catch (err) {
          showError(err)
        }
      },
    })
  }

  async function handleDeleteHistoryRange() {
    const deletable = history.filter((row) => row.source !== 'batal')
    const total = deletable.reduce((sum, row) => sum + row.total, 0)
    const scopeLabel = `${deletable.length} riwayat pembayaran yang sedang tampil dan dikonfirmasi ini (audit pembatalan tetap tersimpan)`
    setConfirmDialog({
      title: 'Hapus riwayat hasil filter?',
      message: `${scopeLabel} (total ${formatYen(total)}) akan dihapus permanen dan tidak bisa dikembalikan.\nPesanan-pesanan tetap tersimpan sebagai lunas; yang hilang hanya catatan pembayarannya.`,
      confirmLabel: 'Hapus riwayat',
      danger: true,
      run: async () => {
        setActionError('')
        setNotice('')
        try {
          const result = await deleteHistoryRange(deletable.map((row) => row.payment_id))
          await loadAdminHistory()
          setNotice(`${result.deleted || 0} riwayat dihapus.`)
        } catch (err) {
          showError(err)
        }
      },
    })
  }

  // Buka kunci meja yang sudah Selesai: meja bisa menerima pesanan lagi
  // (pelanggan salah tekan Selesai). Kasir juga bisa melakukan ini dari
  // halaman kasir; admin punya kendali penuh, jadi ada di sini juga.
  async function handleUnlockTable(table) {
    setConfirmDialog({
      title: `Buka kunci ${table.name}?`,
      message: 'Meja ini akan bisa menerima pesanan lagi. Lakukan ini hanya kalau pelanggan salah tekan Selesai dan memang masih mau memesan.',
      confirmLabel: 'Buka kunci',
      danger: false,
      run: async () => {
        setActionError('')
        setNotice('')
        try {
          await unlockTable(table.id)
          setTables(await getAdminTables())
          setNotice(`Kunci ${table.name} dibuka; meja bisa menerima pesanan lagi.`)
        } catch (err) {
          showError(err)
        }
      },
    })
  }

  // Hapus permanen meja: hanya ditawarkan untuk meja tanpa history;
  // backend tetap memeriksa dan menolak kalau ada pesanan.
  async function handleDeleteTable(table) {
    setConfirmDialog({
      title: `Hapus permanen ${table.name}?`,
      message: 'Meja ini belum pernah ada pesanan/history, jadi bisa dihapus permanen. Nomor mejanya bisa dipakai lagi untuk meja baru. Tindakan ini tidak bisa dibatalkan.',
      confirmLabel: 'Hapus permanen',
      danger: true,
      run: async () => {
        setActionError('')
        setNotice('')
        try {
          await deleteTable(table.id)
          setTables(await getAdminTables())
          setNotice(`${table.name} dihapus permanen.`)
        } catch (err) {
          showError(err)
        }
      },
    })
  }

  async function handleAddTable(event, confirmed = false) {
    event?.preventDefault()
    const number = Number(tableNumber)
    if (!Number.isInteger(number) || number <= 0) {
      setActionError('Nomor meja harus angka lebih dari 0.')
      return
    }
    if (!confirmed) {
      setConfirmDialog({ title: 'Tambah meja?', message: `Meja ${number} ditambahkan dan QR-nya dibuat.`, confirmLabel: 'Ya, tambah', run: () => handleAddTable(null, true) })
      return
    }
    setSavingTable(true)
    setActionError('')
    setNotice('')
    try {
      await createTable({ number, name: tableName.trim() })
      const freshTables = await getAdminTables()
      setTables(freshTables)
      setTableNumber('')
      setTableName('')
      setNotice(`Meja ${number} ditambahkan. QR-nya ada di daftar di bawah.`)
    } catch (err) {
      showError(err)
    } finally {
      setSavingTable(false)
    }
  }

  function startEditTable(table) {
    setEditingTableId(table.id)
    setEditingTableName(table.name)
    setActionError('')
  }

  async function handleSaveTableName(event, table, confirmed = false) {
    event?.preventDefault()
    const name = editingTableName.trim()
    if (!name) {
      setActionError('Nama meja tidak boleh kosong.')
      return
    }
    if (!confirmed) {
      setConfirmDialog({ title: 'Simpan nama meja?', message: `Nama meja diubah menjadi "${name}". Nomor dan QR tidak berubah.`, confirmLabel: 'Ya, simpan', run: () => handleSaveTableName(null, table, true) })
      return
    }
    setSavingTableEdit(true)
    setActionError('')
    setNotice('')
    try {
      await updateTable(table.id, { name })
      setTables(await getAdminTables())
      setEditingTableId(null)
      setNotice(`Nama meja diubah menjadi "${name}". Nomor meja dan QR-nya tidak berubah.`)
    } catch (err) {
      showError(err)
    } finally {
      setSavingTableEdit(false)
    }
  }

  async function handleToggleTable(table) {
    const toActive = !table.is_active
    if (!toActive) {
      setConfirmDialog({
        title: `Nonaktifkan ${table.name}?`,
        message:
          'Meja yang masih ada tagihan belum lunas tidak bisa dinonaktifkan. History meja ini tetap tersimpan.',
        confirmLabel: 'Nonaktifkan',
        danger: true,
        run: () => doToggleTable(table, toActive),
      })
      return
    }
    setConfirmDialog({
      title: `Aktifkan lagi ${table.name}?`,
      message: 'Meja tampil lagi dan QR-nya bisa dipakai pelanggan.',
      confirmLabel: 'Aktifkan lagi',
      run: () => doToggleTable(table, toActive),
    })
  }

  async function doToggleTable(table, toActive) {
    setSavingTableEdit(true)
    setActionError('')
    setNotice('')
    try {
      await updateTable(table.id, { is_active: toActive })
      setTables(await getAdminTables())
      setNotice(`${table.name} ${toActive ? 'diaktifkan lagi' : 'dinonaktifkan'}. ${toActive ? 'QR-nya bisa dipakai lagi.' : 'QR-nya tidak bisa dipakai sampai diaktifkan lagi.'}`)
    } catch (err) {
      showError(err)
    } finally {
      setSavingTableEdit(false)
    }
  }

  async function handleCopyLink(table) {
    try {
      await navigator.clipboard.writeText(table.qr_code)
      setNotice(`Link pelanggan ${table.name} disalin.`)
    } catch {
      setActionError('Link tidak bisa disalin otomatis. Salin manual dari teks link di bawah QR.')
    }
  }

  async function handleDownloadQR(table) {
    try {
      const response = await fetch(tableQRUrl(table.id))
      if (!response.ok) throw new Error('QR tidak bisa diambil dari backend.')
      const blob = await response.blob()
      const url = URL.createObjectURL(blob)
      const link = document.createElement('a')
      link.href = url
      link.download = `qr-meja-${table.number}.png`
      link.click()
      URL.revokeObjectURL(url)
      setNotice(`QR ${table.name} diunduh.`)
    } catch (err) {
      setActionError(err.message)
    }
  }

  function closeMenuForm() {
    if (menuPhotoPreview.startsWith('blob:')) URL.revokeObjectURL(menuPhotoPreview)
    setMenuForm(null)
    setMenuPhotoFile(null)
    setMenuPhotoPreview('')
    setMenuPhotoRemoved(false)
    setMenuFormError('')
  }

  // Pilih file foto: hanya JPG/PNG/WebP, maksimal 2 MB. File belum
  // di-upload sampai menu disimpan; yang tampil hanya preview lokal.
  function handlePhotoFile(file) {
    if (!file) return
    const allowed = ['image/jpeg', 'image/png', 'image/webp']
    if (!allowed.includes(file.type)) {
      setMenuFormError('Foto harus JPG, PNG, atau WebP.')
      return
    }
    if (file.size > 2 * 1024 * 1024) {
      setMenuFormError('Foto terlalu besar, maksimal 2 MB.')
      return
    }
    if (menuPhotoPreview.startsWith('blob:')) URL.revokeObjectURL(menuPhotoPreview)
    setMenuPhotoFile(file)
    setMenuPhotoPreview(URL.createObjectURL(file))
    setMenuPhotoRemoved(false)
    setMenuFormError('')
  }

  function handleRemovePhoto() {
    if (menuPhotoPreview.startsWith('blob:')) URL.revokeObjectURL(menuPhotoPreview)
    setMenuPhotoFile(null)
    setMenuPhotoPreview('')
    setMenuPhotoRemoved(true)
  }

  function scrollToForm(ref) {
    requestAnimationFrame(() => {
      ref.current?.scrollIntoView({ behavior: 'smooth', block: 'start' })
      ref.current?.querySelector('input')?.focus({ preventScroll: true })
    })
  }

  function startAddMenu() {
    setMenuForm(emptyMenuForm(categories[0]?.id))
    setMenuPhotoFile(null)
    setMenuPhotoPreview('')
    setMenuPhotoRemoved(false)
    setMenuFormError('')
    scrollToForm(menuFormRef)
  }

  function startEditMenu(item) {
    setMenuForm({
      id: item.id,
      category_id: item.category_id,
      name: item.name,
      description: item.description || '',
      priceText: String(item.price),
      stockMode: item.stock === -1 ? 'untracked' : 'tracked',
      stockText: item.stock === -1 ? '' : String(item.stock),
      is_active: item.is_active,
      tax_rate_type: item.tax_rate_type || 'standard',
      image_url: item.image_url || '',
      variants: (item.variants || []).map((v) => ({
        name: v.name,
        options: (v.options || []).map((o) => ({ name: o.name, priceDeltaText: String(o.price_delta) })),
      })),
    })
    setMenuPhotoFile(null)
    setMenuPhotoPreview(photoForMenu(item) || '')
    setMenuPhotoRemoved(false)
    setMenuFormError('')
    scrollToForm(menuFormRef)
  }

  function updateVariant(index, field, value) {
    setMenuForm((form) => ({
      ...form,
      variants: form.variants.map((v, i) => (i === index ? { ...v, [field]: value } : v)),
    }))
  }

  function updateVariantOption(variantIndex, optionIndex, field, value) {
    setMenuForm((form) => ({
      ...form,
      variants: form.variants.map((v, i) =>
        i === variantIndex
          ? {
              ...v,
              options: v.options.map((o, j) => (j === optionIndex ? { ...o, [field]: value } : o)),
            }
          : v,
      ),
    }))
  }

  async function handleSaveMenu(event, confirmed = false) {
    event?.preventDefault()
    const price = parseAmount(menuForm.priceText)
    if (!menuForm.name.trim()) {
      setMenuFormError('Nama menu wajib diisi.')
      return
    }
    if (!menuForm.category_id) {
      setMenuFormError('Pilih kategori.')
      return
    }
    if (price === null || price < 0) {
      setMenuFormError('Harga harus angka 0 atau lebih.')
      return
    }
    const stock = menuForm.stockMode === 'untracked' ? -1 : parseAmount(menuForm.stockText)
    if (menuForm.stockMode === 'tracked' && (stock === null || stock < 0)) {
      setMenuFormError('Stok harus angka 0 atau lebih, atau pilih tidak dilacak.')
      return
    }
    const variants = []
    for (const variant of menuForm.variants) {
      if (!variant.name.trim()) {
        setMenuFormError('Nama setiap grup varian wajib diisi.')
        return
      }
      const options = []
      for (const option of variant.options) {
        if (!option.name.trim()) {
          setMenuFormError('Nama setiap opsi varian wajib diisi.')
          return
        }
        const delta = parseAmount(option.priceDeltaText)
        options.push({ name: option.name.trim(), price_delta: delta === null ? 0 : delta })
      }
      if (options.length === 0) {
        setMenuFormError('Setiap grup varian harus punya minimal satu opsi.')
        return
      }
      variants.push({ name: variant.name.trim(), options })
    }
    if (!confirmed) {
      setConfirmDialog({ title: menuForm.id ? 'Simpan perubahan menu?' : 'Tambah menu?', message: `Menu "${menuForm.name.trim()}" disimpan${menuForm.is_active ? ' dan tampil di pelanggan' : ' sebagai nonaktif (tersembunyi dari tampilan)'}.`, confirmLabel: menuForm.id ? 'Ya, simpan' : 'Ya, tambah', run: () => handleSaveMenu(null, true) })
      return
    }
    // Foto: file baru di-upload dulu, baru path-nya disimpan di menu.
    // Kalau foto dihapus, image_url dikosongkan (kembali ke foto bawaan
    // untuk menu contoh, atau tanpa foto untuk menu baru). Kalau tidak
    // ada perubahan foto, image_url lama dipertahankan.
    let imageUrl = menuForm.image_url.trim()
    if (menuPhotoRemoved) imageUrl = ''
    if (menuPhotoFile) {
      try {
        const uploaded = await uploadMenuPhoto(menuPhotoFile)
        imageUrl = uploaded.image_url
      } catch (err) {
        setMenuFormError(err.message)
        return
      }
    }
    const payload = {
      category_id: Number(menuForm.category_id),
      name: menuForm.name.trim(),
      description: menuForm.description.trim(),
      price,
      image_url: imageUrl,
      stock,
      is_active: menuForm.is_active,
      tax_rate_type: menuForm.tax_rate_type || 'standard',
      variants,
    }
    setSavingMenu(true)
    setMenuFormError('')
    setActionError('')
    try {
      if (menuForm.id) {
        await updateMenu(menuForm.id, payload)
        setNotice(`Menu ${payload.name} diubah.`)
      } else {
        await createMenu(payload)
        setNotice(`Menu ${payload.name} ditambahkan.`)
      }
      setMenu(await getAdminMenu())
      closeMenuForm()
    } catch (err) {
      if (err instanceof ApiError) setMenuFormError(err.message)
      else setMenuFormError(String(err))
    } finally {
      setSavingMenu(false)
    }
  }

  // Pasang Varian Nasi massal: popup konfirmasi menampilkan daftar
  // kandidat persis yang akan dikirim; backend memeriksa ulang dan
  // melewati yang tidak aman. Pemasangan ulang aman (idempoten) dan
  // grup varian lain tidak diubah.
  function handleInstallRiceVariant() {
    const candidates = menu.filter(isRiceVariantCandidate)
    if (candidates.length === 0) {
      setNotice('Tidak ada menu kandidat varian Nasi (menu aktif bernama/kategori nasi atau paket ayam/bebek/ikan/sate/lele).')
      return
    }
    const list = candidates
      .map((item, index) => `${index + 1}. ${item.name}${hasRiceVariant(item) ? ' (sudah ada, dirapikan bila perlu)' : ''}`)
      .join('\n')
    setConfirmDialog({
      title: 'Pasang Varian Nasi?',
      message: `${candidates.length} menu ini mendapat pilihan Nasi Biasa (+¥0, default) dan Nasi Uduk (+¥100):\n${list}\nVarian lain yang sudah ada tidak diubah.`,
      confirmLabel: `Ya, pasang ke ${candidates.length} menu`,
      run: async () => {
        setInstallingRice(true)
        setActionError('')
        try {
          const result = await installRiceVariant(candidates.map((item) => item.id))
          setMenu(await getAdminMenu())
          const skipped = result.skipped?.length || 0
          setNotice(
            `Varian Nasi terpasang di ${result.applied} menu ` +
            `(baru ${result.created}, dirapikan ${result.updated}, sudah benar ${result.unchanged}` +
            `${skipped ? `, dilewati ${skipped}` : ''}). ` +
            'Pelanggan/kasir sekarang bisa memilih Nasi Uduk +¥100.',
          )
        } catch (err) {
          showError(err)
        } finally {
          setInstallingRice(false)
        }
      },
    })
  }

  async function handleDeleteMenu(item) {
    setConfirmDialog({
      title: `Nonaktifkan menu ${item.name}?`,
      message: 'Menu tidak muncul di pelanggan, tapi data pesanan lama tetap utuh.',
      confirmLabel: 'Nonaktifkan',
      danger: true,
      run: async () => {
        setActionError('')
        try {
          await deleteMenu(item.id)
          setMenu(await getAdminMenu())
          setNotice(`Menu ${item.name} dinonaktifkan.`)
        } catch (err) {
          showError(err)
        }
      },
    })
  }

  async function handleToggleStockHabis(item) {
    const habis = item.stock === 0
    setActionError('')
    try {
      await updateStock(item.id, habis ? -1 : 0)
      setMenu(await getAdminMenu())
      setNotice(habis ? `Menu ${item.name} tersedia lagi.` : `Menu ${item.name} ditandai HABIS, pelanggan tidak bisa pesan.`)
    } catch (err) { showError(err) }
  }

  async function handleToggleMenuActive(item) {
    setConfirmDialog({
      title: item.is_active ? `Nonaktifkan menu ${item.name}?` : `Aktifkan lagi menu ${item.name}?`,
      message: item.is_active
        ? 'Menu disembunyikan dari tampilan dan pelanggan, data tetap di database.'
        : 'Menu tampil lagi di Admin dan pelanggan.',
      confirmLabel: item.is_active ? 'Nonaktifkan' : 'Aktifkan lagi',
      danger: item.is_active,
      run: () => doToggleMenuActive(item),
    })
  }

  async function doToggleMenuActive(item) {
    setActionError('')
    try {
      await updateMenu(item.id, { is_active: !item.is_active })
      setMenu(await getAdminMenu())
      setNotice(`Menu ${item.name} ${item.is_active ? 'dinonaktifkan' : 'diaktifkan lagi'}.`)
    } catch (err) {
      showError(err)
    }
  }

  async function handleSaveSettings(event, confirmed = false) {
    event?.preventDefault()
    const percent = Number(settingsForm.taxPercentText)
    const reducedPercent = Number(settingsForm.taxReducedPercentText)
    if (!Number.isInteger(percent) || percent < 0 || percent > 100 ||
        !Number.isInteger(reducedPercent) || reducedPercent < 0 || reducedPercent > 100) {
      setActionError('Pajak konsumsi harus angka 0 sampai 100.')
      return
    }
    if (!confirmed) {
      setConfirmDialog({ title: 'Simpan pengaturan?', message: 'Pengaturan pengiriman pesanan, pajak, telepon, dan alamat langsung berlaku untuk pesanan baru.', confirmLabel: 'Ya, simpan', run: () => handleSaveSettings(null, true) })
      return
    }
    setSavingSettings(true)
    setActionError('')
    setNotice('')
    try {
      const saved = await updateSettings({
        routing_mode: settingsForm.routing_mode,
        tax_enabled: settingsForm.tax_enabled,
        tax_excluded: settingsForm.tax_excluded,
        tax_percent_standard: percent,
        tax_percent_reduced: reducedPercent,
        restaurant_phone: settingsForm.restaurant_phone.trim(),
        restaurant_address: settingsForm.restaurant_address.trim(),
      })
      setSettings(saved)
      setNotice('Pengaturan disimpan dan langsung berlaku untuk pesanan baru.')
    } catch (err) {
      showError(err)
    } finally {
      setSavingSettings(false)
    }
  }

  async function handleSavePrinterSettings(event, confirmed = false) {
    event?.preventDefault()
    if (printerForm.cashier_printer_enabled && !printerForm.cashier_printer_model.trim()) {
      setActionError('Model printer kasir wajib diisi kalau printer kasir diaktifkan.')
      return
    }
    if (printerForm.kitchen_printer_enabled && !printerForm.kitchen_printer_model.trim()) {
      setActionError('Model printer dapur wajib diisi kalau printer dapur diaktifkan.')
      return
    }
    if (!confirmed) {
      setConfirmDialog({ title: 'Simpan printer & laci?', message: 'Pengaturan printer dan laci langsung berlaku di kasir.', confirmLabel: 'Ya, simpan', run: () => handleSavePrinterSettings(null, true) })
      return
    }
    setSavingPrinter(true)
    setActionError('')
    setNotice('')
    try {
      const saved = await updatePrinterSettings({
        printer_enabled: printerForm.printer_enabled,
        printer_mode: printerForm.printer_mode,
        cashier_printer_enabled: printerForm.cashier_printer_enabled,
        cashier_printer_model: printerForm.cashier_printer_model.trim(),
        cashier_printer_connection: printerForm.cashier_printer_connection,
        cashier_printer_width_mm: Number(printerForm.cashier_printer_width_mm),
        kitchen_printer_enabled: printerForm.kitchen_printer_enabled,
        kitchen_printer_model: printerForm.kitchen_printer_model.trim(),
        kitchen_printer_connection: printerForm.kitchen_printer_connection,
        kitchen_printer_width_mm: Number(printerForm.kitchen_printer_width_mm),
        drawer_enabled: printerForm.drawer_enabled,
        ticket_print_mode: printerForm.ticket_print_mode,
      })
      setSettings((prev) => ({ ...(prev || {}), ...saved }))
      setNotice('Pengaturan printer & laci disimpan.')
    } catch (err) {
      showError(err)
    } finally {
      setSavingPrinter(false)
    }
  }

  async function handleAddUser(event, confirmed = false) {
    event?.preventDefault()
    if (newUsername.trim().length < 3) {
      setActionError('Username minimal 3 karakter.')
      return
    }
    if (newPassword.length < 6) {
      setActionError('Password minimal 6 karakter.')
      return
    }
    if (!confirmed) {
      setConfirmDialog({ title: 'Tambah user?', message: `User "${newUsername.trim()}" dengan jabatan ${newRole} ditambahkan.`, confirmLabel: 'Ya, tambah', run: () => handleAddUser(null, true) })
      return
    }
    setSavingUser(true)
    setActionError('')
    setNotice('')
    try {
      await createUser({ username: newUsername.trim(), password: newPassword, role: newRole })
      const freshUsers = await getUsers()
      setUsers(freshUsers)
      setRoleDrafts(Object.fromEntries(freshUsers.map((u) => [u.id, u.role])))
      setNewUsername('')
      setNewPassword('')
      setNewRole('kasir')
      setNotice(`User ${newUsername.trim()} (${newRole}) ditambahkan.`)
    } catch (err) {
      showError(err)
    } finally {
      setSavingUser(false)
    }
  }

  async function handleSaveRole(user, confirmed = false) {
    const role = roleDrafts[user.id]
    if (!role || role === user.role) return
    if (!confirmed) {
      setConfirmDialog({ title: 'Simpan jabatan?', message: `Jabatan ${user.username} diubah dari ${user.role} menjadi ${role}.`, confirmLabel: 'Ya, simpan', run: () => handleSaveRole(user, true) })
      return
    }
    setActionError('')
    try {
      await updateUser(user.id, { role })
      const freshUsers = await getUsers()
      setUsers(freshUsers)
      setNotice(`Jabatan ${user.username} diubah menjadi ${role}.`)
    } catch (err) {
      showError(err)
    }
  }

  async function handleToggleUserActive(user) {
    const next = !user.is_active
    if (!next) {
      setConfirmDialog({
        title: `Nonaktifkan user ${user.username}?`,
        message: 'User ini tidak bisa login lagi, tapi riwayatnya tetap ada.',
        confirmLabel: 'Nonaktifkan',
        danger: true,
        run: async () => {
          setActionError('')
          try {
            await updateUser(user.id, { is_active: next })
            setUsers(await getUsers())
            setNotice(`User ${user.username} dinonaktifkan.`)
          } catch (err) {
            showError(err)
          }
        },
      })
      return
    }
    setConfirmDialog({
      title: `Aktifkan lagi user ${user.username}?`,
      message: 'User tampil lagi dan bisa login.',
      confirmLabel: 'Aktifkan lagi',
      run: () => doToggleUserActive(user, next),
    })
  }

  async function doToggleUserActive(user, next) {
    setActionError('')
    try {
      await updateUser(user.id, { is_active: next })
      const freshUsers = await getUsers()
      setUsers(freshUsers)
      setNotice(`User ${user.username} ${next ? 'diaktifkan lagi' : 'dinonaktifkan'}.`)
    } catch (err) {
      showError(err)
    }
  }

  async function handleResetPassword(user, confirmed = false) {
    if (resetPassword.length < 6) {
      setActionError('Password baru minimal 6 karakter.')
      return
    }
    if (!confirmed) {
      setConfirmDialog({ title: 'Simpan password baru?', message: `Password ${user.username} diganti. Beri tahu password barunya secara langsung.`, confirmLabel: 'Ya, simpan', run: () => handleResetPassword(user, true) })
      return
    }
    setActionError('')
    try {
      await resetUserPassword(user.id, resetPassword)
      setResetTargetId(null)
      setResetPassword('')
      setNotice(`Password ${user.username} sudah direset. Beri tahu password barunya secara langsung, jangan lewat chat umum.`)
    } catch (err) {
      showError(err)
    }
  }

  async function handleChangeOwnPassword(event, confirmed = false) {
    event?.preventDefault()
    if (newOwnPassword.length < 6) {
      setActionError('Password baru minimal 6 karakter.')
      return
    }
    if (newOwnPassword !== confirmOwnPassword) {
      setActionError('Konfirmasi password baru tidak sama.')
      return
    }
    if (!confirmed) {
      setConfirmDialog({ title: 'Ganti password saya?', message: 'Login berikutnya memakai password baru.', confirmLabel: 'Ya, ganti', run: () => handleChangeOwnPassword(null, true) })
      return
    }
    setSavingOwnPassword(true)
    setActionError('')
    setNotice('')
    try {
      await changeOwnPassword({ currentPassword, newPassword: newOwnPassword })
      setCurrentPassword('')
      setNewOwnPassword('')
      setConfirmOwnPassword('')
      setNotice('Password kamu sudah diganti. Login berikutnya memakai password baru.')
    } catch (err) {
      showError(err)
    } finally {
      setSavingOwnPassword(false)
    }
  }

  const visibleTables = tables.filter((t) => showInactiveTables || t.is_active)
  const visibleUsers = users.filter((u) => showInactiveUsers || u.is_active)
  const visibleMenu = menu.filter((item) => {
    if (!showInactiveMenu && !item.is_active) return false
    const matchesSearch =
      !menuSearch.trim() ||
      item.name.toLowerCase().includes(menuSearch.trim().toLowerCase()) ||
      (item.description || '').toLowerCase().includes(menuSearch.trim().toLowerCase())
    const matchesCategory = menuCategory === 'all' || String(item.category_id) === menuCategory
    return matchesSearch && matchesCategory
  })

  // Navbar mengikuti akun yang login: admin melihat semua tautan,
  // kasir yang membuka /admin melihat navbar kasir (tanpa tautan
  // Admin polos, hanya "Masuk sebagai Admin" untuk ganti akun), dan
  // layar login admin melihat navbar tamu staf.
  const nav = <StaffNavbar current="admin" allowWhenLoggedOut />

  if (!auth) {
    return (
      <div className="admin-page">
        <header className="admin-topbar">
          <div className="admin-topbar-inner">
            <span className="admin-brand">Salira</span>
            {nav}
          </div>
        </header>
        <main className="admin-main admin-main--narrow">
          <section className="admin-login-card">
            <h1>Login Admin</h1>
            <p className="admin-muted">
              Halaman Admin hanya untuk role admin. Akun kasir tidak bisa masuk.
            </p>
            <form onSubmit={handleLogin}>
              <label className="admin-field">
                <span>Username</span>
                <input type="text" autoComplete="username" value={username} onChange={(e) => setUsername(e.target.value)} required />
              </label>
              <label className="admin-field">
                <span>Password</span>
                <input type="password" autoComplete="current-password" value={password} onChange={(e) => setPassword(e.target.value)} required />
              </label>
              {loginError && (
                <p className="admin-alert admin-alert--error" role="alert">
                  {loginError}
                </p>
              )}
              <button type="submit" className="admin-login-button" disabled={loggingIn}>
                {loggingIn ? 'Masuk…' : 'Masuk'}
              </button>
            </form>
          </section>
        </main>
      </div>
    )
  }

  if (!isAdmin) {
    return (
      <div className="admin-page">
        <header className="admin-topbar">
          <div className="admin-topbar-inner">
            <span className="admin-brand">Salira</span>
            {nav}
            <div className="admin-user">
              <span className="admin-muted admin-small">
                {auth.user.username} ({auth.user.role})
              </span>
              <button type="button" className="admin-logout-button" onClick={handleLogout}>
                Keluar
              </button>
            </div>
          </div>
        </header>
        <main className="admin-main admin-main--narrow">
          <section className="admin-card">
            <h1>Khusus Admin</h1>
            <p className="admin-muted">
              Kamu login sebagai {auth.user.username} ({auth.user.role}). Halaman Admin hanya
              untuk akun admin. Keluar lalu login dengan akun admin untuk mengelolanya.
            </p>
            <button type="button" className="admin-login-button" onClick={handleLogout}>
              Keluar dan login sebagai admin
            </button>
          </section>
        </main>
      </div>
    )
  }

  return (
    <div className="admin-page" style={settings?.maintenance_mode ? { boxShadow: 'inset 0 0 0 6px #b3261e', minHeight: '100vh' } : undefined}>
      <header className="admin-topbar">
        <div className="admin-topbar-inner">
          <span className="admin-brand">Salira</span>
          {nav}
          <div className="admin-user">
            <span className="admin-muted admin-small">
              {auth.user.username} ({auth.user.role})
            </span>
            <button type="button" className="admin-logout-button" onClick={handleLogout}>
              Keluar
            </button>
          </div>
        </div>
      </header>
      <main className="admin-main">
        <div className="admin-head" style={{ display: 'flex', alignItems: 'center', gap: 12, flexWrap: 'wrap' }}>
          <h1>Admin Salira</h1>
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
        <div className="admin-tabs" role="tablist" aria-label="Bagian Admin">
          <button type="button" className={`admin-tab${tab === 'meja' ? ' admin-tab--active' : ''}`} onClick={() => setTab('meja')}>
            Meja
          </button>
          <button type="button" className={`admin-tab${tab === 'menu' ? ' admin-tab--active' : ''}`} onClick={() => setTab('menu')}>
            Menu
          </button>
          <button type="button" className={`admin-tab${tab === 'pengaturan' ? ' admin-tab--active' : ''}`} onClick={() => setTab('pengaturan')}>
            Pengaturan
          </button>
          <button type="button" className={`admin-tab${tab === 'user' ? ' admin-tab--active' : ''}`} onClick={() => setTab('user')}>
            User
          </button>
          <button type="button" className={`admin-tab${tab === 'toko' ? ' admin-tab--active' : ''}`} onClick={() => setTab('toko')}>
            Produk Toko
          </button>
          <button type="button" className={`admin-tab${tab === 'tagihan' ? ' admin-tab--active' : ''}`} onClick={() => setTab('tagihan')}>
            Tagihan
          </button>
          <button type="button" className={`admin-tab${tab === 'history' ? ' admin-tab--active' : ''}`} onClick={() => setTab('history')}>
            Riwayat
          </button>
        </div>

        {shopPopup && (
          <div style={{ position: 'fixed', inset: 0, zIndex: 120, background: 'rgba(0,0,0,.45)', display: 'grid', placeItems: 'center', padding: 20 }} role="dialog" aria-modal="true">
            <div style={{ background: '#fff', color: '#3d2314', borderRadius: 20, padding: 28, maxWidth: 380, textAlign: 'center', boxShadow: '0 20px 50px rgba(0,0,0,.35)' }}>
              <strong style={{ fontSize: 22 }}>{shopPopup}</strong>
              <p>Formulir sudah dikosongkan, siap produk berikutnya.</p>
              <button type="button" autoFocus onClick={() => setShopPopup('')} style={{ background: 'transparent', color: '#8b1e24', border: '2px solid #8b1e24', borderRadius: 999, padding: '10px 28px', fontWeight: 800, cursor: 'pointer', marginRight: 8 }}>Batal</button>
              <button type="button" onClick={() => setShopPopup('')} style={{ background: '#8b1e24', color: '#fff', border: 'none', borderRadius: 999, padding: '10px 28px', fontWeight: 800, cursor: 'pointer' }}>OK</button>
            </div>
          </div>
        )}
        {notice && (
          <p className="admin-alert admin-alert--success" role="status">
            {notice}
          </p>
        )}
        {actionError && (
          <p className="admin-alert admin-alert--error" role="alert">
            {actionError}
          </p>
        )}
        {loadError && (
          <p className="admin-alert admin-alert--error" role="alert">
            {loadError}{' '}
            <button type="button" onClick={loadData}>
              Muat ulang
            </button>
          </p>
        )}
        {loading && <p className="admin-muted">Memuat data Admin…</p>}

        {tab === 'meja' && (
          <div className="admin-grid">
            <section className="admin-card">
              <h2>Tambah Meja</h2>
              <p className="admin-muted admin-small">Nomor meja tidak bisa diubah setelah dibuat.</p>
              <form onSubmit={handleAddTable}>
                <label className="admin-field">
                  <span>Nomor meja</span>
                  <input type="number" min="1" inputMode="numeric" value={tableNumber} onChange={(e) => setTableNumber(e.target.value)} required />
                </label>
                <label className="admin-field">
                  <span>Nama meja (opsional)</span>
                  <input type="text" value={tableName} onChange={(e) => setTableName(e.target.value)} placeholder="Meja 9" />
                </label>
                <button type="submit" className="admin-login-button" disabled={savingTable}>
                  {savingTable ? 'Menyimpan…' : 'Tambah Meja'}
                </button>
              </form>
            </section>
            <section className="admin-card">
              <h2>Daftar Meja ({visibleTables.length})</h2>
              <label className="admin-check">
                <input type="checkbox" checked={showInactiveTables} onChange={(e) => setShowInactiveTables(e.target.checked)} />
                Tampilkan meja nonaktif
              </label>
              {visibleTables.length === 0 ? (
                <p className="admin-muted">{tables.length ? 'Tidak ada meja aktif. Centang "Tampilkan meja nonaktif" untuk melihatnya.' : 'Belum ada meja.'}</p>
              ) : (
                <ul className="admin-table-list">
                  {visibleTables.map((table) => (
                    <li key={table.id} className="admin-table-row">
                      {table.is_active ? (
                        <img className="admin-qr" src={tableQRUrl(table.id)} alt={`QR ${table.name}`} width="120" height="120" loading="lazy" />
                      ) : (
                        <div className="admin-qr admin-qr--off" aria-label={`QR ${table.name} nonaktif`}>
                          QR nonaktif
                        </div>
                      )}
                      <div>
                        {editingTableId === table.id ? (
                          <form onSubmit={(e) => handleSaveTableName(e, table)}>
                            <label className="admin-field">
                              <span>Nama meja (nomor {table.number} tidak berubah)</span>
                              <input type="text" value={editingTableName} onChange={(e) => setEditingTableName(e.target.value)} required />
                            </label>
                            <div className="admin-row-actions">
                              <button type="submit" disabled={savingTableEdit}>
                                {savingTableEdit ? 'Menyimpan…' : 'Simpan nama'}
                              </button>
                              <button type="button" onClick={() => setEditingTableId(null)}>
                                Batal
                              </button>
                            </div>
                          </form>
                        ) : (
                          <>
                            <strong>
                              {table.name} · {table.status === 'terisi' ? 'Terisi' : 'Kosong'}
                              {!table.is_active && ' · Nonaktif'}
                            </strong>
                            <p className="admin-muted admin-small">{table.qr_code}</p>
                          </>
                        )}
                        <div className="admin-row-actions">
                          {table.is_active && (
                            <>
                              <button type="button" onClick={() => handleCopyLink(table)}>
                                Salin link
                              </button>
                              <button type="button" onClick={() => handleDownloadQR(table)}>
                                Unduh QR
                              </button>
                              <a href={table.qr_code} target="_blank" rel="noreferrer">
                                Buka halaman pelanggan
                              </a>
                            </>
                          )}
                          {editingTableId !== table.id && (
                            <button type="button" onClick={() => startEditTable(table)}>
                              Ubah nama
                            </button>
                          )}
                          {table.finished && (
                            <button type="button" onClick={() => handleUnlockTable(table)}>
                              Buka kunci meja (sudah selesai)
                            </button>
                          )}
                          <button type="button" onClick={() => handleToggleTable(table)} disabled={savingTableEdit}>
                            {table.is_active ? 'Nonaktifkan meja' : 'Aktifkan lagi'}
                          </button>
                          {!table.has_orders && (
                            <button type="button" className="admin-button--danger" onClick={() => handleDeleteTable(table)}>
                              Hapus permanen
                            </button>
                          )}
                          {table.has_orders && (
                            <span className="admin-muted admin-small">Ada riwayat, tidak bisa dihapus permanen.</span>
                          )}
                        </div>
                      </div>
                    </li>
                  ))}
                </ul>
              )}
            </section>
          </div>
        )}

        {tab === 'menu' && (
          <div className="admin-grid">
            <section className="admin-card" ref={menuFormRef}>
              <h2>{menuForm?.id ? 'Ubah Menu' : 'Tambah Menu'}</h2>
              {!menuForm ? (
                <>
                  <p className="admin-muted">Menu nonaktif disembunyikan dari tampilan. Centang "Tampilkan menu nonaktif" untuk mengaktifkan lagi.</p>
                  <button type="button" className="admin-login-button" onClick={startAddMenu}>
                    + Tambah Menu Baru
                  </button>
                </>
              ) : (
                <form onSubmit={handleSaveMenu}>
                  <label className="admin-field">
                    <span>Nama menu</span>
                    <input type="text" value={menuForm.name} onChange={(e) => setMenuForm({ ...menuForm, name: e.target.value })} required />
                  </label>
                  <label className="admin-field">
                    <span>Kategori</span>
                    <select value={menuForm.category_id} onChange={(e) => setMenuForm({ ...menuForm, category_id: e.target.value })} required>
                      <option value="">Pilih kategori</option>
                      {categories.map((c) => (
                        <option key={c.id} value={c.id}>
                          {c.name}
                        </option>
                      ))}
                    </select>
                  </label>
                  <div className="admin-category-manager">
                    <strong>Kategori menu</strong>
                    <div className="admin-category-chips">
                      {categories.map((c) => (
                        <span key={c.id} className="admin-category-chip">
                          {c.name}
                          <button type="button" aria-label={`Hapus kategori ${c.name}`} onClick={() => setConfirmDialog({
                            title: 'Hapus kategori?',
                            message: `Kategori "${c.name}" dihapus permanen. Hanya bisa kalau tidak ada menu di dalamnya.`,
                            confirmLabel: 'Hapus kategori', danger: true,
                            run: async () => {
                              try { await deleteCategory(c.id); setCategories(await getCategories()) }
                              catch (err) { showError(err) }
                            },
                          })}>×</button>
                        </span>
                      ))}
                    </div>
                    <button type="button" onClick={() => { setNewCategoryName(''); setCategoryPopup('menu') }}>+ Tambah Kategori</button>
                  </div>
                  <label className="admin-field">
                    <span>Deskripsi</span>
                    <input type="text" value={menuForm.description} onChange={(e) => setMenuForm({ ...menuForm, description: e.target.value })} />
                  </label>
                  <label className="admin-field">
                    <span>Harga (¥)</span>
                    <input type="text" inputMode="numeric" value={menuForm.priceText} onChange={(e) => setMenuForm({ ...menuForm, priceText: e.target.value })} placeholder="22000" required />
                  </label>
                  <label className="admin-field">
                    <span>Tarif pajak konsumsi</span>
                    <select value={menuForm.tax_rate_type || 'standard'} onChange={(e) => setMenuForm({ ...menuForm, tax_rate_type: e.target.value })}>
                      <option value="standard">Standar {settings?.tax_percent_standard ?? settings?.tax_percent ?? 10}% (makan di tempat)</option>
                      <option value="reduced">Ringan ※ {settings?.tax_percent_reduced ?? 8}% (軽減税率)</option>
                    </select>
                  </label>
                  <label className="admin-field">
                    <span>Foto (teks URL atau nama file, opsional)</span>
                    {menuPhotoPreview ? (
                      <div className="admin-photo-preview">
                        <MenuPhoto menu={{ id: menuForm.id, name: menuForm.name, image_url: menuPhotoPreview || menuForm.image_url }} />
                      </div>
                    ) : (
                      <p className="admin-muted admin-small">Belum ada foto. Menu contoh tanpa foto memakai foto bawaan.</p>
                    )}
                    <input
                      type="file"
                      accept="image/jpeg,image/png,image/webp"
                      onChange={(e) => handlePhotoFile(e.target.files?.[0])}
                    />
                    {menuPhotoPreview && (
                      <button type="button" onClick={handleRemovePhoto}>
                        Hapus foto
                      </button>
                    )}
                    <p className="admin-muted admin-small">JPG, PNG, atau WebP, maksimal 2 MB. Foto di-upload saat menu disimpan.</p>
                  </label>
                  <p className="admin-muted admin-small">
                    Foto baru harus dicopy manual ke folder <code>frontend/public/menu-photos/</code>.
                    Kalau dikosongkan, pelanggan memakai foto bawaan berdasarkan menu.
                  </p>
                  <fieldset className="admin-variant-group">
                    <legend>Stok</legend>
                    <label className="admin-check">
                      <input type="radio" name="stock-mode" checked={menuForm.stockMode === 'untracked'} onChange={() => setMenuForm({ ...menuForm, stockMode: 'untracked' })} />
                      Tidak dilacak (selalu tersedia)
                    </label>
                    <label className="admin-check">
                      <input type="radio" name="stock-mode" checked={menuForm.stockMode === 'tracked'} onChange={() => setMenuForm({ ...menuForm, stockMode: 'tracked' })} />
                      Dilacak jumlahnya
                    </label>
                    {menuForm.stockMode === 'tracked' && (
                      <input type="number" min="0" inputMode="numeric" value={menuForm.stockText} onChange={(e) => setMenuForm({ ...menuForm, stockText: e.target.value })} placeholder="Sisa porsi" />
                    )}
                  </fieldset>
                  <label className="admin-check">
                    <input type="checkbox" checked={menuForm.is_active} onChange={(e) => setMenuForm({ ...menuForm, is_active: e.target.checked })} />
                    Menu aktif (muncul di pelanggan)
                  </label>
                  <fieldset className="admin-variant-group">
                    <legend>Varian</legend>
                    {menuForm.variants.length === 0 && <p className="admin-muted admin-small">Belum ada varian. Menu tanpa varian langsung bisa dipesan.</p>}
                    {menuForm.variants.map((variant, vi) => (
                      <div key={vi} className="admin-variant-block">
                        <label className="admin-field">
                          <span>Nama grup varian</span>
                          <input type="text" value={variant.name} onChange={(e) => updateVariant(vi, 'name', e.target.value)} placeholder="Level Pedas" />
                        </label>
                        {variant.options.map((option, oi) => (
                          <div key={oi} className="admin-variant-option">
                            <input type="text" value={option.name} onChange={(e) => updateVariantOption(vi, oi, 'name', e.target.value)} placeholder="Nama opsi" aria-label="Nama opsi" />
                            <input type="text" inputMode="numeric" value={option.priceDeltaText} onChange={(e) => updateVariantOption(vi, oi, 'priceDeltaText', e.target.value)} placeholder="+¥" aria-label="Tambahan harga" />
                            <button
                              type="button"
                              onClick={() =>
                                setMenuForm((form) => ({
                                  ...form,
                                  variants: form.variants.map((v, i) =>
                                    i === vi ? { ...v, options: v.options.filter((_, j) => j !== oi) } : v,
                                  ),
                                }))
                              }
                            >
                              Hapus opsi
                            </button>
                          </div>
                        ))}
                        <div className="admin-row-actions">
                          <button
                            type="button"
                            onClick={() =>
                              setMenuForm((form) => ({
                                ...form,
                                variants: form.variants.map((v, i) =>
                                  i === vi ? { ...v, options: [...v.options, { name: '', priceDeltaText: '' }] } : v,
                                ),
                              }))
                            }
                          >
                            + Opsi
                          </button>
                          <button
                            type="button"
                            onClick={() => setMenuForm((form) => ({ ...form, variants: form.variants.filter((_, i) => i !== vi) }))}
                          >
                            Hapus grup varian
                          </button>
                        </div>
                      </div>
                    ))}
                    <button type="button" onClick={() => setMenuForm((form) => ({ ...form, variants: [...form.variants, emptyVariant()] }))}>
                      + Grup Varian
                    </button>
                  </fieldset>
                  {menuFormError && (
                    <p className="admin-alert admin-alert--error" role="alert">
                      {menuFormError}
                    </p>
                  )}
                  <div className="admin-row-actions">
                    <button type="submit" className="admin-button admin-button--primary" disabled={savingMenu}>
                      {savingMenu ? 'Menyimpan…' : menuForm.id ? 'Simpan Perubahan' : 'Tambah Menu'}
                    </button>
                    <button type="button" onClick={closeMenuForm}>
                      Batal
                    </button>
                  </div>
                </form>
              )}
            </section>
            <section className="admin-card">
              <h2>Daftar Menu ({visibleMenu.length})</h2>
              <p className="admin-muted admin-small">
                Pasang pilihan Nasi Biasa (+¥0, default) / Nasi Uduk (+¥100) ke menu nasi dan
                paket lauk sekaligus. Daftar kandidat ditampilkan dulu untuk dikonfirmasi;
                menu bakso/mie/bubur/minuman tidak ikut dan varian lain tidak diubah.
              </p>
              <button
                type="button"
                className="admin-login-button"
                onClick={handleInstallRiceVariant}
                disabled={installingRice}
              >
                {installingRice ? 'Memasang Varian Nasi…' : 'Pasang Varian Nasi'}
              </button>
              <label className="admin-field">
                <span>Cari menu</span>
                <input type="search" value={menuSearch} onChange={(e) => setMenuSearch(e.target.value)} placeholder="Nama atau deskripsi" />
              </label>
              <label className="admin-check">
                <input type="checkbox" checked={showInactiveMenu} onChange={(e) => setShowInactiveMenu(e.target.checked)} />
                Tampilkan menu nonaktif
              </label>
              <label className="admin-field">
                <span>Kategori</span>
                <select value={menuCategory} onChange={(e) => setMenuCategory(e.target.value)}>
                  <option value="all">Semua kategori</option>
                  {categories.map((c) => (
                    <option key={c.id} value={String(c.id)}>
                      {c.name}
                    </option>
                  ))}
                </select>
              </label>
              {visibleMenu.length === 0 ? (
                <p className="admin-muted">Tidak ada menu yang cocok.</p>
              ) : (
                <ul className="admin-menu-list">
                  {visibleMenu.map((item) => (
                    <li key={item.id} className={item.stock === 0 ? 'admin-menu-row admin-menu-row--habis' : 'admin-menu-row'}>
                      <MenuPhoto menu={item} />
                      <div className="admin-menu-main">
                        <strong>
                          {item.name} {item.stock === 0 && <span className="admin-chip admin-chip--habis">HABIS</span>} {!item.is_active && <span className="admin-chip">Nonaktif</span>}
                        </strong>
                        <p className="admin-muted admin-small">
                          {item.category} · {formatYen(item.price)} ·{' '}
                          {item.stock === -1 ? 'Stok tidak dilacak' : item.stock === 0 ? 'Stok habis' : `Sisa ${item.stock}`}
                          {item.variants?.length ? ` · ${item.variants.length} grup varian` : ''}
                        </p>
                        <div className="admin-row-actions">
                          <button type="button" onClick={() => startEditMenu(item)}>
                            Ubah
                          </button>
                          <button type="button" onClick={() => handleToggleStockHabis(item)}>
                            {item.stock === 0 ? 'Tersedia lagi' : 'Stok Habis'}
                          </button>
                          <button type="button" onClick={() => handleToggleMenuActive(item)}>
                            {item.is_active ? 'Nonaktifkan' : 'Aktifkan lagi'}
                          </button>
                          {item.is_active && (
                            <button type="button" className="admin-button--danger" onClick={() => handleDeleteMenu(item)}>
                              Hapus (nonaktifkan)
                            </button>
                          )}
                        </div>
                      </div>
                    </li>
                  ))}
                </ul>
              )}
            </section>
          </div>
        )}

        {tab === 'pengaturan' && (
          <section className="admin-card">
            <h2>Pengaturan</h2>
            <p className="admin-muted">
              Perubahan langsung berlaku untuk pesanan baru. Mengubah pengiriman pesanan mengubah
              layar mana yang menerima pesanan baru: dapur, kasir, atau keduanya.
            </p>
            {settings && (
              <p className="admin-muted admin-small">
                Saat ini: {settings.routing_mode === 'dapur' ? 'Dapur saja' : settings.routing_mode === 'kasir' ? 'Kasir saja' : 'Dapur dan kasir'} ·{' '}
                Pajak konsumsi {settings.tax_enabled ? `standar ${settings.tax_percent_standard ?? settings.tax_percent}% · ringan ※ ${settings.tax_percent_reduced ?? 8}% (aktif, ${settings.tax_excluded === false ? 'harga sudah termasuk pajak' : 'harga belum termasuk pajak'})` : '(nonaktif)'}
              </p>
            )}
            <form onSubmit={handleSaveSettings}>
              <fieldset className="admin-variant-group">
                <legend>Pesanan baru diteruskan ke</legend>
                {[
                  ['dapur', 'Dapur saja'],
                  ['kasir', 'Kasir saja'],
                  ['keduanya', 'Dapur dan kasir'],
                ].map(([value, label]) => (
                  <label key={value} className="admin-check">
                    <input
                      type="radio"
                      name="routing-mode"
                      checked={settingsForm.routing_mode === value}
                      onChange={() => setSettingsForm({ ...settingsForm, routing_mode: value })}
                    />
                    {label}
                  </label>
                ))}
              </fieldset>
              <label className="admin-check">
                <input type="checkbox" checked={settingsForm.tax_enabled} onChange={(e) => setSettingsForm({ ...settingsForm, tax_enabled: e.target.checked })} />
                Pajak konsumsi aktif
              </label>
              <label className="admin-check">
                <input type="checkbox" checked={settingsForm.tax_excluded} onChange={(e) => setSettingsForm({ ...settingsForm, tax_excluded: e.target.checked })} />
                Harga belum termasuk pajak (pajak ditambahkan di atas harga)
              </label>
              <p className="admin-muted admin-small">
                Tidak dicentang berarti harga sudah termasuk pajak: total bayar sama dengan
                jumlah harga, struk hanya menulis rincian pajak di dalamnya (内消費税).
              </p>
              <label className="admin-field">
                <span>Pajak konsumsi standar (%) — makan di tempat</span>
                <input type="number" min="0" max="100" inputMode="numeric" value={settingsForm.taxPercentText} onChange={(e) => setSettingsForm({ ...settingsForm, taxPercentText: e.target.value })} />
              </label>
              <label className="admin-field">
                <span>Pajak konsumsi ringan ※ (%) — 軽減税率, bawa pulang/bahan makanan</span>
                <input type="number" min="0" max="100" inputMode="numeric" value={settingsForm.taxReducedPercentText} onChange={(e) => setSettingsForm({ ...settingsForm, taxReducedPercentText: e.target.value })} />
              </label>
              <p className="admin-muted admin-small">Tarif tiap menu dan produk toko dipilih di form masing-masing. Item tarif ringan ditandai ※ di struk.</p>
              <label className="admin-field">
                <span>Nomor telepon restoran (di struk)</span>
                <input type="tel" value={settingsForm.restaurant_phone} onChange={(e) => setSettingsForm({ ...settingsForm, restaurant_phone: e.target.value })} placeholder="Contoh: 090-0000-0000" />
              </label>
              <label className="admin-field">
                <span>Alamat restoran (di struk)</span>
                <input type="text" value={settingsForm.restaurant_address} onChange={(e) => setSettingsForm({ ...settingsForm, restaurant_address: e.target.value })} placeholder="Alamat lengkap restoran" />
              </label>
              <button type="submit" className="admin-login-button" disabled={savingSettings}>
                {savingSettings ? 'Menyimpan…' : 'Simpan Pengaturan'}
              </button>
            </form>
            <hr />
            <h2>Printer &amp; Laci</h2>
            <p className="admin-muted">
              Saklar utama mematikan printer dan laci sekaligus; pesanan dan
              pembayaran tetap jalan, hanya tidak ada cetak dan laci tidak
              terbuka. Pengaturan ini boleh diubah admin dan kasir.
              Printer kasir yang ada: HS-KH80UL,
              80mm, ESC/POS, USB, di atas laci uang, tersambung ke tablet
              kasir lewat hub USB.
            </p>
            {settings && (
              <p className="admin-muted admin-small">
                Saat ini: {settings.printer_enabled ? 'Printer & laci aktif' : 'Printer & laci nonaktif'} · Mode{' '}
                {settings.printer_mode === 'pisah' ? 'pisah' : 'gabung'} · Printer kasir{' '}
                {settings.cashier_printer_enabled ? `${settings.cashier_printer_model || '(tanpa model)'} (${settings.cashier_printer_width_mm}mm)` : 'nonaktif'} · Printer dapur{' '}
                {settings.kitchen_printer_enabled ? `${settings.kitchen_printer_model || '(tanpa model)'} (${settings.kitchen_printer_width_mm}mm)` : 'belum terpasang/nonaktif'} · Laci{' '}
                {settings.drawer_enabled ? 'aktif' : 'nonaktif'}
              </p>
            )}
            <form onSubmit={handleSavePrinterSettings}>
              <label className="admin-check">
                <input type="checkbox" checked={printerForm.printer_enabled} onChange={(e) => setPrinterForm({ ...printerForm, printer_enabled: e.target.checked })} />
                Printer &amp; laci aktif (saklar utama untuk semuanya)
              </label>
              <fieldset className="admin-variant-group">
                <legend>Mode printer &amp; laci saat bayar lunas</legend>
                {[
                  ['gabung', 'Gabung — cetak struk dan buka laci sekaligus'],
                  ['pisah', 'Pisah — cetak dan buka laci diatur terpisah, tetap otomatis tanpa tombol manual'],
                ].map(([value, label]) => (
                  <label key={value} className="admin-check">
                    <input
                      type="radio"
                      name="printer-mode"
                      checked={printerForm.printer_mode === value}
                      onChange={() => setPrinterForm({ ...printerForm, printer_mode: value })}
                    />
                    {label}
                  </label>
                ))}
              </fieldset>
              <fieldset className="admin-variant-group">
                <legend>Tiket pesanan dapur dicetak di</legend>
                {[
                  ['gabung', 'Dapur + kasir satu printer — tiket pesanan dan struk bayar tercetak di printer kasir'],
                  ['dapur', 'Printer dapur sendiri — tiket di dapur, struk di kasir'],
                  ['kasir', 'Tidak dicetak — hanya struk bayar di kasir'],
                ].map(([value, label]) => (
                  <label key={value} className="admin-check">
                    <input
                      type="radio"
                      name="ticket-print-mode"
                      checked={printerForm.ticket_print_mode === value}
                      onChange={() => setPrinterForm({ ...printerForm, ticket_print_mode: value })}
                    />
                    {label}
                  </label>
                ))}
              </fieldset>
              <fieldset className="admin-variant-group">
                <legend>Printer kasir</legend>
                <label className="admin-check">
                  <input type="checkbox" checked={printerForm.cashier_printer_enabled} onChange={(e) => setPrinterForm({ ...printerForm, cashier_printer_enabled: e.target.checked })} />
                  Printer kasir aktif
                </label>
                <label className="admin-field">
                  <span>Model printer kasir</span>
                  <input type="text" value={printerForm.cashier_printer_model} onChange={(e) => setPrinterForm({ ...printerForm, cashier_printer_model: e.target.value })} placeholder="HS-KH80UL" />
                </label>
                <label className="admin-field">
                  <span>Sambungan printer kasir</span>
                  <select value={printerForm.cashier_printer_connection} onChange={(e) => setPrinterForm({ ...printerForm, cashier_printer_connection: e.target.value })}>
                    <option value="usb">USB</option>
                    <option value="ethernet">Ethernet</option>
                    <option value="bluetooth">Bluetooth</option>
                  </select>
                </label>
                <label className="admin-field">
                  <span>Lebar kertas printer kasir</span>
                  <select value={printerForm.cashier_printer_width_mm} onChange={(e) => setPrinterForm({ ...printerForm, cashier_printer_width_mm: Number(e.target.value) })}>
                    <option value={80}>80mm</option>
                    <option value={58}>58mm</option>
                  </select>
                </label>
              </fieldset>
              <fieldset className="admin-variant-group">
                <legend>Printer dapur (rencana, belum terpasang)</legend>
                <label className="admin-check">
                  <input type="checkbox" checked={printerForm.kitchen_printer_enabled} onChange={(e) => setPrinterForm({ ...printerForm, kitchen_printer_enabled: e.target.checked })} />
                  Printer dapur aktif
                </label>
                <label className="admin-field">
                  <span>Model printer dapur</span>
                  <input type="text" value={printerForm.kitchen_printer_model} onChange={(e) => setPrinterForm({ ...printerForm, kitchen_printer_model: e.target.value })} placeholder="Belum ada" />
                </label>
                <label className="admin-field">
                  <span>Sambungan printer dapur</span>
                  <select value={printerForm.kitchen_printer_connection} onChange={(e) => setPrinterForm({ ...printerForm, kitchen_printer_connection: e.target.value })}>
                    <option value="usb">USB</option>
                    <option value="ethernet">Ethernet</option>
                    <option value="bluetooth">Bluetooth</option>
                  </select>
                </label>
                <label className="admin-field">
                  <span>Lebar kertas printer dapur</span>
                  <select value={printerForm.kitchen_printer_width_mm} onChange={(e) => setPrinterForm({ ...printerForm, kitchen_printer_width_mm: Number(e.target.value) })}>
                    <option value={80}>80mm</option>
                    <option value={58}>58mm</option>
                  </select>
                </label>
              </fieldset>
              <label className="admin-check">
                <input type="checkbox" checked={printerForm.drawer_enabled} onChange={(e) => setPrinterForm({ ...printerForm, drawer_enabled: e.target.checked })} />
                Laci uang aktif (terbuka otomatis setelah bayar tunai lunas, tanpa tombol manual)
              </label>
              <button type="submit" className="admin-login-button" disabled={savingPrinter}>
                {savingPrinter ? 'Menyimpan…' : 'Simpan Printer & Laci'}
              </button>
            </form>
          </section>
        )}

        {tab === 'user' && (
          <div className="admin-grid">
            <section className="admin-card">
              <h2>Tambah User</h2>
              <form onSubmit={handleAddUser}>
                <label className="admin-field">
                  <span>Username (minimal 3 karakter, unik)</span>
                  <input type="text" value={newUsername} onChange={(e) => setNewUsername(e.target.value)} required />
                </label>
                <label className="admin-field">
                  <span>Password (minimal 6 karakter)</span>
                  <input type="password" autoComplete="new-password" value={newPassword} onChange={(e) => setNewPassword(e.target.value)} required />
                </label>
                <label className="admin-field">
                  <span>Jabatan</span>
                  <select value={newRole} onChange={(e) => setNewRole(e.target.value)}>
                    <option value="kasir">Kasir</option>
                    <option value="admin">Admin</option>
                  </select>
                </label>
                <button type="submit" className="admin-login-button" disabled={savingUser}>
                  {savingUser ? 'Menyimpan…' : 'Tambah User'}
                </button>
              </form>
              <h2>Ganti Password Saya</h2>
              <p className="admin-muted admin-small">Password lama harus benar. Setelah diganti, login berikutnya memakai password baru.</p>
              <form onSubmit={handleChangeOwnPassword}>
                <label className="admin-field">
                  <span>Password lama</span>
                  <input type="password" autoComplete="current-password" value={currentPassword} onChange={(e) => setCurrentPassword(e.target.value)} required />
                </label>
                <label className="admin-field">
                  <span>Password baru (minimal 6 karakter)</span>
                  <input type="password" autoComplete="new-password" value={newOwnPassword} onChange={(e) => setNewOwnPassword(e.target.value)} required />
                </label>
                <label className="admin-field">
                  <span>Konfirmasi password baru</span>
                  <input type="password" autoComplete="new-password" value={confirmOwnPassword} onChange={(e) => setConfirmOwnPassword(e.target.value)} required />
                </label>
                <button type="submit" className="admin-login-button" disabled={savingOwnPassword}>
                  {savingOwnPassword ? 'Menyimpan…' : 'Ganti Password Saya'}
                </button>
              </form>
            </section>
            <section className="admin-card">
              <h2>Daftar User ({visibleUsers.length})</h2>
              <label className="admin-check">
                <input type="checkbox" checked={showInactiveUsers} onChange={(e) => setShowInactiveUsers(e.target.checked)} />
                Tampilkan user nonaktif
              </label>
              <p className="admin-muted admin-small">User dinonaktifkan, tidak dihapus, supaya riwayat tetap utuh.</p>
              {visibleUsers.length === 0 ? (
                <p className="admin-muted">{users.length ? 'Tidak ada user aktif yang tampil.' : 'Belum ada user.'}</p>
              ) : (
                <ul className="admin-user-list">
                  {visibleUsers.map((user) => {
                    const isSelf = auth.user.id === user.id
                    return (
                      <li key={user.id} className="admin-user-row">
                        <div>
                          <strong>
                            {user.username} {isSelf && <span className="admin-chip">Ini kamu</span>}
                          </strong>
                          <p className="admin-muted admin-small">
                            {user.role} · {user.is_active ? 'Aktif' : 'Nonaktif'} · dibuat {new Date(user.created_at).toLocaleString('id-ID')}
                          </p>
                        </div>
                        <label className="admin-field">
                          <span>Jabatan</span>
                          <select value={roleDrafts[user.id] || user.role} disabled={isSelf} onChange={(e) => setRoleDrafts({ ...roleDrafts, [user.id]: e.target.value })}>
                            <option value="kasir">Kasir</option>
                            <option value="admin">Admin</option>
                          </select>
                        </label>
                        <div className="admin-row-actions">
                          <button type="button" disabled={isSelf || (roleDrafts[user.id] || user.role) === user.role} onClick={() => handleSaveRole(user)}>
                            Simpan jabatan
                          </button>
                          <button type="button" disabled={isSelf} onClick={() => handleToggleUserActive(user)}>
                            {user.is_active ? 'Nonaktifkan' : 'Aktifkan lagi'}
                          </button>
                          {!isSelf &&
                            (resetTargetId === user.id ? (
                              <span className="admin-inline-form">
                                <input
                                  type="password"
                                  autoComplete="new-password"
                                  value={resetPassword}
                                  onChange={(e) => setResetPassword(e.target.value)}
                                  placeholder="Password baru (min. 6)"
                                  aria-label="Password baru"
                                />
                                <button type="button" onClick={() => handleResetPassword(user)}>
                                  Simpan password
                                </button>
                                <button
                                  type="button"
                                  onClick={() => {
                                    setResetTargetId(null)
                                    setResetPassword('')
                                  }}
                                >
                                  Batal
                                </button>
                              </span>
                            ) : (
                              <button
                                type="button"
                                onClick={() => {
                                  setResetTargetId(user.id)
                                  setResetPassword('')
                                }}
                              >
                                Reset password
                              </button>
                            ))}
                        </div>
                      </li>
                    )
                  })}
                </ul>
              )}
            </section>
          </div>
        )}

                {tab === 'toko' && (
          <div className="admin-shop-layout">
          <section className="admin-card" aria-label="Form produk toko" ref={shopFormRef}>
            <h2>Produk Toko</h2>
            <p className="admin-muted admin-small">Stok -1 = tidak dilacak, 0 = habis.</p>
            <form onSubmit={handleSaveShopProduct}>
              <label className="admin-field"><span>Nama produk</span>
                <input type="text" value={shopForm.name} onChange={(e) => setShopForm({ ...shopForm, name: e.target.value })} required />
              </label>
              <label className="admin-field"><span>Kategori</span>
                <select value={shopForm.category_id} onChange={(e) => setShopForm({ ...shopForm, category_id: e.target.value })} required>
                  {shopCategories.map((c) => <option key={c.id} value={c.id}>{c.name}</option>)}
                </select>
              </label>
              <label className="admin-field"><span>Harga (yen)</span>
                <input type="number" min="0" inputMode="numeric" value={shopForm.price} onChange={(e) => setShopForm({ ...shopForm, price: e.target.value })} required />
              </label>
              <label className="admin-field"><span>Tarif pajak konsumsi</span>
                <select value={shopForm.tax_rate_type || 'reduced'} onChange={(e) => setShopForm({ ...shopForm, tax_rate_type: e.target.value })}>
                  <option value="reduced">Ringan ※ {settings?.tax_percent_reduced ?? 8}% (軽減税率)</option>
                  <option value="standard">Standar {settings?.tax_percent_standard ?? settings?.tax_percent ?? 10}%</option>
                </select>
              </label>
              <label className="admin-field"><span>Stok (-1 tidak dilacak)</span>
                <input type="number" min="-1" inputMode="numeric" value={shopForm.stock} onChange={(e) => setShopForm({ ...shopForm, stock: e.target.value })} />
              </label>
              <label className="admin-field"><span>Foto produk (opsional)</span>
                <input key={shopPhotoKey} ref={shopPhotoInputRef} type="file" accept="image/jpeg,image/png,image/webp" onChange={(e) => handleShopPhoto(e.target.files?.[0])} />
              </label>
              {shopForm.image_url && (<div><img src={shopForm.image_url} alt="Foto produk" style={{ width: 120, height: 90, objectFit: 'cover', borderRadius: 12 }} /><p className="admin-muted admin-small">Foto terpasang. Simpan untuk memakai foto ini.</p></div>)}
              <label className="admin-check">
                <input type="checkbox" checked={Boolean(shopForm.promo_enabled)} onChange={(e) => setShopForm({ ...shopForm, promo_enabled: e.target.checked })} />
                Promo paket otomatis (produk yang sama saja)
              </label>
              {shopForm.promo_enabled && (
                <div className="admin-promo-fields">
                  <label className="admin-field"><span>Jumlah per paket</span>
                    <input type="number" min="2" max="99" inputMode="numeric" value={shopForm.promo_qty} onChange={(e) => setShopForm({ ...shopForm, promo_qty: e.target.value })} />
                  </label>
                  <label className="admin-field"><span>Harga paket (yen)</span>
                    <input type="number" min="1" inputMode="numeric" value={shopForm.promo_price} onChange={(e) => setShopForm({ ...shopForm, promo_price: e.target.value })} placeholder="Contoh: 1000" />
                  </label>
                  <p className="admin-muted admin-small">Contoh: satuan ¥350, paket 3 = ¥1.000. Beli 4 = ¥1.350, beli 6 = ¥2.000.</p>
                </div>
              )}
              <label className="admin-check">
                <input type="checkbox" checked={shopForm.is_active} onChange={(e) => setShopForm({ ...shopForm, is_active: e.target.checked })} />
                Produk aktif (tampil di kasir)
              </label>
              <button type="submit" className="admin-login-button" disabled={shopBusy}>
                {shopBusy ? 'Menyimpan…' : shopForm.id ? 'Simpan Perubahan Produk' : 'Tambah Produk Toko'}
              </button>
              {shopForm.id && (
                <button type="button" onClick={() => { setShopForm({ id: null, category_id: shopForm.category_id, name: '', price: '', stock: '-1', image_url: '', is_active: true, tax_rate_type: 'reduced', promo_enabled: false, promo_qty: '3', promo_price: '' }); setShopPhotoKey((k) => k + 1) }}>
                  Batal ubah
                </button>
              )}
            </form>
            <div className="admin-category-manager">
              <strong>Kategori toko</strong>
              <div className="admin-category-chips">
                {shopCategories.map((c) => <span key={c.id} className="admin-category-chip">{c.name}</span>)}
              </div>
              <button type="button" onClick={() => { setNewCategoryName(''); setCategoryPopup('toko') }}>+ Tambah Kategori Toko</button>
            </div>
          </section>
          <section className="admin-card" aria-label="Daftar produk toko">
            <h2>Daftar Produk ({shopProducts.length})</h2>
            <label className="admin-field"><span>Cari produk toko</span>
              <input type="search" value={shopSearch} onChange={(e) => setShopSearch(e.target.value)} placeholder="Ketik nama produk" />
            </label>
            <div className="admin-filter-row" role="group" aria-label="Filter kategori produk">
              <button type="button" aria-pressed={shopFilterCategory === 'all'} className={shopFilterCategory === 'all' ? 'admin-tab admin-tab--active' : 'admin-tab'} onClick={() => setShopFilterCategory('all')}>{shopFilterCategory === 'all' ? '✓ ' : ''}Semua kategori</button>
              {shopCategories.map((c) => (
                <button key={c.id} type="button" aria-pressed={shopFilterCategory === String(c.id)} className={shopFilterCategory === String(c.id) ? 'admin-tab admin-tab--active' : 'admin-tab'} onClick={() => setShopFilterCategory(String(c.id))}>{shopFilterCategory === String(c.id) ? '✓ ' : ''}{c.name}</button>
              ))}
            </div>
            <div className="admin-filter-row" role="group" aria-label="Filter status dan stok produk">
              {[['all','Semua status'],['aktif','Aktif'],['nonaktif','Nonaktif']].map(([v,label]) => (
                <button key={v} type="button" aria-pressed={shopFilterStatus === v} className={shopFilterStatus === v ? 'admin-tab admin-tab--active' : 'admin-tab'} onClick={() => setShopFilterStatus(v)}>{shopFilterStatus === v ? '✓ ' : ''}{label}</button>
              ))}
              {[['all','Semua stok'],['habis','Habis'],['ada','Masih ada']].map(([v,label]) => (
                <button key={v} type="button" aria-pressed={shopFilterStock === v} className={shopFilterStock === v ? 'admin-tab admin-tab--active' : 'admin-tab'} onClick={() => setShopFilterStock(v)}>{shopFilterStock === v ? '✓ ' : ''}{label}</button>
              ))}
              <button type="button" className="admin-tab" disabled={shopFilterCategory === 'all' && shopFilterStatus === 'aktif' && shopFilterStock === 'all'} onClick={() => { setShopFilterCategory('all'); setShopFilterStatus('aktif'); setShopFilterStock('all') }}>Reset Filter</button>
            </div>
            <ul className="admin-history-list">
              {shopProducts
                .filter((p) => p.name.toLowerCase().includes(shopSearch.trim().toLowerCase()))
                .filter((p) => shopFilterCategory === 'all' || String(p.category_id) === shopFilterCategory)
                .filter((p) => shopFilterStatus === 'all' || (shopFilterStatus === 'aktif' ? p.is_active : !p.is_active))
                .filter((p) => shopFilterStock === 'all' || (shopFilterStock === 'habis' ? p.stock === 0 : p.stock !== 0))
                .map((p) => (
                <li key={p.id} className="admin-history-row">
                  {p.image_url ? <img src={p.image_url} alt="" className="admin-shop-thumb" /> : <span className="admin-shop-thumb admin-shop-thumb--placeholder">{p.name.charAt(0)}</span>}
                  <div style={{ flex: 1 }}>
                    <strong>{p.name} · {formatYen(p.price)}</strong>
                    <p className="admin-muted admin-small">{p.category} · Stok {p.stock === -1 ? 'tidak dilacak' : p.stock} · {p.is_active ? 'Aktif' : 'Nonaktif'}{p.promo_enabled ? ` · Promo ${p.promo_qty} = ${formatYen(p.promo_price)}` : ''}</p>
                  </div>
                  <div className="admin-row-actions">
                    <button type="button" onClick={() => { setShopForm({ id: p.id, category_id: String(p.category_id), name: p.name, price: String(p.price), stock: String(p.stock), image_url: p.image_url || '', is_active: p.is_active, tax_rate_type: p.tax_rate_type || 'reduced', promo_enabled: Boolean(p.promo_enabled), promo_qty: String(p.promo_qty || 3), promo_price: p.promo_price ? String(p.promo_price) : '' }); scrollToForm(shopFormRef) }}>Ubah</button>
                    {!p.is_active && (
                      <button type="button" onClick={() => setConfirmDialog({
                        title: `Aktifkan lagi produk ${p.name}?`,
                        message: `Produk "${p.name}" tampil lagi di kasir.`,
                        confirmLabel: 'Aktifkan lagi',
                        run: async () => {
                          try {
                            await updateShopProduct(p.id, { category_id: p.category_id, name: p.name, price: p.price, stock: p.stock, image_url: p.image_url || '', is_active: true, tax_rate_type: p.tax_rate_type || 'reduced', promo_enabled: Boolean(p.promo_enabled), promo_qty: p.promo_qty || 0, promo_price: p.promo_price || 0 })
                            await loadShop()
                            setNotice(`Produk ${p.name} diaktifkan lagi.`)
                          } catch (err) { showError(err) }
                        },
                      })}>Aktifkan lagi</button>
                    )}
                    <button type="button" className="admin-button--danger" onClick={() => setConfirmDialog({
                      title: 'Hapus produk toko?',
                      message: `Produk "${p.name}" dihapus. Kalau sudah pernah terjual, produk hanya dinonaktifkan supaya riwayat tetap utuh.`, 
                      confirmLabel: 'Hapus produk', danger: true,
                      run: async () => {
                        try { await deleteShopProduct(p.id); await loadShop() } catch (err) { showError(err) }
                      },
                    })}>Hapus</button>
                  </div>
                </li>
              ))}
            </ul>
          </section>
          </div>
        )}

        {tab === 'tagihan' && (
          <section className="admin-card">
            <h2>Tagihan belum lunas</h2>
            <p className="admin-muted">Batalkan tagihan hanya untuk yang belum bayar. Dapur diberi tahu, meja terbuka, dan pembatalan tercatat di Riwayat.</p>
            <button type="button" onClick={loadAdminBills} disabled={adminBillsLoading}>
              {adminBillsLoading ? 'Memuat…' : 'Muat ulang'}
            </button>
            {adminBills.length === 0 ? (
              <p className="admin-muted">Tidak ada tagihan belum lunas.</p>
            ) : (
              <ul className="admin-history-list">
                {adminBills.map((bill) => (
                  <li key={bill.table_id} className="admin-history-row">
                    <div>
                      <strong>Meja {bill.table_number} · {bill.bill_code} · {formatYen(bill.total)}</strong>
                      <p className="admin-muted admin-small">
                        {(bill.orders || []).length} pesanan
                        {(bill.shop_items || []).filter((item) => item.line_status !== 'voided').length > 0 ? ` · ${(bill.shop_items || []).filter((item) => item.line_status !== 'voided').length} barang toko` : ''}
                        {bill.promo_discount ? ` · Promo -${formatYen(bill.promo_discount)}` : ''}
                        {bill.finished ? ' · Sudah selesai' : ''}
                      </p>
                    </div>
                    <button type="button" className="admin-button--danger" onClick={() => { setCancelTarget(bill); setCancelReason(''); setCancelError('') }}>
                      Batalkan Tagihan
                    </button>
                  </li>
                ))}
              </ul>
            )}
          </section>
        )}

        {tab === 'history' && (
          <section className="admin-card">
            <h2>Riwayat pembayaran</h2>
            <p className="admin-muted">Edit History adalah koreksi tercatat: data lama tersimpan sebelum-sesudah. Menghapus riwayat hanya menghapus catatan pembayaran; audit pembatalan tidak ikut terhapus.</p>
            <div className="admin-history-filters">
              <label className="admin-field">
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
                <label className="admin-field">
                  <span>Tanggal</span>
                  <input type="date" value={historyDay} onChange={(e) => setHistoryDay(e.target.value)} />
                </label>
              )}
              {historyMode === 'bulan' && (
                <label className="admin-field">
                  <span>Bulan</span>
                  <input type="month" value={historyMonth} onChange={(e) => setHistoryMonth(e.target.value)} />
                </label>
              )}
              {historyMode === 'tahun' && (
                <label className="admin-field">
                  <span>Tahun</span>
                  <input type="number" min="2000" max="2100" value={historyYear} onChange={(e) => setHistoryYear(e.target.value)} placeholder="2026" />
                </label>
              )}
              {historyMode === 'rentang' && (
                <>
                  <label className="admin-field">
                    <span>Dari tanggal</span>
                    <input type="date" value={historyFrom} onChange={(e) => setHistoryFrom(e.target.value)} />
                  </label>
                  <label className="admin-field">
                    <span>Sampai tanggal</span>
                    <input type="date" value={historyTo} onChange={(e) => setHistoryTo(e.target.value)} />
                  </label>
                </>
              )}
              <label className="admin-field">
                <span>Nomor meja (opsional)</span>
                <input type="number" min="1" value={historyTable} onChange={(e) => setHistoryTable(e.target.value)} placeholder="Semua meja" />
              </label>
              <button type="button" onClick={loadAdminHistory}>
                Muat ulang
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
                onClick={() => handleRecap('pdf')}
              >
                {rekapLoading === 'pdf' ? 'Menyiapkan…' : 'Unduh PDF'}
              </button>
              {history.length > 0 && (
                <button type="button" className="admin-button--danger" onClick={handleDeleteHistoryRange}>
                  Hapus riwayat hasil filter ({history.length})
                </button>
              )}
            </div>
            {historyError && (
              <p className="admin-alert admin-alert--error" role="alert">
                {historyError}
              </p>
            )}
            {historyLoading ? (
              <p className="admin-muted">Memuat riwayat…</p>
            ) : history.length === 0 ? (
              <p className="admin-muted">Tidak ada riwayat untuk filter ini.</p>
            ) : (
              <ul className="admin-history-list">
                {history.map((row) => (
                  <li key={row.payment_id} className="admin-history-row">
                    <div>
                      <strong>
                        {row.bill_code} · {row.source === 'toko' ? 'Toko' : row.source === 'tabehodai' ? 'Tabehodai' : row.source === 'batal' ? `Batal · Meja ${row.table_number}` : `Meja ${row.table_number}`}{row.corrected ? ' · Terkoreksi' : ''} · {row.source === 'batal' ? 'Dibatalkan' : formatYen(row.total)}
                      </strong>
                      <p className="admin-muted admin-small">
                        {row.source === 'batal' ? 'Waktu batal' : 'Waktu bayar'}: {new Date(row.created_at).toLocaleString('id-ID')} · {row.source === 'batal' ? 'Dibatalkan oleh' : 'Kasir'}: {row.cashier || '-'}{row.source === 'batal' ? '' : ` · Dibayar ${formatYen(row.amount_paid)}, kembalian ${formatYen(row.change_amount)} · Pajak konsumsi ${row.tax_percent}%${row.promo_discount ? ` · Promo -${formatYen(row.promo_discount)}` : ''}`}{row.tax_note ? ` · ${row.source === 'batal' ? 'Alasan: ' : ''}${row.tax_note}` : ''}
                      </p>
                      <button type="button" onClick={async () => {
                        if (historyOpen[row.payment_id]) { setHistoryOpen((prev) => ({ ...prev, [row.payment_id]: null })); return }
                        try { const d = await getHistoryDetail(row.payment_id); setHistoryOpen((prev) => ({ ...prev, [row.payment_id]: d })) }
                        catch (err) { setHistoryOpen((prev) => ({ ...prev, [row.payment_id]: { items: [{ name: err.message, qty: 0, price: 0, subtotal: 0 }], corrections: [] } })) }
                      }}>{historyOpen[row.payment_id] ? 'Tutup isi pesanan ▴' : 'Lihat isi pesanan ▾'}</button>
                      {historyOpen[row.payment_id] && (
                        <HistoryDetailView detail={historyOpen[row.payment_id]} />
                      )}
                    </div>
                    {row.source !== 'batal' && (
                      <div className="admin-row-actions">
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
                        <button type="button" onClick={() => openHistoryCorrection(row)}>Edit History</button>
                        <button type="button" className="admin-button--danger" onClick={() => handleDeleteHistoryItem(row)}>
                          Hapus
                        </button>
                      </div>
                    )}
                  </li>
                ))}
              </ul>
            )}
          </section>
        )}
      </main>
      {companyTarget && (
        <CompanyReceiptDialog
          target={companyTarget}
          onClose={() => setCompanyTarget(null)}
          onDone={(result, name) => setNotice(`Struk perusahaan ${name} tercetak, laci tidak dibuka.`)}
        />
      )}
      {cancelTarget && (
        <div className="admin-popup-backdrop" role="dialog" aria-modal="true" aria-label="Batalkan tagihan">
          <div className="admin-popup admin-popup--wide">
            <h3>Batalkan Tagihan?</h3>
            <p>Tagihan <strong>{cancelTarget.bill_code}</strong> Meja {cancelTarget.table_number} sebesar <strong>{formatYen(cancelTarget.total)}</strong> dibatalkan seluruhnya. Dapur diberi tahu, meja terbuka, stok toko tidak berkurang, dan audit tersimpan di Riwayat.</p>
            <label className="admin-field"><span>Alasan batal (wajib)</span>
              <input type="text" value={cancelReason} maxLength={200} onChange={(e) => setCancelReason(e.target.value)} placeholder="Contoh: tamu pergi / salah meja" />
            </label>
            {cancelError && <p className="admin-alert admin-alert--error" role="alert">{cancelError}</p>}
            <div className="admin-row-actions">
              <button type="button" autoFocus disabled={cancelBusy} onClick={() => setCancelTarget(null)}>Batal</button>
              <button type="button" className="admin-button--danger" disabled={cancelBusy || !cancelReason.trim()} onClick={confirmCancelAdminBill}>
                {cancelBusy ? 'Membatalkan…' : 'Konfirmasi Batalkan Tagihan'}
              </button>
            </div>
          </div>
        </div>
      )}
      {historyCorrection && (
        <div className="admin-popup-backdrop" role="dialog" aria-modal="true" aria-label="Edit History">
          <div className="admin-popup admin-popup--wide admin-correction-popup">
            <h3>Edit History {historyCorrection.row.bill_code}</h3>
            <p className="admin-muted admin-small">
              Koreksi tercatat khusus Admin. Total sekarang {formatYen(historyCorrection.row.total)}.
              Data lama tetap tersimpan sebagai sebelum, hasil baru sebagai sesudah.
              Pajak, promo, dan stok dihitung ulang server. Qty 0 menghapus item dari total.
            </p>
            <div className="admin-correction-grid">
              <label className="admin-field"><span>Tanggal</span>
                <input type="date" value={historyCorrection.date} onChange={(e) => setHistoryCorrection({ ...historyCorrection, date: e.target.value })} />
              </label>
              <label className="admin-field"><span>Uang dibayar (yen)</span>
                <input type="number" min="0" inputMode="numeric" value={historyCorrection.amountPaid} onChange={(e) => setHistoryCorrection({ ...historyCorrection, amountPaid: e.target.value })} />
              </label>
            </div>
            <div className="admin-correction-items">
              {historyCorrection.items.map((item, index) => (
                <div key={item.id ?? index} className="admin-correction-item">
                  <label className="admin-field"><span>Nama item</span>
                    <input type="text" value={item.name} onChange={(e) => {
                      const items = [...historyCorrection.items]; items[index] = { ...items[index], name: e.target.value }
                      setHistoryCorrection({ ...historyCorrection, items })
                    }} />
                  </label>
                  <label className="admin-field"><span>Qty</span>
                    <input type="number" min="0" max="999" inputMode="numeric" value={item.qtyText} onChange={(e) => {
                      const items = [...historyCorrection.items]; items[index] = { ...items[index], qtyText: e.target.value }
                      setHistoryCorrection({ ...historyCorrection, items })
                    }} />
                  </label>
                  <label className="admin-field"><span>Harga satuan (yen)</span>
                    <input type="number" min="0" inputMode="numeric" value={item.priceText} onChange={(e) => {
                      const items = [...historyCorrection.items]; items[index] = { ...items[index], priceText: e.target.value }
                      setHistoryCorrection({ ...historyCorrection, items })
                    }} />
                  </label>
                </div>
              ))}
            </div>
            <label className="admin-field"><span>Alasan koreksi (wajib)</span>
              <input type="text" value={historyCorrection.reason} maxLength={200} onChange={(e) => setHistoryCorrection({ ...historyCorrection, reason: e.target.value })} placeholder="Contoh: tanggal salah catat / qty sebenarnya 4" />
            </label>
            {correctionError && <p className="admin-alert admin-alert--error" role="alert">{correctionError}</p>}
            <div className="admin-row-actions">
              <button type="button" autoFocus disabled={correctionBusy} onClick={() => setHistoryCorrection(null)}>Batal</button>
              <button type="button" className="admin-login-button" disabled={correctionBusy || !historyCorrection.reason.trim()} onClick={confirmHistoryCorrection}>
                {correctionBusy ? 'Menyimpan…' : 'Konfirmasi Koreksi History'}
              </button>
            </div>
          </div>
        </div>
      )}
      {categoryPopup && (
        <div className="admin-popup-backdrop" role="dialog" aria-modal="true">
          <div className="admin-popup">
            <h3>{categoryPopup === 'menu' ? 'Tambah Kategori Menu' : 'Tambah Kategori Toko'}</h3>
            <label className="admin-field"><span>Nama kategori</span>
              <input type="text" value={newCategoryName} onChange={(e) => setNewCategoryName(e.target.value)} placeholder="Contoh: Minuman" />
            </label>
            <div className="admin-row-actions">
              <button type="button" autoFocus onClick={() => { setCategoryPopup(null); setNewCategoryName('') }}>Batal</button>
              <button type="button" className="admin-login-button" disabled={!newCategoryName.trim()} onClick={async () => {
                try {
                  if (categoryPopup === 'menu') { await createCategory(newCategoryName.trim()); setCategories(await getCategories()) }
                  else { await createShopCategory(newCategoryName.trim()); await loadShop() }
                  setCategoryPopup(null); setNewCategoryName('')
                } catch (err) { showError(err) }
              }}>Simpan Kategori</button>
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
        open={!!confirmDialog}
        title={confirmDialog?.title || ''}
        message={confirmDialog?.message || ''}
        confirmLabel={confirmDialog?.confirmLabel || 'Ya, lanjutkan'}
        danger={!!confirmDialog?.danger}
        onConfirm={runConfirm}
        onCancel={() => setConfirmDialog(null)}
      />
    </div>
  )
}
