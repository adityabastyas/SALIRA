import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import ConfirmDialog from '../../components/ConfirmDialog.jsx'
import StaffNavbar from '../../components/StaffNavbar.jsx'
import {
  ApiError,
  cancelOrder,
  clearStaffAuth,
  formatYen,
  getOrders,
  getSettings,
  loadStaffAuth,
  loginStaff,
  staffEventsUrl,
  updateOrderStatus,
} from '../../api/client.js'
import { playOrderSound, unlockSound } from '../../api/sound.js'
import { printKitchenTicket } from '../../api/print.js'
import { getBridgeStatus } from '../../api/bridge.js'
import './KitchenPage.css'

// Tampilan dapur: layar staf di dapur, di rute /kitchen.
// Harus login dulu (akun admin/kasir dari backend; backend belum punya
// role dapur sendiri). Setelah login, daftar pesanan dimuat dari
// GET /api/orders dan diperbarui otomatis lewat SSE (/api/events).
//
// Aturan tampilan, sesuai kesepakatan:
// - Hanya pesanan dengan routing_mode "dapur" atau "keduanya" yang tampil.
//   Kalau mode pengaturan saat ini "kasir", pesanan baru tidak masuk dapur.
// - Status berjalan: baru -> dimasak -> siap. Pesanan yang sudah "siap"
//   hilang dari layar (tetap bisa dibayar di kasir).
// - Batal hanya selagi status masih "baru"; backend mengembalikan stoknya.
// - Batch D: pesanan baru berbunyi (bip Web Audio, tombol bisu per layar)
//   dan tiket dapurnya tercetak otomatis lewat cetak browser kalau saklar
//   printer dapur ON. Cetak fisik ESC/POS + buka laci diuji di tahap
//   hardware, bukan di sini.

function statusLabel(status) {
  if (status === 'baru') return 'Baru Masuk'
  if (status === 'dimasak') return 'Sedang Dimasak'
  if (status === 'siap') return 'Siap'
  if (status === 'batal') return 'Batal'
  return status
}

function routingLabel(mode) {
  if (mode === 'dapur') return 'Ke dapur'
  if (mode === 'kasir') return 'Ke kasir'
  return 'Ke dapur dan kasir'
}

function variantLabel(variant) {
  if (typeof variant === 'string') return variant
  if (!variant || typeof variant !== 'object') return ''
  if (variant.variant && variant.option) return `${variant.variant}: ${variant.option}`
  return variant.option || variant.name || ''
}

function minutesSince(createdAt, now) {
  const ms = now - new Date(createdAt).getTime()
  if (Number.isNaN(ms) || ms < 0) return 0
  return Math.floor(ms / 60000)
}

export default function KitchenPage() {
  const [auth, setAuth] = useState(loadStaffAuth)
  const [username, setUsername] = useState('')
  const [password, setPassword] = useState('')
  const [loggingIn, setLoggingIn] = useState(false)
  const [loginError, setLoginError] = useState('')

  const [orders, setOrders] = useState([])
  const [settings, setSettings] = useState(null)
  const [loading, setLoading] = useState(false)
  const [loadError, setLoadError] = useState('')
  const [actionId, setActionId] = useState(null)
  const [actionError, setActionError] = useState('')
  const [cancelTarget, setCancelTarget] = useState(null)
  const [newOrderIds, setNewOrderIds] = useState([])
  const [now, setNow] = useState(() => Date.now())
  const previousOrderIds = useRef(new Set())
  const loadedOnceRef = useRef(false)
  // Bunyi: tersimpan per layar di localStorage dapur ini.
  const [muted, setMuted] = useState(
    () => localStorage.getItem('salira:kitchen:sound_muted') === '1',
  )
  const mutedRef = useRef(muted)
  const [printNotice, setPrintNotice] = useState('')
  // Status bridge ESC/POS: 'unknown' (belum diperiksa), 'bridge'
  // (bridge terjangkau + printer terhubung), 'browser' (fallback
  // cetak browser), 'off' (saklar printer nonaktif di pengaturan).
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

  const loadData = useCallback(async () => {
    setLoadError('')
    try {
      const [ordersData, settingsData] = await Promise.all([getOrders(), getSettings()])
      // Tandai pesanan yang benar-benar baru muncul di layar ini, supaya
      // kartunya bisa menonjol sebentar. Pesanan yang sudah ada sebelumnya
      // tidak ditandai lagi.
      // Muat pertama setelah login hanya mencatat id yang sudah ada:
      // pesanan lama tidak boleh berbunyi/mencetak ulang.
      const isFirstLoad = !loadedOnceRef.current
      loadedOnceRef.current = true
      const freshOrders = isFirstLoad
        ? []
        : ordersData.filter(
            (o) =>
              o.status !== 'siap' &&
              o.routing_mode !== 'kasir' &&
              !previousOrderIds.current.has(o.id),
          )
      const freshIds = freshOrders.map((o) => o.id)
      previousOrderIds.current = new Set(ordersData.map((o) => o.id))
      // Bunyi + cetak otomatis untuk tiap pesanan yang benar-benar baru.
      // Cetak hanya kalau saklar utama dan printer dapur sama-sama ON.
      for (const order of freshOrders) {
        playOrderSound(mutedRef.current, 'dapur')
        if (settingsData.printer_enabled && settingsData.kitchen_printer_enabled && (settingsData.ticket_print_mode || 'gabung') === 'dapur') {
          void printKitchenTicket(order).then(applyPrintResult)
        }
      }
      if (freshIds.length > 0) {
        setNewOrderIds((prev) => [...prev, ...freshIds])
        window.setTimeout(() => {
          setNewOrderIds((prev) => prev.filter((id) => !freshIds.includes(id)))
        }, 30000)
      }
      setOrders(ordersData)
      setSettings(settingsData)
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) {
        // Token habis (12 jam) atau tidak valid: kembali ke layar login.
        clearStaffAuth()
        setAuth(null)
        setLoginError('Sesi habis atau token tidak valid. Login lagi.')
        return
      }
      setLoadError(err.message)
    }
  }, [])

  useEffect(() => {
    if (!auth) return
    setLoading(true)
    loadData().finally(() => setLoading(false))
    // Cadangan kalau SSE terputus: muat ulang tiap 30 detik.
    // SSE sendiri reconnect otomatis, jadi ini hanya jaring pengaman.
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
    source.addEventListener('table_cleared', onEvent)
    return () => source.close()
  }, [auth, loadData])

  // Status bridge diperiksa saat pengaturan dimuat/berubah; kalau
  // saklar printer nonaktif, statusnya 'off' tanpa memanggil bridge.
  useEffect(() => {
    if (!auth || !settings) return
    void refreshPrinterStatus(
      Boolean(settings.printer_enabled && settings.kitchen_printer_enabled && (settings.ticket_print_mode || 'gabung') === 'dapur'),
    )
  }, [auth, settings, refreshPrinterStatus])

  // Jam "menit lalu" diperbarui tiap 30 detik, tanpa memanggil API.
  useEffect(() => {
    const tick = window.setInterval(() => setNow(Date.now()), 30000)
    return () => window.clearInterval(tick)
  }, [])

  const visibleOrders = useMemo(() => {
    // Sembunyikan yang sudah siap dan yang routing-nya hanya ke kasir.
    // Kalau pengaturan saat ini "kasir", dapur tidak menampilkan pesanan
    // apa pun yang baru (pesanan lama yang routing-nya dapur/keduanya
    // tetap tampil sampai selesai, supaya tidak hilang di tengah jalan).
    const list = orders.filter((o) => o.status !== 'siap' && o.routing_mode !== 'kasir')
    // Pesanan baru dulu, lalu yang sedang dimasak; di dalam tiap status
    // yang paling lama menunggu tampil pertama.
    const rank = { baru: 0, dimasak: 1 }
    return [...list].sort((a, b) => {
      const byStatus = (rank[a.status] ?? 2) - (rank[b.status] ?? 2)
      if (byStatus !== 0) return byStatus
      return new Date(a.created_at) - new Date(b.created_at)
    })
  }, [orders])

  const counts = useMemo(
    () => ({
      baru: visibleOrders.filter((o) => o.status === 'baru').length,
      dimasak: visibleOrders.filter((o) => o.status === 'dimasak').length,
    }),
    [visibleOrders],
  )

  function toggleSound() {
    const next = !muted
    setMuted(next)
    mutedRef.current = next
    if (next) localStorage.setItem('salira:kitchen:sound_muted', '1')
    else {
      localStorage.removeItem('salira:kitchen:sound_muted')
      unlockSound()
      playOrderSound(false, 'dapur')
    }
  }

  function handlePrintTicket(order) {
    // Cetak manual menghormati saklar yang sama dengan cetak otomatis:
    // kalau printer dapur nonaktif, tidak ada yang dicetak.
    if (!(settings?.printer_enabled && settings?.kitchen_printer_enabled && (settings?.ticket_print_mode || 'gabung') === 'dapur')) {
      setPrintNotice('Printer dapur nonaktif di pengaturan, tiket tidak dicetak. Aktifkan dulu di Pengaturan (admin/kasir) kalau mau mencetak.')
      return
    }
    setPrintNotice('')
    void printKitchenTicket(order, { manual: true }).then(applyPrintResult)
  }

  async function handleLogin(event) {
    event.preventDefault()
    // Klik login adalah interaksi pengguna: buka kunci suara browser
    // supaya bip pesanan baru bisa berbunyi setelah ini.
    unlockSound()
    setLoggingIn(true)
    setLoginError('')
    try {
      const nextAuth = await loginStaff({ username: username.trim(), password })
      setAuth(nextAuth)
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
    setUsername(''); setPassword('')
    setOrders([])
    setSettings(null)
    setCancelTarget(null)
    setActionId(null); setActionError(''); setLoadError(''); setPrintNotice('')
    setNewOrderIds([])
    setLoginError('')
    previousOrderIds.current = new Set()
  }

  async function changeStatus(order, status) {
    setActionId(order.id)
    setActionError('')
    try {
      await updateOrderStatus(order.id, status)
      await loadData()
    } catch (err) {
      setActionError(err.message)
    } finally {
      setActionId(null)
    }
  }

  async function handleCancel(order) {
    // Buka popup konfirmasi dulu; pembatalan jalan di confirmCancel.
    setCancelTarget(order)
  }

  async function confirmCancel() {
    const order = cancelTarget
    setCancelTarget(null)
    if (!order) return
    setActionId(order.id)
    setActionError('')
    try {
      await cancelOrder(order.id)
      await loadData()
    } catch (err) {
      setActionError(err.message)
    } finally {
      setActionId(null)
    }
  }

  if (!auth) {
    return (
      <div className="kitchen-page">
        <header className="kitchen-topbar">
          <div className="kitchen-topbar-inner">
            <span className="kitchen-brand">Salira</span>
            <StaffNavbar current="kitchen" allowWhenLoggedOut />
          </div>
        </header>
        <main className="kitchen-main kitchen-main--narrow">
          <section className="login-card">
            <h1>Login Dapur</h1>
            <p className="muted">
              Layar dapur memakai akun staf dari backend (admin atau kasir).
              Sesi berlaku 12 jam di layar ini; keluar dengan tombol Keluar
              kalau layar dipakai bergantian.
            </p>
            <form onSubmit={handleLogin}>
              <label className="field">
                <span>Username</span>
                <input
                  type="text"
                  autoComplete="username"
                  value={username}
                  onChange={(e) => setUsername(e.target.value)}
                  required
                />
              </label>
              <label className="field">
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
                <p className="alert alert--error" role="alert">
                  {loginError}
                </p>
              )}
              <button type="submit" className="login-button" disabled={loggingIn}>
                {loggingIn ? 'Masuk…' : 'Masuk'}
              </button>
            </form>
          </section>
        </main>
      </div>
    )
  }

  return (
    <div className="kitchen-page">
      <header className="kitchen-topbar">
        <div className="kitchen-topbar-inner">
          <span className="kitchen-brand">Salira</span>
          <StaffNavbar current="kitchen" allowWhenLoggedOut />
          <div className="kitchen-user">
            <span className="muted small">
              {auth.user.username} ({auth.user.role})
            </span>
            <button type="button" className="logout-button" onClick={handleLogout}>
              Keluar
            </button>
          </div>
        </div>
      </header>

      <main className="kitchen-main">
        <div className="kitchen-head">
          <div>
            <h1>Layar Dapur</h1>
            <p className="muted">
              {counts.baru} baru masuk · {counts.dimasak} sedang dimasak · Pesanan
              yang sudah Siap hilang dari layar ini dan menunggu pembayaran di
              kasir.
            </p>
          </div>
          <div className="kitchen-head-actions">
            <button type="button" className="refresh-button" onClick={toggleSound} aria-pressed={!muted}>
              {muted ? 'Suara: Mati' : 'Suara: Nyala'}
            </button>
            <button type="button" className="refresh-button" onClick={loadData} disabled={loading}>
              {loading ? 'Memuat…' : 'Muat ulang'}
            </button>
          </div>
        </div>

        {settings?.routing_mode === 'kasir' && (
          <p className="alert alert--warning" role="status">
            Mode pengiriman saat ini: Kasir Saja. Pesanan baru tidak masuk ke
            dapur sampai mode diubah di pengaturan (admin).
          </p>
        )}
        {settings && settings.routing_mode !== 'kasir' && (
          <p className="muted small">
            Mode pengiriman: {routingLabel(settings.routing_mode)} · Update
            otomatis saat ada pesanan baru (SSE).
          </p>
        )}
        {settings && (
          <p className="muted small">
            Printer:{' '}
            {printerStatus === 'bridge'
              ? 'Bridge'
              : printerStatus === 'off'
                ? 'nonaktif'
                : printerStatus === 'browser'
                  ? 'Browser'
                  : 'memeriksa…'}
          </p>
        )}

        {loadError && (
          <div className="alert alert--error" role="alert">
            <p>{loadError}</p>
            <button type="button" onClick={loadData}>
              Coba lagi
            </button>
          </div>
        )}
        {actionError && (
          <p className="alert alert--error" role="alert">
            {actionError}
          </p>
        )}
        {printNotice && (
          <p className="muted small" role="status">
            {printNotice}
          </p>
        )}

        {loading && orders.length === 0 && <p className="status-text">Memuat pesanan…</p>}

        {!loading && !loadError && visibleOrders.length === 0 && (
          <section className="kitchen-empty">
            <h2>Tidak ada pesanan untuk dapur</h2>
            <p className="muted">
              Layar akan terisi sendiri begitu pelanggan checkout dari HP-nya.
              Coba pesan dari tampilan pelanggan di meja lain, atau periksa
              mode pengiriman di atas.
            </p>
          </section>
        )}

        <div className="order-grid">
          {visibleOrders.map((order) => {
            const waiting = minutesSince(order.created_at, now)
            const isNew = newOrderIds.includes(order.id)
            const busy = actionId === order.id
            return (
              <article
                key={order.id}
                className={`order-card order-card--${order.status}${isNew ? ' order-card--fresh' : ''}`}
              >
                <div className="order-card-head">
                  <span className="table-badge">Meja {order.table_number}</span>
                  <span className={`status-chip status-chip--${order.status}`}>
                    {statusLabel(order.status)}
                  </span>
                </div>
                <p className="order-meta">
                  {order.bill_code} · {routingLabel(order.routing_mode)} ·{' '}
                  {waiting <= 0 ? 'baru saja' : `${waiting} menit lalu`}
                  {isNew && ' · Baru masuk'}
                </p>
                <ul className="order-items">
                  {order.items.map((item) => (
                    <li key={item.id} className="order-item">
                      <span className="order-item-qty">{item.qty}×</span>
                      <span className="order-item-main">
                        <strong>{item.name}</strong>
                        {(item.variants || []).map(variantLabel).filter(Boolean).map((label) => (
                          <span key={label} className="order-item-variant">
                            {label}
                          </span>
                        ))}
                        {item.note && (
                          <span className="order-item-note">Catatan: {item.note}</span>
                        )}
                      </span>
                    </li>
                  ))}
                </ul>
                {order.note && <p className="order-note">Catatan pesanan: {order.note}</p>}
                <p className="order-total muted small">
                  Total tagihan: {formatYen(order.total)}
                </p>
                <div className="order-actions">
                  {order.status === 'baru' && (
                    <button
                      type="button"
                      className="cook-button"
                      disabled={busy}
                      onClick={() => changeStatus(order, 'dimasak')}
                    >
                      {busy ? 'Menyimpan…' : 'Mulai Masak'}
                    </button>
                  )}
                  {order.status === 'dimasak' && (
                    <button
                      type="button"
                      className="ready-button"
                      disabled={busy}
                      onClick={() => changeStatus(order, 'siap')}
                    >
                      {busy ? 'Menyimpan…' : 'Siap'}
                    </button>
                  )}
                  <button
                    type="button"
                    className="print-button"
                    disabled={busy}
                    onClick={() => handlePrintTicket(order)}
                  >
                    Cetak tiket
                  </button>
                  {order.status === 'baru' && (
                    <button
                      type="button"
                      className="cancel-button"
                      disabled={busy}
                      onClick={() => handleCancel(order)}
                    >
                      Batalkan
                    </button>
                  )}
                </div>
              </article>
            )
          })}
        </div>
      </main>
      <ConfirmDialog
        open={!!cancelTarget}
        title="Batalkan pesanan?"
        message={
          cancelTarget
            ? `Batalkan pesanan ${cancelTarget.bill_code} (Meja ${cancelTarget.table_number})? Stoknya akan dikembalikan.`
            : ''
        }
        confirmLabel="Batalkan pesanan"
        danger
        onConfirm={confirmCancel}
        onCancel={() => setCancelTarget(null)}
      />
    </div>
  )
}
