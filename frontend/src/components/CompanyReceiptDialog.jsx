import { useState } from 'react'
import { formatYen, getHistoryDetail, recordCompanyReceipt } from '../api/client.js'
import { printReceipt } from '../api/print.js'
import './CompanyReceiptDialog.css'

// Cetak Struk Perusahaan: cetak ULANG struk transaksi yang sudah
// lunas dengan nama perusahaan penerima (<nama> 御中) dan
// 但し、飲食代として, untuk klaim biaya/pajak perusahaan pembeli.
// Dipakai dari Detail Tagihan (sesudah bayar), History Kasir, dan
// History Admin. Laci TIDAK dibuka (manual + kickDrawer false),
// pembayaran tidak diubah; nama perusahaan tercatat sebagai audit
// di backend sebelum cetak.
//
// target: {
//   historyId, billCode, total, tableNumber,
//   bill?, payment?, paymentTime?   // dari Detail Tagihan
//   row?                            // baris History (detail diambil)
// }
// printerOff: true kalau saklar printer kasir mati (Kasir); Admin
// tidak meneruskannya, cetak tetap dicoba bridge lalu browser.
export default function CompanyReceiptDialog({ target, printerOff, onClose, onDone }) {
  const [companyName, setCompanyName] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')

  if (!target) return null

  async function confirmPrint() {
    const name = companyName.trim().replace(/\s+/g, ' ')
    if (!name || busy) return
    if (printerOff) {
      setError('Printer kasir nonaktif di pengaturan, struk tidak dicetak. Aktifkan dulu kalau mau mencetak.')
      return
    }
    setBusy(true)
    setError('')
    try {
      // Audit dulu: kalau pencatatan gagal, struk tidak dicetak
      // supaya tidak ada struk perusahaan tanpa rekam jejak.
      await recordCompanyReceipt(target.historyId, name)
      let { bill, payment, paymentTime } = target
      if (!bill || !payment) {
        const row = target.row
        const detail = await getHistoryDetail(target.historyId)
        bill = {
          table_number: row.table_number || 0,
          bill_code: row.bill_code,
          subtotal: row.subtotal,
          tax_percent: row.tax_percent,
          tax_enabled: row.tax_enabled,
          tax_included: row.tax_included,
          tax_amount: row.tax_amount,
          tax_breakdown: row.tax_breakdown || [],
          total: row.total,
          promo_discount: detail.promo_discount ?? row.promo_discount ?? 0,
          promo_lines: detail.promo_lines || [],
          corrected: Boolean(detail.corrected || row.corrected),
          orders: [{ items: detail.items || [] }],
          shop_items: [],
        }
        payment = {
          payment_id: target.historyId,
          total: row.total,
          tax_amount: row.tax_amount,
          tax_percent: row.tax_percent,
          tax_enabled: row.tax_enabled,
          tax_included: row.tax_included,
          tax_breakdown: row.tax_breakdown || [],
          promo_discount: detail.promo_discount ?? row.promo_discount ?? 0,
          promo_lines: detail.promo_lines || [],
          corrected: Boolean(detail.corrected || row.corrected),
          amount_paid: row.amount_paid,
          change: row.change_amount,
        }
        paymentTime = new Date(row.created_at).toLocaleString('id-ID')
      }
      const result = await printReceipt(bill, payment, paymentTime, {
        manual: true,
        kickDrawer: false,
        companyName: name,
      })
      onDone?.(result, name)
      onClose()
    } catch (err) {
      setError(err.message || 'Gagal mencetak struk perusahaan.')
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="company-receipt-backdrop" role="dialog" aria-modal="true" aria-label="Cetak Struk Perusahaan">
      <div className="company-receipt-popup">
        <h3>Cetak Struk Perusahaan</h3>
        <p className="company-receipt-muted">
          {target.billCode}
          {target.tableNumber > 0 ? ` · Meja ${target.tableNumber}` : ''}
          {target.total != null ? ` · ${formatYen(target.total)}` : ''}
          . Struk tercetak dengan nama perusahaan dan 但し、飲食代として. Laci tidak dibuka.
        </p>
        <label className="company-receipt-field">
          <span>Nama perusahaan</span>
          <input
            type="text"
            autoFocus
            maxLength={100}
            value={companyName}
            onChange={(e) => setCompanyName(e.target.value)}
            onKeyDown={(e) => { if (e.key === 'Enter') confirmPrint() }}
            placeholder="Contoh: ○○農業株式会社"
          />
        </label>
        {companyName.trim() && (
          <p className="company-receipt-preview">
            {companyName.trim().replace(/\s+/g, ' ')} 御中
            <br />
            但し、飲食代として
          </p>
        )}
        {error && (
          <p className="company-receipt-error" role="alert">
            {error}
          </p>
        )}
        <div className="company-receipt-actions">
          <button type="button" disabled={busy} onClick={onClose}>
            Batal
          </button>
          <button
            type="button"
            className="company-receipt-confirm"
            disabled={busy || !companyName.trim()}
            onClick={confirmPrint}
          >
            {busy ? 'Mencetak…' : 'Cetak Struk Perusahaan'}
          </button>
        </div>
      </div>
    </div>
  )
}
