import AdminPage from './features/admin/AdminPage.jsx'
import CashierPage from './features/cashier/CashierPage.jsx'
import CustomerPage from './features/customer/CustomerPage.jsx'
import KitchenPage from './features/kitchen/KitchenPage.jsx'
import WebsitePage from './features/website/WebsitePage.jsx'
import NotFoundPage from './components/NotFoundPage.jsx'
import { useEffect, useState } from 'react'
import { applyLang, currentLang, initLang } from './i18n.js'

function LangToggle() {
  const [lang, setLang] = useState(currentLang())
  useEffect(() => { initLang() }, [])
  const pick = (next) => { setLang(next); applyLang(next) }
  return (
    <div style={{ position: 'fixed', left: 10, bottom: 10, zIndex: 30, display: 'flex', gap: 4 }}>
      {[['id', 'ID'], ['ja', '日本語']].map(([v, label]) => (
        <button key={v} type="button" onClick={() => pick(v)}
          style={{ padding: '6px 12px', borderRadius: 999, border: '1px solid #8b1e24', cursor: 'pointer',
            background: lang === v ? '#8b1e24' : '#fff8ee', color: lang === v ? '#fff' : '#8b1e24', fontWeight: 700 }}>
          {label}
        </button>
      ))}
    </div>
  )
}

// Pembagian rute sederhana berdasarkan path (tanpa library router):
// / -> halaman utama website restoran, /order -> tampilan pelanggan
// (link QR meja yang valid; tanpa meja menampilkan ajakan scan QR),
// /kitchen -> layar dapur (login staf), /cashier -> tablet kasir,
// /admin -> halaman Admin (khusus role admin). Alamat lain 404.
export default function App() {
  const path = window.location.pathname
  const page = renderPage(path)
  return path === '/' ? page : (<><LangToggle />{page}</>)
}
function renderPage(path) {
  if (path === '/kitchen' || path.startsWith('/kitchen/')) {
    return <KitchenPage />
  }
  if (path === '/cashier' || path.startsWith('/cashier/')) {
    return <CashierPage />
  }
  if (path === '/admin' || path.startsWith('/admin/')) {
    return <AdminPage />
  }
  if (path === '/order' || path.startsWith('/order/')) {
    return <CustomerPage />
  }
  if (path === '/') {
    return <WebsitePage />
  }
  return <NotFoundPage />
}
