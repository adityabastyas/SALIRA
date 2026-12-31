package id.salira.bridge

import android.content.Context
import org.json.JSONObject
import java.io.BufferedReader
import java.io.InputStreamReader
import java.io.OutputStream
import java.net.InetAddress
import java.net.ServerSocket
import java.net.Socket
import java.nio.charset.StandardCharsets
import java.util.concurrent.ExecutorService
import java.util.concurrent.Executors
import java.util.concurrent.TimeUnit

// Server HTTP lokal bridge. Hanya mendengarkan loopback (127.0.0.1),
// tanpa dependensi eksternal: ServerSocket + parser HTTP minimal.
// Pekerjaan cetak dieksekusi berurutan lewat satu executor, supaya
// dua pesanan yang datang bersamaan tidak saling menulis ke USB.
class BridgeHttpServer(
    private val context: Context,
    private val store: BridgeStore,
    private val printer: UsbPrinter,
) {
    private var serverSocket: ServerSocket? = null
    private var acceptThread: Thread? = null
    private val printExecutor: ExecutorService = Executors.newSingleThreadExecutor()
    @Volatile private var running = false

    fun start() {
        if (running) return
        val socket = ServerSocket(store.port, 10, InetAddress.getByName("127.0.0.1"))
        serverSocket = socket
        running = true
        BridgeLog.add("Bridge jalan di 127.0.0.1:${store.port} (peran ${store.role})")
        acceptThread = Thread({
            while (running) {
                try {
                    val client = socket.accept()
                    Thread({ handle(client) }, "bridge-conn").start()
                } catch (_: Exception) {
                    if (running) Thread.sleep(50)
                }
            }
        }, "bridge-accept")
        acceptThread?.isDaemon = true
        acceptThread?.start()
    }

    fun stop() {
        running = false
        try { serverSocket?.close() } catch (_: Exception) { }
        printExecutor.shutdownNow()
        BridgeLog.add("Bridge berhenti")
    }

    fun isRunning(): Boolean = running

    // Hanya halaman Salira sendiri yang boleh memerintah bridge:
    // Origin produksi + localhost/127.0.0.1 untuk tes lokal, DAN
    // header khusus X-Salira-Bridge (memicu preflight, jadi situs
    // lain tidak bisa mengirimnya diam-diam). Tanpa Origin hanya
    // aplikasi bridge sendiri (tes cetak) dengan header yang sama.
    // Batasnya: aplikasi lokal non-browser di tablet bisa meniru
    // header ini; ini menutup situs web, bukan app lokal jahat.
    private fun allowedOrigin(origin: String?): Boolean {
        if (origin.isNullOrBlank()) return true
        if (origin == "https://salirajapan.my.id") return true
        return Regex("^https?://(localhost|127\\.0\\.0\\.1)(:\\d+)?$").matches(origin)
    }

    private fun corsHeaders(origin: String?): LinkedHashMap<String, String> {
        val headers = linkedMapOf(
            "Access-Control-Allow-Methods" to "GET, POST, OPTIONS",
            "Access-Control-Allow-Headers" to "Content-Type, X-Salira-Bridge",
            "Access-Control-Max-Age" to "86400",
            "Access-Control-Allow-Private-Network" to "true",
            "Vary" to "Origin",
        )
        if (!origin.isNullOrBlank() && allowedOrigin(origin)) {
            headers["Access-Control-Allow-Origin"] = origin
        }
        return headers
    }

    private fun respond(out: OutputStream, status: Int, reason: String, json: String?, origin: String? = null) {
        val body = (json ?: "").toByteArray(StandardCharsets.UTF_8)
        val head = StringBuilder()
        head.append("HTTP/1.1 $status $reason\r\n")
        for ((k, v) in corsHeaders(origin)) head.append("$k: $v\r\n")
        head.append("Content-Type: application/json; charset=utf-8\r\n")
        head.append("Content-Length: ${body.size}\r\n")
        head.append("Connection: close\r\n\r\n")
        out.write(head.toString().toByteArray(StandardCharsets.US_ASCII))
        out.write(body)
        out.flush()
    }

    private fun statusJson(): String {
        val device = try { printer.findDevice(store) } catch (_: Exception) { null }
        return JSONObject()
            .put("ok", true)
            .put("role", store.role)
            .put("printer_connected", device != null && printer.hasPermission(device))
            .put("printer_name", device?.let { deviceName(it) } ?: JSONObject.NULL)
            .put("version", BuildConfig.VERSION_NAME)
            .put("last_job_id", store.lastJobId ?: JSONObject.NULL)
            .put("last_error", store.lastError ?: JSONObject.NULL)
            .toString()
    }

    private fun handle(client: Socket) {
        try {
            client.soTimeout = 10_000
            val input = client.getInputStream()
            // Baca header mentah byte-per-byte sampai \r\n\r\n dari
            // stream yang SAMA dengan body, supaya tidak ada byte body
            // yang tertelan buffer pembaca header.
            val headerBytes = mutableListOf<Byte>()
            val window = ArrayDeque<Byte>()
            while (true) {
                val b = input.read()
                if (b < 0) return
                headerBytes.add(b.toByte())
                window.addLast(b.toByte())
                if (window.size > 4) window.removeFirst()
                if (window.size == 4 &&
                    window[0] == '\r'.code.toByte() && window[1] == '\n'.code.toByte() &&
                    window[2] == '\r'.code.toByte() && window[3] == '\n'.code.toByte()
                ) break
                if (headerBytes.size > 8192) return
            }
            val headerText = String(headerBytes.toByteArray(), StandardCharsets.ISO_8859_1)
            val headerLines = headerText.split("\r\n")
            val requestLine = headerLines.firstOrNull() ?: return
            val parts = requestLine.split(" ")
            if (parts.size < 2) return
            val method = parts[0].uppercase()
            val path = parts[1].substringBefore("?")
            var contentLength = 0
            val reqHeaders = mutableMapOf<String, String>()
            for (line in headerLines.drop(1)) {
                val idx = line.indexOf(':')
                if (idx > 0) {
                    val name = line.substring(0, idx).trim().lowercase()
                    val value = line.substring(idx + 1).trim()
                    reqHeaders[name] = value
                    if (name == "content-length") contentLength = value.toIntOrNull() ?: 0
                }
            }
            val origin = reqHeaders["origin"]
            val out = client.getOutputStream()
            if (!allowedOrigin(origin)) {
                respond(out, 403, "Forbidden",
                    JSONObject().put("error", "origin_not_allowed").toString(), origin)
                return
            }
            if (method == "OPTIONS") {
                respond(out, 204, "No Content", "", origin)
                return
            }
            if (reqHeaders["x-salira-bridge"] != "1") {
                respond(out, 403, "Forbidden",
                    JSONObject().put("error", "bridge_header_required").toString(), origin)
                return
            }
            if (method == "GET" && path == "/status") {
                respond(out, 200, "OK", statusJson(), origin)
                return
            }
            if (method == "POST" && path == "/print") {
                val bodyBytes = ByteArray(contentLength.coerceAtLeast(0).coerceAtMost(1_000_000))
                var read = 0
                while (read < bodyBytes.size) {
                    val n = input.read(bodyBytes, read, bodyBytes.size - read)
                    if (n < 0) break
                    read += n
                }
                val body = String(bodyBytes, 0, read, StandardCharsets.UTF_8)
                val (status, reason, json) = handlePrint(body)
                respond(out, status, reason, json, origin)
                return
            }
            respond(out, 404, "Not Found", JSONObject().put("error", "not_found").toString(), origin)
        } catch (e: Exception) {
            BridgeLog.add("Koneksi gagal: ${e.message}")
            try {
                respond(client.getOutputStream(), 500, "Internal Server Error",
                    JSONObject().put("error", "server_error").put("detail", e.message ?: "").toString())
            } catch (_: Exception) { }
        } finally {
            try { client.close() } catch (_: Exception) { }
        }
    }

    // Mengembalikan Triple(status, reason, json) untuk dipakai respond().
    private fun handlePrint(body: String): Triple<Int, String, String> {
        val payload = PrintPayload.parse(body)
        if (payload == null || payload.jobId.isBlank() || payload.billCode.isBlank()) {
            return Triple(400, "Bad Request",
                JSONObject().put("error", "invalid_payload")
                    .put("detail", "job_id/kind/bill_code wajib dan body harus JSON valid.").toString())
        }
        if (payload.kind == "ticket" && payload.suppressTicket) {
            return Triple(200, "OK",
                JSONObject().put("status", "suppressed").put("printed", false)
                    .put("job_id", payload.jobId).toString())
        }
        if (payload.kind != "receipt" && payload.kind != "ticket") {
            return Triple(400, "Bad Request",
                JSONObject().put("error", "invalid_payload").put("detail", "kind harus receipt atau ticket.").toString())
        }
        // Aturan peran: struk hanya peran kasir. Tiket boleh peran
        // dapur maupun kasir, karena mode satu printer mencetak tiket
        // pesanan di printer kasir (keputusan pemilik 2026-12-16).
        // expected_role dari frontend harus cocok dengan peran bridge.
        val roleAllowed = if (payload.kind == "receipt") {
            store.role == BridgeStore.ROLE_KASIR
        } else {
            store.role == BridgeStore.ROLE_DAPUR || store.role == BridgeStore.ROLE_KASIR
        }
        if (!roleAllowed || payload.expectedRole != store.role) {
            return Triple(409, "Conflict",
                JSONObject().put("error", "role_mismatch")
                    .put("expected_role", payload.expectedRole)
                    .put("role", store.role).toString())
        }
        if (store.isCompleted(payload.jobId)) {
            return Triple(200, "OK",
                JSONObject().put("status", "duplicate").put("printed", false)
                    .put("job_id", payload.jobId).toString())
        }
        val future = printExecutor.submit<Unit> {
            val device = printer.findDevice(store)
                ?: throw UsbPrinter.UsbError.NoDevice("Printer USB tidak ditemukan.")
            // Tendang laci hanya boleh dari struk kasir; render sudah
            // menjaga ulang, tapi putuskan di sini supaya payload tiket
            // tidak pernah membawa perintah laci ke printer.
            val effective = if (payload.kind == "ticket") payload.copy(kickDrawer = false) else payload
            val bytes = EscPos.render(effective)
            printer.write(device, bytes)
        }
        return try {
            future.get(30, TimeUnit.SECONDS)
            store.markCompleted(payload.jobId)
            BridgeLog.add("Tercetak: ${payload.jobId} (${payload.kind})")
            Triple(200, "OK",
                JSONObject().put("status", "printed").put("job_id", payload.jobId).toString())
        } catch (e: Exception) {
            val cause = (e.cause ?: e)
            val (code, detail) = when (cause) {
                is UsbPrinter.UsbError.NoDevice ->
                    "printer_not_connected" to (cause.message ?: "")
                is UsbPrinter.UsbError.PermissionDenied ->
                    "printer_not_connected" to (cause.message ?: "")
                else -> "printer_error" to (cause.message ?: e.message ?: "")
            }
            store.recordError(payload.jobId, "$code: $detail")
            BridgeLog.add("Gagal cetak ${payload.jobId}: $code $detail")
            Triple(503, "Service Unavailable",
                JSONObject().put("error", code).put("detail", detail).toString())
        }
    }

    companion object {
        fun deviceName(device: android.hardware.usb.UsbDevice): String {
            val name = device.productName ?: device.deviceName
            return "$name (${device.vendorId}/${device.productId})"
        }
    }
}
