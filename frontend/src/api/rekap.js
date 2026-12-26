// Rekap penjualan dari history pembayaran: cetak A4 lewat dialog
// browser dan unduh file PDF beneran, mengikuti filter history yang
// sedang diatur (periode + meja).
//
// Catatan penting soal data: baris history backend TIDAK membawa item
// pesanan, jadi rekap ini ringkasannya jumlah tagihan + subtotal +
// Tax + total penjualan, tanpa jumlah item dan tanpa rincian menu.
// Total penjualan adalah jumlah total tagihan (row.total), BUKAN
// jumlah uang yang dibayar, karena kembalian bukan pemasukan.
//
// File ini sengaja tanpa import dari client.js (yang membaca
// import.meta.env) supaya fungsi murninya bisa diuji di Node apa
// adanya. formatYen di bawah meniru persis formatYen di client.js:
// ¥ + pemisah ribuan titik.

function formatYen(amount) {
  return '¥' + Number(amount || 0).toLocaleString('id-ID')
}

const MONTHS = [
  'Januari', 'Februari', 'Maret', 'April', 'Mei', 'Juni',
  'Juli', 'Agustus', 'September', 'Oktober', 'November', 'Desember',
]
const MONTHS_SHORT = [
  'Jan', 'Feb', 'Mar', 'Apr', 'Mei', 'Jun',
  'Jul', 'Agu', 'Sep', 'Okt', 'Nov', 'Des',
]

function pad2(n) {
  return String(n).padStart(2, '0')
}

// 'YYYY-MM-DD' -> Date lokal (tengah malam waktu setempat), atau null.
function parseYmd(value) {
  const match = /^(\d{4})-(\d{2})-(\d{2})$/.exec(String(value || ''))
  if (!match) return null
  const date = new Date(Number(match[1]), Number(match[2]) - 1, Number(match[3]))
  return Number.isNaN(date.getTime()) ? null : date
}

function toYmd(date) {
  return `${date.getFullYear()}-${pad2(date.getMonth() + 1)}-${pad2(date.getDate())}`
}

function formatDateLong(date) {
  return `${date.getDate()} ${MONTHS[date.getMonth()]} ${date.getFullYear()}`
}

// Senin–Minggu yang memuat tanggal 'YYYY-MM-DD' itu, sebagai
// {from, to} 'YYYY-MM-DD' waktu lokal. Sengaja memakai komponen
// tanggal lokal (bukan toISOString/UTC): di zona waktu Jepang
// (UTC+9) toISOString menggeser tengah malam lokal ke hari UTC
// sebelumnya, sehingga minggunya bergeser jadi Minggu–Sabtu.
export function weekRangeYmd(dayYmd) {
  const date = parseYmd(dayYmd)
  if (!date) return null
  const offset = (date.getDay() + 6) % 7 // Senin = 0
  const monday = new Date(date)
  monday.setDate(date.getDate() - offset)
  const sunday = new Date(monday)
  sunday.setDate(monday.getDate() + 6)
  return { from: toYmd(monday), to: toYmd(sunday), monday, sunday }
}

function tableSuffix(table) {
  const value = String(table ?? '').trim()
  return value ? ` · Meja ${value}` : ''
}

// Label periode bahasa Indonesia dari filter history apa adanya di
// form saat tombol rekap ditekan. Mode dengan nilai kosong berarti
// backend menerima tanpa batas tanggal, jadi labelnya "Semua
// periode" supaya label tidak berbohong soal isi rekap.
export function periodLabel(filter = {}) {
  const { mode, day, month, year, from, to, table } = filter
  let label = 'Semua periode'
  if (mode === 'hari' && parseYmd(day)) {
    label = `Hari: ${formatDateLong(parseYmd(day))}`
  } else if (mode === 'minggu' && parseYmd(day)) {
    const week = weekRangeYmd(day)
    label =
      week.monday.getMonth() === week.sunday.getMonth() &&
      week.monday.getFullYear() === week.sunday.getFullYear()
        ? `Minggu: ${week.monday.getDate()}–${formatDateLong(week.sunday)}`
        : `Minggu: ${formatDateLong(week.monday)} – ${formatDateLong(week.sunday)}`
  } else if (mode === 'bulan' && /^\d{4}-\d{2}$/.test(String(month || ''))) {
    const [y, m] = String(month).split('-').map(Number)
    if (m >= 1 && m <= 12) label = `Bulan: ${MONTHS[m - 1]} ${y}`
  } else if (mode === 'tahun' && String(year || '').trim()) {
    label = `Tahun: ${String(year).trim()}`
  } else if (mode === 'rentang' && (parseYmd(from) || parseYmd(to))) {
    if (parseYmd(from) && parseYmd(to)) {
      label = `Rentang: ${formatDateLong(parseYmd(from))} – ${formatDateLong(parseYmd(to))}`
    } else if (parseYmd(from)) {
      label = `Rentang: sejak ${formatDateLong(parseYmd(from))}`
    } else {
      label = `Rentang: sampai ${formatDateLong(parseYmd(to))}`
    }
  }
  return label + tableSuffix(table)
}

// Slug nama file dari filter yang sama, mis. 'hari-2026-12-13',
// 'minggu-2026-12-07-sampai-2026-12-13', 'semua-periode-meja-5'.
export function periodSlug(filter = {}) {
  const { mode, day, month, year, from, to, table } = filter
  let slug = 'semua-periode'
  if (mode === 'hari' && parseYmd(day)) {
    slug = `hari-${day}`
  } else if (mode === 'minggu' && parseYmd(day)) {
    const week = weekRangeYmd(day)
    slug = `minggu-${week.from}-sampai-${week.to}`
  } else if (mode === 'bulan' && /^\d{4}-\d{2}$/.test(String(month || ''))) {
    slug = `bulan-${month}`
  } else if (mode === 'tahun' && String(year || '').trim()) {
    slug = `tahun-${String(year).trim()}`
  } else if (mode === 'rentang' && (parseYmd(from) || parseYmd(to))) {
    slug = `rentang-${parseYmd(from) ? from : 'awal'}-sampai-${parseYmd(to) ? to : 'akhir'}`
  }
  const tableValue = String(table ?? '').trim()
  return tableValue ? `${slug}-meja-${tableValue}` : slug
}

// Ringkasan rekap dari baris history. salesTotal = jumlah total
// tagihan; paidTotal/changeTotal hanya untuk kolom rincian/total
// tabel, bukan pemasukan.
export function buildRecap(rows = []) {
  // Audit pembatalan bukan penjualan: tidak dihitung jumlah/total.
  const salesRows = rows.filter((row) => row.source !== 'batal')
  const recap = {
    count: salesRows.length,
    cancelledCount: rows.length - salesRows.length,
    promoTotal: 0,
    subtotalTotal: 0,
    taxTotal: 0,
    salesTotal: 0,
    paidTotal: 0,
    changeTotal: 0,
  }
  for (const row of salesRows) {
    recap.promoTotal += Number(row.promo_discount || 0)
    recap.subtotalTotal += Number(row.subtotal || 0)
    recap.taxTotal += Number(row.tax_amount || 0)
    recap.salesTotal += Number(row.total || 0)
    recap.paidTotal += Number(row.amount_paid || 0)
    recap.changeTotal += Number(row.change_amount || 0)
  }
  return recap
}

function formatDateTime(value) {
  const date = value instanceof Date ? value : new Date(value)
  if (Number.isNaN(date.getTime())) return String(value ?? '-')
  return (
    `${date.getDate()} ${MONTHS_SHORT[date.getMonth()]} ${date.getFullYear()} ` +
    `${pad2(date.getHours())}.${pad2(date.getMinutes())}`
  )
}

const TRUNCATED_WARNING =
  'Peringatan: rekap ini terpotong pada 500 pembayaran terbaru untuk ' +
  'filter ini. Persempit periode atau filter meja untuk rekap yang lengkap.'

// --- Cetak A4 lewat dialog browser (iframe tersembunyi) ---

function escapeHtml(value) {
  return String(value ?? '')
    .replaceAll('&', '&amp;')
    .replaceAll('<', '&lt;')
    .replaceAll('>', '&gt;')
    .replaceAll('"', '&quot;')
}

let rekapPrintQueue = Promise.resolve()

function enqueueRekapPrint(html) {
  rekapPrintQueue = rekapPrintQueue.then(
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
          window.setTimeout(finish, 3000)
        } catch {
          resolve()
        }
      }),
  )
  return rekapPrintQueue
}

export function printRecap({ rows = [], period = '', printedBy = '-', truncated = false, printedAt, details = null } = {}) {
  const recap = buildRecap(rows)
  const detailRows = rows
    .map(
      (row) => `<tr>
        <td>${escapeHtml(formatDateTime(row.created_at))}</td>
        <td class="c">${escapeHtml(row.source === 'toko' ? 'Toko' : row.source === 'tabehodai' ? 'Tabehodai' : row.source === 'batal' ? `Batal ${row.table_number}` : row.table_number)}</td>
        <td>${escapeHtml(row.bill_code)}${row.corrected ? ' (Terkoreksi)' : ''}${row.source === 'batal' ? ' (Dibatalkan)' : ''}${row.promo_discount ? `<br>Promo -${formatYen(row.promo_discount)}` : ''}</td>
        <td>${escapeHtml(row.cashier || '-')}</td>
        <td class="r">${formatYen(row.subtotal)}</td>
        <td class="r">${formatYen(row.tax_amount)}</td>
        <td class="r">${formatYen(row.total)}</td>
        <td class="r">${formatYen(row.amount_paid)}</td>
        <td class="r">${formatYen(row.change_amount)}</td>
      </tr>${details && details[row.payment_id] ? `<tr><td colspan="9" style="padding-left:24px;color:#333">${details[row.payment_id].map((it) => {
          const voided = it.line_status === 'voided' || it.status === 'voided' || it.status === 'batal'
          const shop = String(it.source || '').includes('shop') || String(it.source || '').includes('toko')
          const line = `${escapeHtml(it.name)} x ${it.qty} @ ${formatYen(it.price ?? it.price_snapshot ?? it.unit_price)} = ${formatYen(it.subtotal)}${shop ? ' (Barang Toko)' : ''}${voided ? ' (Batal, tidak ditagih)' : ''}`
          return voided ? `<s>${line}</s>` : line
        }).join('<br>')}</td></tr>` : ''}`, 
    )
    .join('')
  const html = `<!DOCTYPE html><html lang="id"><head><meta charset="utf-8">
<title>Salira — Rekap Penjualan</title><style>
  @page { size: A4 portrait; margin: 12mm; }
  * { box-sizing: border-box; }
  body { font-family: Arial, Helvetica, sans-serif; color: #111; margin: 0; }
  h1 { font-size: 18px; margin: 0 0 4px; }
  p { font-size: 12px; margin: 3px 0; }
  .muted { color: #555; }
  .summary { margin: 12px 0; font-size: 13px; }
  .summary td { padding: 2px 18px 2px 0; }
  .warning { color: #b91c1c; font-weight: bold; }
  table.detail { width: 100%; border-collapse: collapse; font-size: 10.5px; margin-top: 10px; }
  table.detail th, table.detail td { border-bottom: 1px solid #ddd; padding: 4px 5px; text-align: left; vertical-align: top; }
  table.detail thead { display: table-header-group; }
  table.detail th { border-bottom: 2px solid #999; }
  td.r, th.r { text-align: right; }
  td.c, th.c { text-align: center; }
  tfoot td { font-weight: bold; border-top: 2px solid #999; }
</style></head><body>
  <h1>Salira — Rekap Penjualan</h1>
  <p>${escapeHtml(period)}</p>
  <p class="muted">Dicetak ${escapeHtml(formatDateTime(printedAt || new Date()))} oleh ${escapeHtml(printedBy || '-')}</p>
  ${truncated ? `<p class="warning">${escapeHtml(TRUNCATED_WARNING)}</p>` : ''}
  <table class="summary">
    <tr><td>Jumlah tagihan</td><td><strong>${recap.count}</strong></td></tr>
    ${recap.cancelledCount ? `<tr><td>Tagihan dibatalkan</td><td>${recap.cancelledCount} (tidak dihitung penjualan)</td></tr>` : ''}
    ${recap.promoTotal ? `<tr><td>Promo paket</td><td>-${formatYen(recap.promoTotal)}</td></tr>` : ''}
    <tr><td>Subtotal</td><td>${formatYen(recap.subtotalTotal)}</td></tr>
    <tr><td>Pajak konsumsi</td><td>${formatYen(recap.taxTotal)}</td></tr>
    <tr><td>Total penjualan</td><td><strong>${formatYen(recap.salesTotal)}</strong></td></tr>
  </table>
  <table class="detail">
    <thead><tr>
      <th>Waktu bayar</th><th class="c">Meja</th><th>Kode tagihan</th><th>Kasir</th>
      <th class="r">Subtotal</th><th class="r">Pajak konsumsi</th><th class="r">Total</th>
      <th class="r">Dibayar</th><th class="r">Kembalian</th>
    </tr></thead>
    <tbody>${detailRows}</tbody>
    <tfoot><tr>
      <td colspan="4">Total</td>
      <td class="r">${formatYen(recap.subtotalTotal)}</td>
      <td class="r">${formatYen(recap.taxTotal)}</td>
      <td class="r">${formatYen(recap.salesTotal)}</td>
      <td class="r">${formatYen(recap.paidTotal)}</td>
      <td class="r">${formatYen(recap.changeTotal)}</td>
    </tr></tfoot>
  </table>
</body></html>`
  return enqueueRekapPrint(html)
}

// --- PDF beneran, ditulis tangan tanpa dependensi baru ---
// A4, font bawaan Helvetica/Helvetica-Bold, encoding WinAnsi
// (¥ = 0xA5). Karakter yang tidak ada di WinAnsi diganti '?'.
// Stream konten tidak dikompresi supaya isinya bisa diperiksa uji.

const WINANSI_SPECIALS = {
  '€': 0x80, '…': 0x85, '‘': 0x91, '’': 0x92,
  '“': 0x93, '”': 0x94, '•': 0x95, '–': 0x96, '—': 0x97,
}

function pdfEscapeText(value) {
  let out = ''
  for (const ch of String(value ?? '')) {
    const code = ch.codePointAt(0)
    let byte
    if (code >= 0x20 && code <= 0x7e) byte = code
    else if (code >= 0xa0 && code <= 0xff) byte = code
    else if (WINANSI_SPECIALS[ch] !== undefined) byte = WINANSI_SPECIALS[ch]
    else byte = 0x3f // '?'
    if (byte === 0x28 || byte === 0x29 || byte === 0x5c) {
      out += '\\' + String.fromCharCode(byte)
    } else if (byte < 0x20 || byte > 0x7e) {
      out += '\\' + byte.toString(8).padStart(3, '0')
    } else {
      out += String.fromCharCode(byte)
    }
  }
  return out
}

// Perkiraan lebar teks Helvetica untuk rata kanan/tengah.
function approxTextWidth(text, size) {
  let units = 0
  for (const ch of String(text)) {
    if (ch >= '0' && ch <= '9') units += 0.556
    else if (ch === '¥') units += 0.556
    else if (ch === '.' || ch === ',' || ch === ':' || ch === '/' || ch === '·') units += 0.278
    else if (ch === ' ') units += 0.278
    else if (ch === '-') units += 0.333
    else if (ch === '–' || ch === '—') units += 0.556
    else if (ch >= 'A' && ch <= 'Z') units += 0.667
    else units += 0.5
  }
  return units * size
}

function truncateText(text, maxChars) {
  const value = String(text ?? '')
  return value.length > maxChars ? value.slice(0, maxChars - 1) + '…' : value
}

export function buildRecapPdfBytes({
  rows = [],
  period = '',
  printedBy = '-',
  truncated = false,
  printedAt,
} = {}) {
  const recap = buildRecap(rows)
  const pageWidth = 595.28
  const pageHeight = 841.89
  const margin = 36
  const contentWidth = pageWidth - margin * 2
  // Lebar kolom tabel rincian, jumlahnya = lebar isi (523.28).
  const columns = [
    { key: 'waktu', label: 'Waktu bayar', width: 92, align: 'left' },
    { key: 'meja', label: 'Meja', width: 34, align: 'center' },
    { key: 'kode', label: 'Kode tagihan', width: 64, align: 'left' },
    { key: 'kasir', label: 'Kasir', width: 60, align: 'left' },
    { key: 'subtotal', label: 'Subtotal', width: 56, align: 'right' },
    { key: 'tax', label: 'Pajak konsumsi', width: 46, align: 'right' },
    { key: 'total', label: 'Total', width: 56, align: 'right' },
    { key: 'dibayar', label: 'Dibayar', width: 58, align: 'right' },
    { key: 'kembalian', label: 'Kembalian', width: 57.28, align: 'right' },
  ]
  const columnX = []
  {
    let x = margin
    for (const column of columns) {
      columnX.push(x)
      x += column.width
    }
  }

  const pages = []
  let ops = []
  const text = (x, y, font, size, value, gray = 0) => {
    ops.push(
      `${gray} g BT /${font} ${size} Tf ${x.toFixed(2)} ${y.toFixed(2)} Td (${pdfEscapeText(value)}) Tj ET`,
    )
  }
  const rightText = (xRight, y, font, size, value, gray = 0) => {
    text(xRight - approxTextWidth(value, size), y, font, size, value, gray)
  }
  const centerText = (xCenter, y, font, size, value, gray = 0) => {
    text(xCenter - approxTextWidth(value, size) / 2, y, font, size, value, gray)
  }
  const hline = (y, widthPt = 0.6, gray = 0.55) => {
    ops.push(
      `${gray} G ${widthPt} w ${margin} ${y.toFixed(2)} m ${(margin + contentWidth).toFixed(2)} ${y.toFixed(2)} l S`,
    )
  }

  function tableHeader(y) {
    columns.forEach((column, i) => {
      if (column.align === 'right') {
        rightText(columnX[i] + column.width - 3, y, 'F2', 8, column.label)
      } else if (column.align === 'center') {
        centerText(columnX[i] + column.width / 2, y, 'F2', 8, column.label)
      } else {
        text(columnX[i] + 3, y, 'F2', 8, column.label)
      }
    })
    hline(y - 5, 1, 0.35)
    return y - 19
  }

  function rowCells(row) {
    return [
      formatDateTime(row.created_at),
      row.source === 'toko' ? 'Toko' : row.source === 'tabehodai' ? 'Hodai' : row.source === 'batal' ? `Batal ${row.table_number}` : String(row.table_number ?? '-'),
      truncateText(`${row.bill_code}${row.corrected ? '*' : ''}${row.source === 'batal' ? ' BATAL' : ''}`, 14),
      truncateText(row.cashier || '-', 13),
      formatYen(row.subtotal),
      formatYen(row.tax_amount),
      formatYen(row.total),
      formatYen(row.amount_paid),
      formatYen(row.change_amount),
    ]
  }

  function drawRow(cells, y, font) {
    cells.forEach((cell, i) => {
      const column = columns[i]
      if (column.align === 'right') {
        rightText(columnX[i] + column.width - 3, y, font, 8, cell)
      } else if (column.align === 'center') {
        centerText(columnX[i] + column.width / 2, y, font, 8, cell)
      } else {
        text(columnX[i] + 3, y, font, 8, cell)
      }
    })
  }

  // Halaman pertama: judul, periode, ringkasan, lalu tabel.
  ops = []
  text(margin, 800, 'F2', 16, 'Salira — Rekap Penjualan')
  text(margin, 780, 'F1', 11, period)
  text(
    margin,
    764,
    'F1',
    9,
    `Dicetak ${formatDateTime(printedAt || new Date())} oleh ${printedBy || '-'}`,
    0.35,
  )
  text(margin, 740, 'F2', 11, 'Ringkasan')
  const summaryLines = [
    ['Jumlah tagihan', String(recap.count), 'F1'],
    ...(recap.cancelledCount ? [['Dibatalkan', `${recap.cancelledCount} (bukan penjualan)`, 'F1']] : []),
    ...(recap.promoTotal ? [['Promo paket', `-${formatYen(recap.promoTotal)}`, 'F1']] : []),
    ['Subtotal', formatYen(recap.subtotalTotal), 'F1'],
    ['Pajak konsumsi', formatYen(recap.taxTotal), 'F1'],
    ['Total penjualan', formatYen(recap.salesTotal), 'F2'],
  ]
  summaryLines.forEach(([label, value, font], i) => {
    const y = 724 - i * 14
    text(margin, y, 'F1', 10, label)
    text(margin + 150, y, font, 10, value)
  })
  let headerY = 656 - Math.max(0, summaryLines.length - 4) * 14
  if (truncated) {
    // Peringatan dipotong dua baris tetap supaya tidak meluber.
    text(margin, 662, 'F2', 9, 'Peringatan: rekap ini terpotong pada 500 pembayaran terbaru untuk filter ini.')
    text(margin, 650, 'F2', 9, 'Persempit periode atau filter meja untuk rekap yang lengkap.')
    headerY = 628
  }
  let y = tableHeader(headerY)

  const bottomLimit = 56
  const rowStep = 13
  function newPage() {
    pages.push(ops)
    ops = []
    text(margin, 800, 'F2', 11, 'Salira — Rekap Penjualan (lanjutan)')
    text(margin, 784, 'F1', 9, period, 0.35)
    y = tableHeader(762)
  }

  for (const row of rows) {
    if (y < bottomLimit) newPage()
    drawRow(rowCells(row), y, 'F1')
    hline(y - 4, 0.4, 0.85)
    y -= rowStep
  }

  // Baris total; pindah halaman kalau tidak muat.
  if (y < bottomLimit + 6) newPage()
  hline(y + 8, 1, 0.35)
  drawRow(
    [
      'Total',
      '',
      '',
      '',
      formatYen(recap.subtotalTotal),
      formatYen(recap.taxTotal),
      formatYen(recap.salesTotal),
      formatYen(recap.paidTotal),
      formatYen(recap.changeTotal),
    ],
    y - 4,
    'F2',
  )
  pages.push(ops)

  // Rakit objek PDF. Nomor objek: 1 katalog, 2 halaman, 3-4 font,
  // lalu pasangan halaman/isi untuk tiap halaman.
  const objects = []
  const pageObjectNumbers = pages.map((_, i) => 5 + i * 2)
  objects[1] = '<< /Type /Catalog /Pages 2 0 R >>'
  objects[2] =
    `<< /Type /Pages /Kids [${pageObjectNumbers.map((n) => `${n} 0 R`).join(' ')}] ` +
    `/Count ${pages.length} >>`
  objects[3] = '<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>'
  objects[4] =
    '<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica-Bold /Encoding /WinAnsiEncoding >>'
  pages.forEach((pageOps, i) => {
    const footer = []
    const footerText = `Halaman ${i + 1} dari ${pages.length}`
    footer.push(
      `0.45 g BT /F1 8 Tf ${(pageWidth / 2 - approxTextWidth(footerText, 8) / 2).toFixed(2)} 30 Td (${pdfEscapeText(footerText)}) Tj ET`,
    )
    const stream = [...pageOps, ...footer].join('\n')
    const pageObj = 5 + i * 2
    const contentObj = pageObj + 1
    objects[pageObj] =
      `<< /Type /Page /Parent 2 0 R /MediaBox [0 0 ${pageWidth} ${pageHeight}] ` +
      `/Resources << /Font << /F1 3 0 R /F2 4 0 R >> >> /Contents ${contentObj} 0 R >>`
    objects[contentObj] = `<< /Length ${stream.length} >>\nstream\n${stream}\nendstream`
  })

  let pdf = '%PDF-1.4\n'
  const offsets = [0]
  for (let n = 1; n < objects.length; n += 1) {
    offsets[n] = pdf.length
    pdf += `${n} 0 obj\n${objects[n]}\nendobj\n`
  }
  const xrefStart = pdf.length
  pdf += `xref\n0 ${objects.length}\n`
  pdf += '0000000000 65535 f \n'
  for (let n = 1; n < objects.length; n += 1) {
    pdf += `${String(offsets[n]).padStart(10, '0')} 00000 n \n`
  }
  pdf +=
    `trailer\n<< /Size ${objects.length} /Root 1 0 R >>\n` +
    `startxref\n${xrefStart}\n%%EOF\n`

  const bytes = new Uint8Array(pdf.length)
  for (let i = 0; i < pdf.length; i += 1) bytes[i] = pdf.charCodeAt(i) & 0xff
  return bytes
}

export function downloadRecapPdf({
  rows = [],
  period = '',
  slug = 'rekap',
  printedBy = '-',
  truncated = false,
  printedAt,
} = {}) {
  const bytes = buildRecapPdfBytes({ rows, period, printedBy, truncated, printedAt })
  const blob = new Blob([bytes], { type: 'application/pdf' })
  const url = URL.createObjectURL(blob)
  const link = document.createElement('a')
  link.href = url
  link.download = `salira-rekap-${slug || 'rekap'}.pdf`
  document.body.appendChild(link)
  link.click()
  link.remove()
  window.setTimeout(() => URL.revokeObjectURL(url), 4000)
}
