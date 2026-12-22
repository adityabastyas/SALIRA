import AdminPage from './features/admin/AdminPage.jsx'
import CashierPage from './features/cashier/CashierPage.jsx'
import CustomerPage from './features/customer/CustomerPage.jsx'
import KitchenPage from './features/kitchen/KitchenPage.jsx'
import WebsitePage from './features/website/WebsitePage.jsx'
import NotFoundPage from './components/NotFoundPage.jsx'

// Pembagian rute sederhana berdasarkan path (tanpa library router):
// / -> halaman utama website restoran, /order -> tampilan pelanggan
// (link QR meja yang valid; tanpa meja menampilkan ajakan scan QR),
// /kitchen -> layar dapur (login staf), /cashier -> tablet kasir,
// /admin -> halaman Admin (khusus role admin). Alamat lain 404.
export default function App() {
  const path = window.location.pathname
  return renderPage(path)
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
