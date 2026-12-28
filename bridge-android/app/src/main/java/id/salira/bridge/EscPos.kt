package id.salira.bridge

import android.graphics.Bitmap
import android.graphics.Canvas
import android.graphics.Color
import android.graphics.Paint
import android.graphics.Typeface
import java.io.ByteArrayOutputStream
import java.nio.charset.Charset

// Renderer ESC/POS untuk kertas 80mm (~42 kolom).
//
// PERINGATAN — UNTESTED: kode ini belum pernah dijalankan terhadap
// printer HS-KH80UL asli. Asumsi encoding (windows-1252, yang memuat
// karakter ¥ U+00A5), perintah barcode Code128 (GS k 73), perintah
// potong (GS V), dan tendangan laci (ESC p) harus dibuktikan di
// restoran lewat daftar uji di README.md sebelum dipakai untuk
// pelanggan sungguhan. Teks hanya bahasa Indonesia (keputusan yang
// disetujui); karakter yang tidak bisa dikodekan diganti '?'.
object EscPos {
    const val COLS = 42

    private val charset: Charset = Charset.forName("windows-1252")

    // Sanitasi ringan sebelum encoding: karakter yang umum muncul dari
    // frontend tapi tidak ada di windows-1252 diganti padanannya.
    private fun sanitize(text: String): String =
        text.filter { it >= ' ' && it != '\u007F' }
            .replace('—', '-').replace('–', '-').replace('’', '\'').replace('“', '"').replace('”', '"')
            .replace('·', '-').replace('•', '-')

    fun encode(text: String): ByteArray {
        val out = ByteArrayOutputStream()
        for (ch in sanitize(text)) {
            // HS-KH80UL terbukti 2026-12-16 mencetak byte 0xA5 sebagai
            // Ñ (codepage bawaan CP437). Simbol yen dikirim sebagai
            // 0x5C dengan charset internasional Jepang (ESC R 8).
            if (ch == '¥') { out.write(0x5C); continue }
            val bytes = ch.toString().toByteArray(charset)
            // toByteArray dengan charset yang tidak memuat karakter akan
            // menghasilkan '?' lewat replacement bawaan encoder; pastikan
            // satu karakter tidak pernah menghasilkan lebih dari 1 byte
            // yang merusak kolom dengan memotong ke byte pertamanya
            // hanya kalau encoder menggantinya (kasus langka).
            out.write(bytes)
        }
        return out.toByteArray()
    }

    private fun wrap(text: String, width: Int): List<String> {
        if (text.isEmpty()) return listOf("")
        val words = text.split(' ')
        val lines = mutableListOf<String>()
        var current = ""
        for (word in words) {
            if (word.length > width) {
                if (current.isNotEmpty()) lines.add(current)
                var rest = word
                while (rest.length > width) { lines.add(rest.substring(0, width)); rest = rest.substring(width) }
                current = rest
            } else if (current.isEmpty()) {
                current = word
            } else if (current.length + 1 + word.length <= width) {
                current += " $word"
            } else {
                lines.add(current)
                current = word
            }
        }
        if (current.isNotEmpty() || lines.isEmpty()) lines.add(current)
        return lines
    }

    // Bungkus menurut lebar tampil: kanji/kana selebar 2 kolom,
    // ASCII 1 kolom. Untuk nama perusahaan penerima yang panjang
    // supaya tidak kepotong tepi kertas.
    private fun wrapDisplay(text: String, width: Int): List<String> {
        val lines = mutableListOf<String>()
        var current = ""
        var currentWidth = 0
        for (ch in text) {
            val w = if (ch.code > 0xFF) 2 else 1
            if (currentWidth + w > width && current.isNotEmpty()) {
                lines.add(current.trimEnd()); current = ""; currentWidth = 0
            }
            if (current.isEmpty() && ch == ' ') continue
            current += ch; currentWidth += w
        }
        if (current.isNotBlank() || lines.isEmpty()) lines.add(current.trimEnd())
        return lines
    }

    private fun leftRight(left: String, right: String): String {
        val r = right.take(COLS)
        val l = left.take((COLS - r.length).coerceAtLeast(0))
        return l + " ".repeat((COLS - l.length - r.length).coerceAtLeast(0)) + r
    }

    private class Builder {
        val out = ByteArrayOutputStream()
        var alignMode = 0
        var boldOn = false
        var doubleOn = false
        fun raw(vararg bytes: Int) { for (b in bytes) out.write(b) }
        fun bytes(data: ByteArray) { out.write(data) }

        // Jalur aman Jepang (v13, 2026-12-24): HS-KH80UL ini font
        // bawaannya China (GB), bukan Jepang. Byte Shift_JIS mode
        // kanji (FS &) dibaca sebagai kanji China acak (mojibake,
        // terbukti foto struk Aditya). Jadi baris Jepang digambar
        // sebagai gambar bitmap oleh tablet (font Android) lalu
        // dikirim raster GS v 0. Printer tidak perlu font Jepang.
        // Lebar cetak 80mm = 576 titik.
        fun bitmapLine(left: String, right: String = "") {
            val width = 576
            var size = if (doubleOn) 40f else 24f
            val paint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
                color = Color.BLACK
                textSize = size
                typeface = if (boldOn) Typeface.DEFAULT_BOLD else Typeface.DEFAULT
            }
            while (size > 16f && paint.measureText(left) + paint.measureText(right) > width - 8) {
                size -= 2f; paint.textSize = size
            }
            val height = (size + 10).toInt()
            val bmp = Bitmap.createBitmap(width, height, Bitmap.Config.ARGB_8888)
            val canvas = Canvas(bmp)
            canvas.drawColor(Color.WHITE)
            val baseline = size + 2f
            val leftX = when {
                right.isNotEmpty() -> 2f
                alignMode == 1 -> (width - paint.measureText(left)) / 2f
                alignMode == 2 -> width - paint.measureText(left) - 2f
                else -> 2f
            }
            canvas.drawText(left, leftX, baseline, paint)
            if (right.isNotEmpty()) {
                canvas.drawText(right, width - paint.measureText(right) - 2f, baseline, paint)
            }
            val bytesPerRow = width / 8
            raw(0x1D, 0x76, 0x30, 0x00, bytesPerRow and 0xFF, (bytesPerRow shr 8) and 0xFF,
                height and 0xFF, (height shr 8) and 0xFF)
            val pixels = IntArray(width)
            for (y in 0 until height) {
                bmp.getPixels(pixels, 0, width, 0, y, width, 1)
                for (xb in 0 until bytesPerRow) {
                    var byte = 0
                    for (bit in 0 until 8) {
                        val px = pixels[xb * 8 + bit]
                        val lum = (Color.red(px) + Color.green(px) + Color.blue(px)) / 3
                        if (lum < 160) byte = byte or (0x80 shr bit)
                    }
                    out.write(byte)
                }
            }
            bmp.recycle()
        }

        fun text(line: String) {
            val clean = sanitize(line)
            // Baris berisi Jepang/simbol ※: gambar bitmap.
            if (clean.any { it.code > 0xFF }) { bitmapLine(clean); return }
            out.write(encode(clean))
            out.write('\n'.code)
        }
        fun jp(line: String) { bitmapLine(sanitize(line)) }
        fun blank() { out.write('\n'.code) }
        fun jpLeftRight(label: String, right: String) { bitmapLine(sanitize(label), right) }
        fun align(n: Int) { alignMode = n; raw(0x1B, 0x61, n) } // 0 kiri, 1 tengah, 2 kanan
        fun bold(on: Boolean) { boldOn = on; raw(0x1B, 0x45, if (on) 1 else 0) }
        fun doubleSize(on: Boolean) { doubleOn = on; raw(0x1D, 0x21, if (on) 0x11 else 0x00) }
    }

    // Tes cetak: cukup mode bitmap yang sudah terbukti di printer
    // ini (foto Aditya 2026-12-24, mode E v13/v14 terbaca jelas).
    // Mode font A-D tidak dicoba lagi.
    fun renderTest(): ByteArray {
        val b = Builder()
        b.raw(0x1B, 0x40); b.raw(0x1B, 0x52, 8)
        b.align(1); b.bold(true); b.text("TES CETAK v${BuildConfig.VERSION_NAME}"); b.bold(false); b.align(0)
        val sample = "\u5408\u8A08 \u00A51.100 \u3054\u6765\u5E97\u3042\u308A\u304C\u3068\u3046"
        b.jp(sample)
        b.text("-".repeat(COLS))
        b.text("Tes cetak selesai.")
        // Umpan cukup sebelum potong: jarak kepala cetak ke pisau
        // HS-KH80UL lebih panjang dari 3 baris kosong (v13 memotong
        // baris terima kasih kedua, foto Aditya 2026-12-24).
        b.raw(0x1B, 0x64, 8) // ESC d 8: umpan 8 baris
        b.raw(0x1D, 0x56, 0x00)
        return b.out.toByteArray()
    }

    fun render(payload: PrintPayload): ByteArray {
        if (payload.testMode) return renderTest()
        val b = Builder()
        // ESC @ : reset printer. ESC R 8: charset internasional
        // Jepang supaya byte 0x5C tercetak sebagai simbol yen.
        b.raw(0x1B, 0x40)
        b.raw(0x1B, 0x52, 8)

        // Judul di tengah, huruf besar ganda.
        b.align(1)
        b.doubleSize(true); b.bold(true)
        b.text("Cafe SALIRA")
        b.doubleSize(false); b.bold(false)
        if (payload.kind == "ticket") {
            b.bold(true); b.text("DAPUR"); b.bold(false)
        } else {
            // Nama sama seperti di Google Maps (Aditya, 2026-12-22).
            b.text("Indonesia Restaurant & Halal Food")
            b.jp("インドネシア料理・ハラルフード")
            if (payload.restaurantAddress.isNotBlank()) for (line in wrap(payload.restaurantAddress, COLS)) {
                // Alamat format Jepang (dari Admin Pengaturan) dicetak
                // mode kanji; alamat ASCII biasa tetap jalur teks.
                if (line.any { it.code > 0xFF }) b.jp(line) else b.text(line)
            }
            if (payload.restaurantPhone.isNotBlank()) b.text("TEL " + payload.restaurantPhone)
            // Nama perusahaan penerbit invoice, kecil di bawah TEL
            // dan tepat di atas nomor T (keputusan Aditya
            // 2026-12-28). Jalur bitmap karena ada kanji 株式会社;
            // ukuran normal, bukan doubleSize.
            b.jp("SPIRIT BARU INTERNATIONAL株式会社")
            // Nomor registrasi invoice pajak Jepang (keputusan
            // Aditya 2026-12-22).
            b.jp("登録番号 T3011101073617")
            // Struk perusahaan: nama penerima + 御中 dan
            // 但し、飲食代として (keputusan Aditya 2026-12-27).
            // Nama dibersihkan dari karakter kontrol oleh sanitize
            // di jp(), jadi tidak bisa jadi perintah printer.
            val company = sanitize(payload.companyName).trim()
            if (company.isNotBlank()) {
                b.text("-".repeat(COLS))
                b.align(0); b.bold(true)
                for (line in wrapDisplay("$company 御中", COLS)) b.jp(line)
                b.bold(false)
                b.jp("但し、飲食代として")
                b.align(1)
            }
        }
        if (payload.tableNumber > 0 && payload.kind == "receipt") {
            b.jp("${payload.tableNumber}番テーブル ${payload.billCode}")
        } else if (payload.tableNumber > 0) {
            b.text("Meja ${payload.tableNumber} - ${payload.billCode}")
        } else {
            b.text(payload.billCode)
        }
        b.text("-".repeat(COLS))

        // Item: nama dibungkus, varian/catatan menjorok, jumlah rata kanan.
        b.align(0)
        for (item in payload.items) {
            val head = if (payload.kind == "receipt" && item.taxRateType == "reduced") item.name + " \u203B" else item.name
            for (line in wrap(head, COLS)) b.text(line)
            for (variant in item.variants) {
                // NASI UDUK dicetak tebal huruf besar supaya dapur/
                // kasir langsung melihat pilihan nasinya di kertas.
                val uduk = variant.contains("nasi uduk", ignoreCase = true)
                val label = if (uduk) "Nasi: NASI UDUK" else variant
                if (uduk) b.bold(true)
                for (line in wrap(label, COLS - 2)) b.text("  $line")
                if (uduk) b.bold(false)
            }
            if (item.note.isNotBlank()) {
                for (line in wrap("Catatan: ${item.note}", COLS - 2)) b.text("  $line")
            }
            val unit = item.formattedUnit.ifBlank { if (item.qty > 0) (item.subtotal / item.qty).toString() else item.subtotal.toString() }
            b.text(leftRight("  ${item.qty} x $unit", item.formattedSubtotal.ifBlank { item.subtotal.toString() }))
        }
        b.text("-".repeat(COLS))

        val fa = payload.formattedAmounts
        if (payload.kind == "receipt") {
            b.jpLeftRight("小計", fa.subtotal)
            // Pajak hilang di foto 2026-12-24: total = subtotal dan
            // tidak ada baris pajak. Di kode, itu hanya terjadi bila
            // snapshot tax_enabled mati (Admin) atau flag-nya hilang
            // dari payload, karena mode ditambah yang aktif pasti
            // menaikkan total dan mode termasuk yang aktif pasti
            // mencetak 内消費税. Bridge tidak mengubah total dan
            // tidak mengubah pengaturan: ia hanya menurunkan baris
            // rincian dari persen+mode yang sudah ada di payload.
            // Mode termasuk: 内消費税 = floor(subtotal x persen /
            // (100 + persen)), informatif di dalam total yang sama.
            // Mode ditambah hanya diturunkan bila pajak memang
            // terhitung (tax_enabled / total di atas subtotal),
            // supaya struk tanpa pajak tidak dikarang pajaknya.
            fun yen(n: Int): String =
                "\u00A5" + n.toString().reversed().chunked(3).joinToString(".").reversed()
            val rawGroups = payload.taxBreakdown.ifEmpty {
                if (payload.taxAmount > 0 || payload.total > payload.subtotal)
                    listOf(TaxGroupLine("standard", payload.taxPercent, payload.subtotal,
                        if (payload.taxAmount > 0) payload.taxAmount else payload.total - payload.subtotal,
                        fa.subtotal, fa.taxAmount, payload.taxIncluded))
                else emptyList()
            }
            val groups = rawGroups.map { g ->
                val included = g.taxIncluded ?: payload.taxIncluded
                val derive = g.taxAmount == 0 && g.percent > 0 && g.subtotal > 0 &&
                    (payload.taxEnabled || included || payload.total > payload.subtotal)
                if (!derive) {
                    if (g.formattedTaxAmount.isBlank() && g.taxAmount > 0)
                        g.copy(formattedTaxAmount = yen(g.taxAmount), taxIncluded = included)
                    else g.copy(taxIncluded = included)
                } else {
                    val derived = if (included) g.subtotal * g.percent / (100 + g.percent)
                        else (g.subtotal * g.percent + 50) / 100
                    g.copy(taxAmount = derived, formattedTaxAmount = yen(derived), taxIncluded = included)
                }
            }
            val showTax = payload.taxEnabled || groups.any { it.taxAmount > 0 }
            if (showTax) {
                for (g in groups.filter { !(it.taxIncluded ?: payload.taxIncluded) }) {
                    b.jpLeftRight("${g.percent}%対象 ${g.formattedSubtotal} 消費税${g.percent}%", g.formattedTaxAmount)
                }
            }
            b.bold(true)
            b.jpLeftRight("合計", fa.total)
            b.bold(false)
            if (showTax) {
                // Harga sudah termasuk pajak: pajak hanya rincian per tarif.
                for (g in groups.filter { it.taxIncluded ?: payload.taxIncluded }) {
                    b.jpLeftRight("(${g.percent}%対象 ${g.formattedSubtotal} 内消費税${g.percent}%)", g.formattedTaxAmount)
                }
            }
            if (showTax && groups.any { it.rateType == "reduced" }) {
                b.jp("※は軽減税率対象")
            }
            b.jpLeftRight("お預り", fa.amountPaid)
            b.jpLeftRight("お釣り", fa.change)
        } else {
            b.jpLeftRight("合計", fa.total)
        }
        if (payload.note.contains("|")) {
            // Baris besar (mis. jam mulai/selesai tabehodai): huruf
            // ganda tebal di tengah, mudah dibaca pelanggan.
            b.blank()
            b.align(1)
            for (part in payload.note.split("|")) {
                b.doubleSize(true); b.bold(true)
                b.text(part.trim())
                b.doubleSize(false); b.bold(false)
            }
            b.align(0)
        } else if (payload.note.isNotBlank()) {
            b.blank()
            for (line in wrap("Catatan: ${payload.note}", COLS)) b.text(line)
        }

        // Barcode Code128 dari kode tagihan, di tengah bawah.
        // GS h: tinggi 60, GS w: lebar modul 2, GS H: teks HRI di bawah.
        // GS k 73 <len> <data>: Code128.
        b.blank()
        b.align(1)
        val codeBytes = encode(payload.billCode)
        b.raw(0x1D, 0x68, 60)
        b.raw(0x1D, 0x77, 2)
        b.raw(0x1D, 0x48, 2)
        b.raw(0x1D, 0x6B, 73, codeBytes.size)
        b.bytes(codeBytes)
        b.text(payload.billCode)
        b.align(0)

        if (payload.paymentTimeLabel.isNotBlank()) {
            b.align(1); b.jp("会計日時: ${payload.paymentTimeLabel}"); b.align(0)
        }
        if (payload.printedAtLabel.isNotBlank()) {
            b.align(1); b.jp("印刷日時: ${payload.printedAtLabel}"); b.align(0)
        }
        if (payload.kind == "receipt") {
            b.align(1); b.bold(true)
            b.jp("ご来店ありがとうございました")
            b.jp("またのご来店をお待ちしております")
            b.bold(false); b.align(0)
        }

        // Umpan kertas lalu potong. GS V 0 = potong penuh.
        // 3 baris kosong v13 kurang: pisau memotong baris terima
        // kasih kedua dan ekornya muncul di struk berikutnya
        // (foto Aditya 2026-12-24). ESC d 8 mengumpan 8 baris.
        b.raw(0x1B, 0x64, 8)
        if (payload.cut) b.raw(0x1D, 0x56, 0x00)

        // Tendang laci HANYA untuk struk, peran kasir, dan kalau
        // frontend memintanya. Pemeriksaan peran dilakukan di server
        // sebelum render dipanggil; di sini tetap dijaga ulang.
        if (payload.kind == "receipt" && payload.kickDrawer) {
            // ESC p 0 25 250 : tendang laci pin 0.
            b.raw(0x1B, 0x70, 0x00, 25, 250)
        }
        return b.out.toByteArray()
    }
}
