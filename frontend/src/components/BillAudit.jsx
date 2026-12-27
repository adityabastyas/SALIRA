import { formatYen } from '../api/client.js'
import './BillAudit.css'

// Tampilan audit bersama Kasir + Admin untuk Edit Tagihan:
// item batal (line_status "voided") dicoret berlabel Batal, barang
// toko berlabel sumbernya, dan corrections[] menampilkan siapa
// mengubah apa, alasannya, dan selisih harganya. Nama field dibaca
// defensif (beberapa alias) supaya variasi kecil jawaban backend
// tidak membuat audit tampil kosong.

export function isVoidedLine(item) {
  return item?.line_status === 'voided' || item?.status === 'voided' || item?.status === 'batal'
}

export function signedYen(amount) {
  const n = Number(amount || 0)
  if (n > 0) return `+${formatYen(n)}`
  if (n < 0) return `-${formatYen(-n)}`
  return formatYen(0)
}

function pick(obj, keys) {
  for (const key of keys) {
    if (obj?.[key] !== undefined && obj?.[key] !== null && obj?.[key] !== '') return obj[key]
  }
  return undefined
}

function unitPriceOf(item) {
  const direct = pick(item, ['price_snapshot', 'price', 'unit_price'])
  if (direct !== undefined) return Number(direct)
  return item?.qty ? Math.round(Number(item.subtotal || 0) / item.qty) : Number(item?.subtotal || 0)
}

function sourceLabel(item) {
  const source = String(pick(item, ['source', 'item_source', 'kind']) || '').toLowerCase()
  if (source.includes('shop') || source.includes('toko')) return 'Barang Toko'
  if (source.includes('manual')) return 'Pesanan Manual'
  if (source) return 'Menu'
  return ''
}

// Satu baris audit koreksi -> {title, meta} teks siap tampil.
export function correctionLines(correction) {
  const c = correction || {}
  const who = pick(c, [
    'created_by_name', 'changed_by_name', 'actor_name', 'created_by', 'changed_by',
    'actor', 'username', 'cashier', 'user_name', 'user',
  ]) || 'Staf'
  const oldName = pick(c, ['old_name', 'old_item_name', 'previous_name', 'from_name', 'item_name', 'name'])
  const newName = pick(c, ['new_name', 'new_item_name', 'replacement_name', 'to_name'])
  const oldQty = pick(c, ['old_qty', 'previous_qty', 'from_qty'])
  const newQty = pick(c, ['new_qty', 'qty'])
  const oldSubtotal = pick(c, ['old_subtotal', 'previous_subtotal', 'from_subtotal'])
  const newSubtotal = pick(c, ['new_subtotal', 'to_subtotal'])
  let diff = pick(c, ['price_diff', 'subtotal_diff', 'difference', 'delta', 'diff', 'selisih'])
  if (diff === undefined && oldSubtotal !== undefined && newSubtotal !== undefined) {
    diff = Number(newSubtotal) - Number(oldSubtotal)
  }
  const action = String(pick(c, ['action', 'type', 'correction_type', 'kind']) || '').toLowerCase()
  const isShopRemoval = action.includes('shop') && (action.includes('remov') || action.includes('delet') || action.includes('hapus'))
  const isShopAdd = action.includes('shop') && (action.includes('add') || action.includes('tambah'))
  const isMenuAdd = action === 'add_menu_item'
  const isItemRemove = action === 'remove_item'

  let what
  if (isShopRemoval) {
    what = `menghapus barang toko ${oldName || newName || ''}${oldQty ? ` × ${oldQty}` : ''}`.trim()
  } else if (isItemRemove) {
    what = `menghapus ${oldName || newName || ''}${oldQty ? ` × ${oldQty}` : ''}`.trim()
  } else if (isMenuAdd) {
    what = `menambah makanan ${newName || oldName || ''}${newQty ? ` × ${newQty}` : ''}`.trim()
  } else if (isShopAdd) {
    what = `menambah barang toko ${newName || oldName || ''}${newQty ? ` × ${newQty}` : ''}`.trim()
  } else if (oldName && newName && oldName !== newName) {
    what = `mengubah ${oldName}${oldQty ? ` × ${oldQty}` : ''} menjadi ${newName}${newQty ? ` × ${newQty}` : ''}`
  } else if (newName || oldName) {
    const name = newName || oldName
    what = oldQty !== undefined && newQty !== undefined && Number(oldQty) !== Number(newQty)
      ? `mengubah jumlah ${name} dari ${oldQty} menjadi ${newQty}`
      : `mengoreksi ${name}${newQty ? ` × ${newQty}` : ''}`
  } else {
    what = 'mengoreksi tagihan'
  }

  const parts = []
  if (oldSubtotal !== undefined && newSubtotal !== undefined) {
    parts.push(`${formatYen(oldSubtotal)} → ${formatYen(newSubtotal)}`)
  }
  if (diff !== undefined) parts.push(`selisih ${signedYen(diff)}`)
  const reason = pick(c, ['reason', 'alasan', 'note'])
  if (reason) parts.push(`alasan: ${reason}`)
  const when = pick(c, ['created_at', 'changed_at', 'at'])
  if (when) {
    const date = new Date(when)
    if (!Number.isNaN(date.getTime())) parts.push(date.toLocaleString('id-ID'))
  }
  return { title: `${who} ${what}`, meta: parts.join(' · ') }
}

export function CorrectionsList({ corrections, title = 'Riwayat koreksi tagihan' }) {
  if (!corrections || corrections.length === 0) return null
  return (
    <div className="bill-audit">
      <h3 className="bill-audit-title">{title}</h3>
      <ul className="bill-audit-list">
        {corrections.map((correction, index) => {
          const line = correctionLines(correction)
          return (
            <li key={correction.id ?? index} className="bill-audit-row">
              <span>{line.title}</span>
              {line.meta && <span className="bill-audit-meta">{line.meta}</span>}
            </li>
          )
        })}
      </ul>
    </div>
  )
}

// Isi detail History (Kasir + Admin sama): item aktif, item batal
// dicoret, barang toko, lalu audit koreksinya.
export function HistoryDetailView({ detail }) {
  const items = detail?.items || []
  const corrections = detail?.corrections || []
  const promoLines = detail?.promo_lines || []
  const historyCorrections = detail?.history_corrections || []
  const cancellation = detail?.cancellation || null
  const companyReceipts = detail?.company_receipts || []
  if (items.length === 0 && corrections.length === 0 && !cancellation && companyReceipts.length === 0) {
    return <p className="bill-audit-meta">Tidak ada rincian item untuk pembayaran ini.</p>
  }
  return (
    <div className="bill-audit">
      {cancellation && (
        <p className="bill-audit-cancelled">
          Tagihan dibatalkan oleh {cancellation.actor_name || cancellation.actor_username || 'staf'}
          {cancellation.created_at ? ` · ${new Date(cancellation.created_at).toLocaleString('id-ID')}` : ''}
          {cancellation.reason ? ` · alasan: ${cancellation.reason}` : ''}
        </p>
      )}
      {detail?.corrected && (
        <p className="bill-audit-corrected">History ini pernah dikoreksi Admin. Data lama tersimpan di riwayat koreksi di bawah.</p>
      )}
      {items.length > 0 && (
        <ul className="bill-audit-list">
          {items.map((item, index) => {
            const voided = isVoidedLine(item)
            const source = sourceLabel(item)
            return (
              <li key={item.id ?? index} className="bill-audit-row bill-audit-row--item">
                <span className={voided ? 'bill-audit-voided' : undefined}>
                  {item.name} × {item.qty} @ {formatYen(unitPriceOf(item))}
                  {item.note ? ` (${item.note})` : ''}
                  {source ? <span className="bill-audit-source">{source}</span> : null}
                  {voided ? <span className="bill-audit-batal">Batal</span> : null}
                </span>
                <strong className={voided ? 'bill-audit-voided' : undefined}>
                  {formatYen(item.subtotal)}
                </strong>
              </li>
            )
          })}
        </ul>
      )}
      {promoLines.length > 0 && (
        <ul className="bill-audit-list">
          {promoLines.map((line, index) => (
            <li key={index} className="bill-audit-row bill-audit-row--promo">
              <span>Promo {line.name} ({line.bundles} paket × {line.promo_qty} = {formatYen(line.promo_price)})</span>
              <strong>-{formatYen(line.discount)}</strong>
            </li>
          ))}
        </ul>
      )}
      <CorrectionsList corrections={corrections} />
      {companyReceipts.length > 0 && (
        <div className="bill-audit">
          <h3 className="bill-audit-title">Struk perusahaan pernah dicetak</h3>
          <ul className="bill-audit-list">
            {companyReceipts.map((r) => (
              <li key={r.id} className="bill-audit-row">
                <span>{r.company_name} 御中 · 但し、飲食代として</span>
                <span className="bill-audit-meta">
                  dicetak {r.actor_username || 'staf'}
                  {r.created_at ? ` · ${new Date(r.created_at).toLocaleString('id-ID')}` : ''}
                </span>
              </li>
            ))}
          </ul>
        </div>
      )}
      {historyCorrections.length > 0 && (
        <div className="bill-audit">
          <h3 className="bill-audit-title">Riwayat koreksi History</h3>
          <ul className="bill-audit-list">
            {historyCorrections.map((c) => (
              <li key={c.id} className="bill-audit-row">
                <span>
                  {c.actor_name || c.actor_username || 'Admin'} mengoreksi
                  {' '}{formatYen(c.before_total)} → {formatYen(c.after_total)}
                  {' '}(selisih {signedYen(c.delta_total)})
                </span>
                <span className="bill-audit-meta">
                  {c.created_at ? new Date(c.created_at).toLocaleString('id-ID') : ''}
                  {c.reason ? ` · alasan: ${c.reason}` : ''}
                </span>
              </li>
            ))}
          </ul>
        </div>
      )}
    </div>
  )
}
