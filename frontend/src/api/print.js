// Template cetak Batch D: tiket dapur dan struk kasir, dicetak lewat
// cetak browser (iframe tersembunyi + window.print) ke printer yang
// terhubung ke tablet/layar itu. Ini BUKAN perintah ESC/POS mentah dan
// BUKAN buka laci otomatis: cetak fisik ke HS-KH80UL dan buka laci
// diuji terpisah di tahap hardware, begitu juga apakah barcode di
// bawah ini bisa dibaca scanner fisik.
//
// Sejak tahap bridge, fungsi printKitchenTicket/printReceipt di bawah
// MENCOba dulu bridge ESC/POS lokal (APK "Salira Bridge" di tablet
// yang sama dengan printer, lihat ../bridge-android/PROTOCOL.md) dan
// jatuh kembali ke template cetak browser di file ini kalau bridge
// gagal dengan alasan apa pun. Template browser di bawah ini tetap
// byte-for-byte sebagai fallback dan tidak boleh diubah perilakunya.
//
// Barcode di bawah tiket/struk adalah pola batang visual yang dibuat
// dari kode tagihan (setiap karakter menjadi 5 modul batang), dengan
// kode tagihannya tertulis di bawah pola. Pola ini belum dijamin bisa
// dibaca scanner sampai diuji dengan printer dan scanner fisik;
// kasir tetap bisa mengetik kode tagihan secara manual. Barcode
// ESC/POS yang sebenarnya (Code128) hanya ada di jalur bridge.
import { formatYen } from './client.js'
import { sendPrintJob } from './bridge.js'

function escapeHtml(value) {
  return String(value ?? '')
    .replaceAll('&', '&amp;')
    .replaceAll('<', '&lt;')
    .replaceAll('>', '&gt;')
    .replaceAll('"', '&quot;')
}

function barcodeSvg(code) {
  // Pola visual deterministik: tiap karakter -> 5 modul, bit 1 batang
  // lebar, bit 0 batang tipis, diselingi spasi.
  let x = 0
  const rects = []
  const pushBar = (w) => {
    rects.push(`<rect x="${x}" y="0" width="${w}" height="48"/>`)
    x += w
  }
  for (const ch of String(code)) {
    let bits = ch.charCodeAt(0)
    for (let i = 0; i < 5; i += 1) {
      pushBar(bits % 2 === 1 ? 3 : 1)
      x += 2
      bits = Math.floor(bits / 2)
    }
    x += 4
  }
  const width = Math.max(x, 1)
  return `<svg xmlns="http://www.w3.org/2000/svg" width="${width}" height="48" viewBox="0 0 ${width} 48" role="img" aria-label="Kode ${escapeHtml(code)}">${rects.join('')}</svg>`
}

function variantOptionText(v) {
  if (typeof v === 'string') return v
  if (v && typeof v === 'object') return v.option || v.name || ''
  return ''
}

function isNasiUdukText(text) {
  return String(text || '').toLowerCase().includes('nasi uduk')
}

// Versi HTML untuk struk/tiket browser: NASI UDUK tebal huruf besar
// supaya dapur/kasir langsung melihat pilihan nasinya.
function variantHtml(item) {
  return (item.variants || [])
    .map(variantOptionText)
    .filter(Boolean)
    .map((text) => (isNasiUdukText(text)
      ? '<strong class="uduk">NASI UDUK</strong>'
      : escapeHtml(text)))
    .join(', ')
}

// Item batal hasil Edit Tagihan (line_status "voided") tidak pernah
// masuk struk/tiket; yang dicetak hanya baris aktif.
function activeItems(items) {
  return (items || []).filter(
    (item) => item.line_status !== 'voided' && item.status !== 'voided' && item.status !== 'batal',
  )
}

// Isi struk tagihan meja: item menu aktif + barang toko yang
// ditambahkan ke tagihan (bill.shop_items), satu pembayaran.
function receiptItems(bill) {
  return [
    ...activeItems((bill.orders || []).flatMap((o) => o.items || [])),
    ...activeItems(bill.shop_items || []),
  ]
}

// Baris promo untuk struk: dari promo_lines snapshot backend, atau
// diturunkan dari diskon per item bila snapshot tidak ada.
function promoLinesOf(bill, payment) {
  const lines = payment?.promo_lines || bill?.promo_lines
  if (Array.isArray(lines) && lines.length > 0) return lines
  return receiptItems(bill)
    .filter((item) => Number(item.promo_discount || 0) > 0)
    .map((item) => ({
      name: item.name, bundles: item.promo_bundles || 1,
      promo_qty: item.promo_qty || 0, promo_price: item.promo_price || 0,
      discount: Number(item.promo_discount || 0),
    }))
}

function promoDiscountOf(bill, payment) {
  return Number(payment?.promo_discount ?? bill?.promo_discount ??
    promoLinesOf(bill, payment).reduce((n, l) => n + Number(l.discount || 0), 0))
}

// Nama perusahaan penerima struk perusahaan: karakter kontrol
// dibuang supaya tidak bisa menyelipkan perintah printer.
function cleanCompanyName(value) {
  return String(value || '').replace(/[\u0000-\u001F\u007F]/g, ' ').replace(/\s+/g, ' ').trim()
}

function isCorrectedReceipt(bill, payment) {
  return Boolean(payment?.corrected || bill?.corrected || payment?.history_corrected || bill?.history_corrected)
}

function itemsRows(items, markReduced = true) {
  return activeItems(items)
    .map((item) => {
      const variants = variantHtml(item)
      const note = item.note ? ` <span class="note">(catatan: ${escapeHtml(item.note)})</span>` : ''
      const unit = item.price_snapshot ?? item.price ?? item.unit_price ?? (item.qty ? Math.round(item.subtotal / item.qty) : item.subtotal)
      return `<tr><td>${escapeHtml(item.name)}${markReduced && item.tax_rate_type === 'reduced' ? ' ※' : ''}${variants ? ` <span class="note">(${variants})</span>` : ''}${note}<br>&nbsp;&nbsp;${item.qty} x ${formatYen(unit)}</td><td class="r">${formatYen(item.gross_subtotal ?? item.subtotal)}</td></tr>`
    })
    .join('')
}

// Rincian pajak per tarif untuk struk browser. breakdown dari
// transaksi tersimpan; struk lama tanpa rincian memakai satu tarif.
function taxBreakdownOf(bill, payment) {
  const groups = payment?.tax_breakdown || bill?.tax_breakdown
  const total = Number(payment?.total ?? bill?.total ?? 0)
  const subtotal = Number(bill?.subtotal || 0)
  if (Array.isArray(groups) && groups.length > 0) {
    // Snapshot tax_enabled mati/hilang membuat baris pajak hilang
    // padahal persen+mode ada di rincian (foto struk 2026-12-24).
    // Turunkan rincian saja, total tidak diubah: mode termasuk
    // 内消費税 floor di dalam total; mode ditambah hanya bila
    // pajak memang terhitung, supaya tidak mengarang pajak.
    return groups.map((g) => {
      const included = Boolean(g.tax_included ?? payment?.tax_included ?? bill?.tax_included)
      const percent = Number(g.percent || 0)
      const groupSubtotal = Number(g.subtotal || 0)
      const derive = !g.tax_amount && percent > 0 && groupSubtotal > 0 &&
        (bill?.tax_enabled || payment?.tax_enabled || included || total > subtotal)
      if (!derive) return g
      const taxAmount = included
        ? Math.floor((groupSubtotal * percent) / (100 + percent))
        : Math.round((groupSubtotal * percent) / 100)
      return { ...g, tax_included: included, tax_amount: taxAmount }
    })
  }
  const taxAmount = Number(payment?.tax_amount ?? bill?.tax_amount ?? 0)
  if (taxAmount <= 0 && total <= subtotal) return []
  return [{ rate_type: 'standard', percent: bill.tax_percent || 0, subtotal, tax_amount: taxAmount > 0 ? taxAmount : total - subtotal, tax_included: Boolean(payment?.tax_included ?? bill?.tax_included) }]
}
function taxLinesHtml(bill, payment, taxIncluded) {
  const groups = taxBreakdownOf(bill, payment)
  if (groups.length === 0) return ''
  const lines = groups.map((g) => (g.tax_included ?? taxIncluded)
    ? `<p>(${g.percent}%対象 ${formatYen(g.subtotal)} 内消費税${g.percent}% ${formatYen(g.tax_amount)})</p>`
    : `<p>${g.percent}%対象 ${formatYen(g.subtotal)} 消費税${g.percent}%: ${formatYen(g.tax_amount)}</p>`)
  if (groups.some((g) => g.rate_type === 'reduced')) lines.push('<p>※は軽減税率対象</p>')
  return lines.join('')
}

export function receiptContact() {
  try { return JSON.parse(localStorage.getItem('salira:contact') || '{}') } catch { return {} }
}
function printTimeLabel() {
  return new Date().toLocaleString('id-ID')
}

function documentHtml(title, body) {
  return `<!DOCTYPE html><html lang="id"><head><meta charset="utf-8"><title>${escapeHtml(title)}</title><style>
    * { box-sizing: border-box; }
    body { font-family: Arial, Helvetica, sans-serif; color: #111; margin: 0; padding: 12px; width: 80mm; }
    h1 { font-size: 20px; margin: 0 0 4px; text-align: center; }
    h2 { font-size: 15px; margin: 0 0 8px; text-align: center; }
    p { font-size: 13px; margin: 4px 0; }
    .center { text-align: center; }
    table { width: 100%; border-collapse: collapse; font-size: 13px; margin: 8px 0; }
    td { padding: 4px 0; border-bottom: 1px dashed #999; vertical-align: top; }
    td.r, th.r { text-align: right; }
    .total { font-size: 16px; font-weight: bold; }
    .note { color: #555; }
    .uduk { color: #111; font-weight: 900; text-transform: uppercase; letter-spacing: 0.04em; }
    .barcode { margin: 14px 0 2px; text-align: center; }
    .barcode svg { max-width: 100%; }
    .barcode-code { text-align: center; font-size: 13px; letter-spacing: 2px; margin: 0 0 8px; }
    hr { border: 0; border-top: 1px dashed #999; margin: 8px 0; }
  </style></head><body>${body}</body></html>`
}

// Antrean cetak: satu dokumen dicetak sampai selesai sebelum dokumen
// berikutnya, supaya dua pesanan yang datang bersamaan tidak saling
// menimpa iframe cetak yang sama.
let printQueue = Promise.resolve()

function enqueuePrint(html) {
  printQueue = printQueue.then(
    () =>
      new Promise((resolve) => {
        try {
          const iframe = document.createElement('iframe')
          iframe.style.position = 'fixed'
          iframe.style.right = '0'
          iframe.style.bottom = '0'
          iframe.style.width = '0'
          iframe.style.height = '0'
          iframe.style.border = '0'
          document.body.appendChild(iframe)
          const finish = () => {
            window.setTimeout(() => {
              iframe.remove()
              resolve()
            }, 400)
          }
          const doc = iframe.contentDocument || iframe.contentWindow.document
          doc.open()
          doc.write(html)
          doc.close()
          const win = iframe.contentWindow
          win.addEventListener('afterprint', finish, { once: true })
          window.setTimeout(() => {
            try {
              win.focus()
              win.print()
            } catch {
              finish()
            }
          }, 250)
          // Pengaman: kalau afterprint tidak pernah terpanggil, antrean
          // tetap jalan setelah 3 detik.
          window.setTimeout(finish, 3000)
        } catch {
          resolve()
        }
      }),
  )
  return printQueue
}

// Tiket dapur lewat cetak browser (fallback kalau bridge gagal).
// Waktu pesan (created_at) tidak ditampilkan
// di sini; yang tampil adalah waktu tiket dicetak.
function printKitchenTicketViaBrowser(order) {
  const body = `
    <h1>Salira — DAPUR</h1>
    <p class="center"><strong>Meja ${order.table_number}</strong> · ${escapeHtml(order.bill_code)}</p>
    <hr>
    <table>${itemsRows(order.items, false)}</table>
    <p class="total">合計: ${formatYen(order.total)}</p>
    ${order.note ? `<p>Catatan pesanan: ${escapeHtml(order.note)}</p>` : ''}
    <div class="barcode">${barcodeSvg(order.bill_code)}</div>
    <p class="barcode-code">${escapeHtml(order.bill_code)}</p>
    <p class="center note">Dicetak: ${printTimeLabel()}</p>`
  return enqueuePrint(documentHtml(`Tiket dapur ${order.bill_code}`, body))
}

// Struk kasir lewat cetak browser (fallback kalau bridge gagal).
export function printReceiptViaBrowser(bill, payment, paymentTimeLabel, opts = {}) {
  const paid = payment.amount_paid ?? payment.amountPaid ?? 0
  const change = payment.change ?? 0
  const taxIncluded = Boolean(payment.tax_included ?? bill.tax_included)
  const taxAmount = payment.tax_amount ?? bill.tax_amount
  const taxLine = taxLinesHtml(bill, payment, taxIncluded)
  const companyName = cleanCompanyName(opts.companyName)
  const body = `
    <h1>Cafe SALIRA</h1>
    <p class="center">Indonesia Restaurant &amp; Halal Food</p>
    <p class="center">インドネシア料理・ハラルフード</p>
    ${receiptContact().address ? `<p class="center">${escapeHtml(receiptContact().address)}</p>` : ''}
    ${receiptContact().phone ? `<p class="center">TEL ${escapeHtml(receiptContact().phone)}</p>` : ''}
    <p class="center" style="font-size:10px;margin:0 0 4px">SPIRIT BARU INTERNATIONAL株式会社</p>
    <p class="center">登録番号 T3011101073617</p>
    ${companyName ? `<hr><p><strong>${escapeHtml(companyName)} 御中</strong></p><p>但し、飲食代として</p>` : ''}
    ${isCorrectedReceipt(bill, payment) ? '<p class="center"><strong>【訂正済み】STRUK KOREKSI</strong></p>' : ''}
    <p class="center">${bill.table_number > 0 ? `<strong>${bill.table_number}番テーブル</strong> ` : ''}${escapeHtml(bill.bill_code)}</p>
    <hr>
    <table>${itemsRows(receiptItems(bill))}${promoLinesOf(bill, payment).map((l) => `<tr><td>Promo ${escapeHtml(l.name)} (${l.bundles} paket${l.promo_qty ? ` × ${l.promo_qty}` : ''}${l.promo_price ? ` = ${formatYen(l.promo_price)}` : ''})</td><td class="r">-${formatYen(l.discount)}</td></tr>`).join('')}</table>
    <p>小計: ${formatYen(bill.subtotal)}</p>
    ${taxIncluded ? '' : taxLine}
    <p class="total">合計: ${formatYen(payment.total ?? bill.total)}</p>
    ${taxIncluded ? taxLine : ''}
    <p>お預り: ${formatYen(paid)}</p>
    <p>お釣り: ${formatYen(change)}</p>
    <div class="barcode">${barcodeSvg(bill.bill_code)}</div>
    <p class="barcode-code">${escapeHtml(bill.bill_code)}</p>
    <p class="center note">会計日時: ${escapeHtml(paymentTimeLabel || printTimeLabel())}</p>
    <p class="center note">印刷日時: ${printTimeLabel()}</p>
    <p class="center"><strong>ご来店ありがとうございました</strong><br>またのご来店をお待ちしております</p>`
  return enqueuePrint(documentHtml(`Struk ${bill.bill_code}`, body))
}

// ---------------------------------------------------------------------------
// Jalur bridge ESC/POS (tahap bridge).
//
// printKitchenTicket / printReceipt mencoba bridge dulu. Kalau bridge
// menjawab sukses, cetak browser TIDAK dijalankan (supaya tidak
// tercetak dua kali). Kalau bridge gagal dengan alasan apa pun
// (tidak terjangkau, timeout, jawaban non-2xx, role_mismatch,
// printer_error), fungsi jatuh ke template cetak browser di atas.
// Kedua fungsi mengembalikan promise {method:'bridge'|'browser',
// ok:bool, error?}; pemanggil lama yang memakai `void` tetap kompatibel.
//
// Idempotensi: cetak otomatis memakai job_id deterministik, jadi kalau
// pemanggil yang sama mengulang (mis. SSE/polling ganda), bridge
// menjawab duplicate tanpa mencetak ulang. Cetak manual (tombol
// "Cetak tiket"/"Cetak struk") memakai job_id unik (sufiks waktu) dan
// force:true supaya struk/tiket memang tercetak lagi.

function bridgeItems(rawItems) {
  return activeItems(rawItems).map((item) => ({
    qty: Number(item.qty || 0),
    name: String(item.name ?? ''),
    variants: (item.variants || [])
      .map((v) => {
        let text = ''
        if (typeof v === 'string') text = v
        else if (v && typeof v === 'object') {
          if (v.variant && v.option) text = `${v.variant}: ${v.option}`
          else text = v.option || v.name || ''
        }
        // Bridge mencetak varian apa adanya (dan menebalkan baris
        // NASI UDUK): kirim huruf besar supaya tegas di kertas.
        return isNasiUdukText(text) ? 'Nasi: NASI UDUK' : text
      })
      .filter(Boolean),
    note: item.note ? String(item.note) : '',
    subtotal: Number(item.gross_subtotal ?? item.subtotal ?? 0),
    formatted_subtotal: formatYen(item.gross_subtotal ?? item.subtotal ?? 0),
    formatted_unit: formatYen(item.price_snapshot ?? item.price ?? item.unit_price ?? (item.qty ? Math.round((item.subtotal || 0) / item.qty) : item.subtotal || 0)),
    tax_rate_type: item.tax_rate_type || 'standard',
    tax_percent: Number(item.tax_percent || 0),
  }))
}

function bridgeTicketPayload(order, opts) {
  const manual = Boolean(opts?.manual)
  const jobId = manual
    ? `ticket-${order.bill_code}-${order.id}-manual-${Date.now()}`
    : `ticket-${order.bill_code}-${order.id}`
  const total = Number(order.total || 0)
  return {
    job_id: jobId,
    kind: 'ticket',
    expected_role: opts?.expectedRole || 'dapur',
    force: manual,
    manual,
    table_number: Number(order.table_number),
    bill_code: String(order.bill_code),
    items: bridgeItems(order.items),
    subtotal: total,
    tax_label: '',
    tax_percent: 0,
    tax_enabled: false,
    tax_amount: 0,
    total,
    amount_paid: 0,
    change: 0,
    payment_time_label: '',
    printed_at_label: printTimeLabel(),
    note: order.note ? String(order.note) : '',
    kick_drawer: false,
    suppress_ticket: false,
    cut: true,
    formatted_amounts: {
      subtotal: formatYen(total),
      tax_amount: formatYen(0),
      total: formatYen(total),
      amount_paid: formatYen(0),
      change: formatYen(0),
    },
  }
}

function bridgeReceiptPayload(bill, payment, paymentTimeLabel, opts) {
  const manual = Boolean(opts?.manual)
  const paid = Number(payment.amount_paid ?? payment.amountPaid ?? 0)
  const change = Number(payment.change ?? 0)
  const total = Number(payment.total ?? bill.total ?? 0)
  const subtotal = Number(bill.subtotal || 0)
  const taxAmount = Number(payment.tax_amount ?? bill.tax_amount ?? 0)
  // payment_id dari backend stabil untuk satu pembayaran, jadi job_id
  // otomatis deterministik. Kalau payment_id tidak ada (tidak
  // diharapkan), pakai sidik total+dibayar sebagai pengganti.
  const fingerprint =
    payment.payment_id != null
      ? String(payment.payment_id)
      : `${total}-${paid}`
  const jobId = manual
    ? `receipt-${bill.bill_code}-${fingerprint}-manual-${Date.now()}`
    : `receipt-${bill.bill_code}-${fingerprint}`
  // Laci hanya ditendang pada cetak otomatis, dan hanya kalau pemanggil
  // tidak melarangnya (kasir meneruskan saklar drawer_enabled lewat
  // opts.kickDrawer). Cetak ulang manual tidak boleh membuka laci lagi.
  const kickDrawer =
    opts?.kickDrawer !== undefined ? Boolean(opts.kickDrawer) : !manual
  return {
    job_id: jobId,
    kind: 'receipt',
    expected_role: 'kasir',
    force: manual,
    manual,
    table_number: Number(bill.table_number),
    bill_code: String(bill.bill_code),
    // Promo dikirim sebagai baris item negatif supaya bridge lama
    // (tanpa update APK) tetap mencetak diskonnya; field promo_*
    // di bawah untuk bridge yang lebih baru.
    items: [
      ...bridgeItems(receiptItems(bill)),
      ...promoLinesOf(bill, payment).map((l) => ({
        qty: 1,
        name: `Promo ${l.name} (${l.bundles} paket${l.promo_qty ? ` x ${l.promo_qty}` : ''}${l.promo_price ? ` = ${formatYen(l.promo_price)}` : ''})`,
        variants: [], note: '',
        subtotal: -Number(l.discount || 0),
        formatted_subtotal: `-${formatYen(l.discount || 0)}`,
        formatted_unit: `-${formatYen(l.discount || 0)}`,
        tax_rate_type: 'reduced', tax_percent: 0,
      })),
    ],
    promo_discount: promoDiscountOf(bill, payment),
    promo_lines: promoLinesOf(bill, payment),
    corrected: isCorrectedReceipt(bill, payment),
    subtotal,
    tax_label: 'Pajak konsumsi',
    tax_percent: Number(payment.tax_percent ?? bill.tax_percent ?? 0),
    tax_enabled: Boolean(payment.tax_enabled ?? bill.tax_enabled ?? false) ||
      taxBreakdownOf(bill, payment).some((g) => Number(g.tax_amount || 0) > 0),
    tax_included: Boolean(payment.tax_included ?? bill.tax_included ?? false),
    tax_amount: taxAmount,
    tax_breakdown: taxBreakdownOf(bill, payment).map((g) => ({ tax_included: Boolean(g.tax_included ?? payment.tax_included ?? bill.tax_included),
      rate_type: g.rate_type || 'standard', percent: Number(g.percent || 0),
      subtotal: Number(g.subtotal || 0), tax_amount: Number(g.tax_amount || 0),
      formatted_subtotal: formatYen(g.subtotal || 0), formatted_tax_amount: formatYen(g.tax_amount || 0),
    })),
    total,
    amount_paid: paid,
    change,
    payment_time_label: String(paymentTimeLabel || printTimeLabel()),
    printed_at_label: printTimeLabel(),
    note: [isCorrectedReceipt(bill, payment) ? '【訂正済み】STRUK KOREKSI' : '', bill.note || (bill.orders || [])
      .map((o) => o.note)
      .filter(Boolean)
      .join('; ')].filter(Boolean).join('; '),
    kick_drawer: kickDrawer,
    cut: true,
    company_name: cleanCompanyName(opts?.companyName),
    restaurant_phone: receiptContact().phone || '',
    restaurant_address: receiptContact().address || '',
    formatted_amounts: {
      subtotal: formatYen(subtotal),
      tax_amount: formatYen(taxAmount),
      total: formatYen(total),
      amount_paid: formatYen(paid),
      change: formatYen(change),
    },
  }
}

// Job otomatis yang sama tidak boleh membuka dialog cetak browser
// berulang-ulang (mis. SSE/polling memanggil dua kali, atau tes lokal
// tanpa bridge). Cetak manual selalu boleh.
const seenAutoPrintJobs = new Set()

async function tryBridgeThenBrowser(payload, browserFallback, bridgeOnly = false) {
  if (!payload.manual) {
    if (seenAutoPrintJobs.has(payload.job_id)) {
      return { method: 'browser', ok: true, error: 'duplicate' }
    }
    seenAutoPrintJobs.add(payload.job_id)
  }
  let result
  try {
    result = await sendPrintJob(payload)
  } catch (err) {
    result = { ok: false, error: String(err?.message || err) }
  }
  if (result?.ok) return { method: 'bridge', ok: true }
  const error = result?.error || 'bridge gagal'
  // Cetak otomatis di perangkat tanpa bridge (mis. laptop admin)
  // tidak boleh membuka dialog cetak browser berulang-ulang:
  // tiketnya tetap antri untuk tablet kasir yang punya bridge.
  if (bridgeOnly) return { method: 'none', ok: false, error }
  try {
    await browserFallback()
  } catch {
    // Cetak browser tidak boleh melempar ke pemanggil: kegagalan
    // dilaporkan lewat nilai kembalian saja.
    return { method: 'browser', ok: false, error }
  }
  return { method: 'browser', ok: true, error }
}

// Tiket dapur: coba bridge dulu, fallback ke cetak browser.
// opts: {manual?: bool} — manual=true untuk tombol "Cetak tiket".
export function isTicketSuppressed(order) {
  const v = order?.suppress_ticket
  return v === true || v === 1 || v === '1' || v === 'true'
}

export function printKitchenTicket(order, opts = {}) {
  // Pengaman pusat: Tambah Makanan kasir (suppress_ticket) tidak
  // pernah masuk bridge/browser print, dari layar mana pun dan
  // termasuk tombol manual. Struk bayar jalur terpisah, tetap normal.
  if (isTicketSuppressed(order)) {
    return Promise.resolve({ method: 'none', ok: true, suppressed: true })
  }
  const payload = bridgeTicketPayload(order, opts)
  return tryBridgeThenBrowser(
    payload,
    () => printKitchenTicketViaBrowser(order),
    Boolean(opts.bridgeOnly),
  )
}

// Struk kasir: coba bridge dulu, fallback ke cetak browser.
// paymentTimeLabel diambil saat pembayaran berhasil, supaya cetak ulang
// struk nanti tetap menampilkan waktu bayar yang sebenarnya, bukan
// waktu cetak ulang.
// opts: {manual?: bool, kickDrawer?: bool} — manual=true untuk tombol
// "Cetak struk" (job_id unik, force, tanpa tendang laci kecuali
// kickDrawer diteruskan true secara eksplisit).
export function printReceipt(bill, payment, paymentTimeLabel, opts = {}) {
  const payload = bridgeReceiptPayload(bill, payment, paymentTimeLabel, opts)
  return tryBridgeThenBrowser(payload, () =>
    printReceiptViaBrowser(bill, payment, paymentTimeLabel, opts),
  )
}

// Struk supermarket kecil: jalur yang sama dengan struk kasir
// (bridge peran kasir, laci hanya setelah bayar lunas, barcode kode
// transaksi SLR-T-...). table_number 0 karena penjualan toko tidak
// memakai meja; catatan payload menandai penjualan toko.
export function printShopReceipt(sale, paymentTimeLabel, opts = {}) {
  const bill = {
    table_number: 0,
    bill_code: sale.code,
    subtotal: sale.subtotal,
    tax_label: 'Pajak konsumsi',
    tax_percent: sale.tax_percent,
    tax_enabled: sale.tax_enabled,
    tax_included: Boolean(sale.tax_included),
    tax_amount: sale.tax_amount,
    tax_breakdown: sale.tax_breakdown || [],
    total: sale.total,
    promo_discount: sale.promo_discount || 0,
    promo_lines: sale.promo_lines || [],
    corrected: Boolean(sale.corrected),
    orders: [{ items: sale.items || [] }],
  }
  const payment = {
    payment_id: `toko-${sale.id}`,
    promo_discount: sale.promo_discount || 0,
    promo_lines: sale.promo_lines || [],
    corrected: Boolean(sale.corrected),
    total: sale.total,
    tax_amount: sale.tax_amount,
    tax_breakdown: sale.tax_breakdown || [],
    amount_paid: sale.amount_paid,
    change: sale.change,
  }
  return printReceipt(bill, payment, paymentTimeLabel, opts)
}

// Struk tabehodai: tanpa meja, tabehodai tanpa pajak, jam mulai dan jam selesai
// 90 menit kemudian tertulis besar di item struk.
export function printTabehodaiReceipt(sale, paymentTimeLabel, opts = {}) {
  const fmt = (iso) => new Date(iso).toLocaleTimeString('id-ID', { hour: '2-digit', minute: '2-digit' })
  const bill = {
    table_number: 0,
    bill_code: sale.code,
    subtotal: sale.subtotal ?? (sale.total - (sale.tax_included ? 0 : (sale.tax_amount || 0))),
    tax_label: 'Pajak konsumsi',
    tax_percent: sale.tax_percent || 0,
    tax_enabled: sale.tax_enabled ?? ((sale.tax_amount || 0) > 0),
    tax_included: Boolean(sale.tax_included),
    tax_amount: sale.tax_amount || 0,
    tax_breakdown: sale.tax_breakdown || [],
    total: sale.total,
    promo_discount: sale.promo_discount || 0,
    promo_lines: sale.promo_lines || [],
    corrected: Boolean(sale.corrected),
    note: `MULAI ${fmt(sale.started_at)}|SELESAI ${fmt(sale.ends_at)}`,
    orders: [{ items: [
      { name: `TABEHODAI 90 MENIT @ ${formatYen(sale.price_per_person)}/orang`, qty: sale.people, price_snapshot: sale.price_per_person, subtotal: sale.people * sale.price_per_person, note: '', tax_rate_type: 'standard' },
      ...(sale.items || []).map((it) => ({ name: it.name, qty: it.qty, price_snapshot: it.price, subtotal: it.subtotal, gross_subtotal: it.gross_subtotal ?? it.subtotal, promo_discount: it.promo_discount || 0, note: '', tax_rate_type: it.tax_rate_type || 'reduced', tax_percent: it.tax_percent || 0 })),
    ] }],
  }
  const payment = {
    payment_id: `tabehodai-${sale.id}`,
    promo_discount: sale.promo_discount || 0,
    promo_lines: sale.promo_lines || [],
    corrected: Boolean(sale.corrected),
    total: sale.total,
    tax_amount: sale.tax_amount || 0,
    tax_breakdown: sale.tax_breakdown || [],
    tax_percent: sale.tax_percent || 0,
    tax_included: Boolean(sale.tax_included),
    amount_paid: sale.amount_paid,
    change: sale.change,
  }
  return printReceipt(bill, payment, paymentTimeLabel, opts)
}
