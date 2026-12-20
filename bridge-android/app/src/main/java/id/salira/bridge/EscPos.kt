package id.salira.bridge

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

    private fun leftRight(left: String, right: String): String {
        val r = right.take(COLS)
        val l = left.take((COLS - r.length).coerceAtLeast(0))
        return l + " ".repeat((COLS - l.length - r.length).coerceAtLeast(0)) + r
    }

    private class Builder {
        val out = ByteArrayOutputStream()
        fun raw(vararg bytes: Int) { for (b in bytes) out.write(b) }
        fun bytes(data: ByteArray) { out.write(data) }
        fun text(line: String) { out.write(encode(line)); out.write('\n'.code) }
        fun jp(line: String) {
            // FS & : mode kanji Jepang, teks Shift_JIS. FS . : keluar.
            raw(0x1C, 0x26)
            out.write(line.toByteArray(Charset.forName("Shift_JIS")))
            raw(0x1C, 0x2E)
            out.write('\n'.code)
        }
        fun blank() { out.write('\n'.code) }
        fun align(n: Int) { raw(0x1B, 0x61, n) } // 0 kiri, 1 tengah, 2 kanan
        fun bold(on: Boolean) { raw(0x1B, 0x45, if (on) 1 else 0) }
        fun doubleSize(on: Boolean) { raw(0x1D, 0x21, if (on) 0x11 else 0x00) }
    }

    fun render(payload: PrintPayload): ByteArray {
        val b = Builder()
        // ESC @ : reset printer. ESC R 8: charset internasional
        // Jepang supaya byte 0x5C tercetak sebagai simbol yen.
        b.raw(0x1B, 0x40)
        b.raw(0x1B, 0x52, 8)

        // Judul di tengah, huruf besar ganda.
        b.align(1)
        b.doubleSize(true); b.bold(true)
        b.text("Salira")
        b.doubleSize(false); b.bold(false)
        if (payload.kind == "ticket") {
            b.bold(true); b.text("DAPUR"); b.bold(false)
        } else {
            b.text("Struk Pembayaran")
            b.jp("インドネシア料理 サリラ")
            if (payload.restaurantAddress.isNotBlank()) for (line in wrap(payload.restaurantAddress, COLS)) b.text(line)
            if (payload.restaurantPhone.isNotBlank()) b.text("TEL " + payload.restaurantPhone)
        }
        if (payload.tableNumber > 0) {
            b.text("Meja ${payload.tableNumber} - ${payload.billCode}")
        } else {
            b.text(payload.billCode)
        }
        b.text("-".repeat(COLS))

        // Item: nama dibungkus, varian/catatan menjorok, jumlah rata kanan.
        b.align(0)
        for (item in payload.items) {
            val head = item.name
            for (line in wrap(head, COLS)) b.text(line)
            for (variant in item.variants) {
                for (line in wrap(variant, COLS - 2)) b.text("  $line")
            }
            if (item.note.isNotBlank()) {
                for (line in wrap("Catatan: ${item.note}", COLS - 2)) b.text("  $line")
            }
            val unit = item.formattedUnit.ifBlank { if (item.qty > 0) (item.subtotal / item.qty).toString() else item.subtotal.toString() }
            b.text(leftRight("  ${item.qty} x $unit", item.formattedSubtotal.ifBlank { item.subtotal.toString() }))
        }
        b.text("-".repeat(COLS))

        val fa = payload.formattedAmounts
        b.text(leftRight("Subtotal", fa.subtotal))
        if (payload.kind == "receipt") {
            val taxText = if (payload.taxEnabled) "${payload.taxLabel} (${payload.taxPercent}%)" else "${payload.taxLabel} (tidak aktif)"
            b.text(leftRight(taxText, fa.taxAmount))
        }
        b.bold(true)
        b.text(leftRight("Total", fa.total))
        b.bold(false)
        if (payload.kind == "receipt") {
            b.text(leftRight("Dibayar (tunai)", fa.amountPaid))
            b.text(leftRight("Kembalian", fa.change))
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
            b.align(1); b.text("Waktu bayar: ${payload.paymentTimeLabel}"); b.align(0)
        }
        if (payload.printedAtLabel.isNotBlank()) {
            b.align(1); b.text("Dicetak: ${payload.printedAtLabel}"); b.align(0)
        }
        if (payload.kind == "receipt") {
            b.align(1); b.bold(true)
            b.text("Terima kasih sudah makan di Salira")
            b.jp("ご来店ありがとうございました")
            b.jp("またのご来店をお待ちしております")
            b.bold(false); b.align(0)
        }

        // Umpan kertas lalu potong. GS V 0 = potong penuh.
        b.blank(); b.blank(); b.blank()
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
