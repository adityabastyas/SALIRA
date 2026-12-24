package id.salira.bridge

import android.app.Activity
import android.app.AlertDialog
import android.content.Intent
import android.net.Uri
import android.os.Build
import android.os.Bundle
import android.os.PowerManager
import android.provider.Settings
import android.view.ViewGroup
import android.widget.Button
import android.widget.EditText
import android.widget.LinearLayout
import android.widget.RadioButton
import android.widget.RadioGroup
import android.widget.ScrollView
import android.widget.TextView
import android.widget.Toast
import java.io.OutputStreamWriter
import java.net.HttpURLConnection
import java.net.URL
import org.json.JSONArray
import org.json.JSONObject

// Satu-satunya layar APK. Semua teks berbahasa Indonesia.
// Layar ini HANYA untuk pengaturan & pemeriksaan bridge; kasir tetap
// bekerja dari browser Salira. Status bridge dibaca lewat HTTP lokal
// yang sama dengan yang dipakai frontend web, supaya jalur yang
// diuji di sini adalah jalur yang dipakai kasir.
class MainActivity : Activity() {

    private lateinit var store: BridgeStore
    private lateinit var printer: UsbPrinter
    private lateinit var statusText: TextView
    private lateinit var printerText: TextView
    private lateinit var logText: TextView
    private lateinit var portInput: EditText

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        store = BridgeStore(this)
        printer = UsbPrinter(this)

        val root = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            setPadding(dp(16), dp(16), dp(16), dp(16))
        }
        val scroll = ScrollView(this).apply { addView(root) }
        setContentView(scroll)

        root.addView(titleView("Salira Bridge"))
        root.addView(mutedView("Versi ${BuildConfig.VERSION_NAME} · Bridge cetak ESC/POS untuk Salira. Aplikasi ini tidak menampilkan pesanan; kasir tetap memakai browser."))
        root.addView(sectionView("Peran perangkat ini"))
        val roleGroup = RadioGroup(this).apply { orientation = RadioGroup.HORIZONTAL }
        val kasirButton = RadioButton(this).apply { text = "Kasir"; id = 1 }
        val dapurButton = RadioButton(this).apply { text = "Dapur"; id = 2 }
        roleGroup.addView(kasirButton)
        roleGroup.addView(dapurButton)
        if (store.role == BridgeStore.ROLE_DAPUR) dapurButton.isChecked = true else kasirButton.isChecked = true
        roleGroup.setOnCheckedChangeListener { _, checkedId ->
            store.role = if (checkedId == 2) BridgeStore.ROLE_DAPUR else BridgeStore.ROLE_KASIR
            restartBridge()
            toast("Peran diubah: ${store.role}. Bridge dihidupkan ulang.")
            refreshAll()
        }
        root.addView(roleGroup)
        root.addView(mutedView("Kasir: mencetak struk + membuka laci. Dapur: mencetak tiket saja, tanpa laci. Satu perangkat, satu peran."))

        root.addView(sectionView("Port bridge (alamat lokal)"))
        portInput = EditText(this).apply {
            setText(store.port.toString())
            inputType = android.text.InputType.TYPE_CLASS_NUMBER
            hint = "8765"
        }
        root.addView(portInput)
        root.addView(button("Simpan port & hidupkan ulang bridge") {
            val port = portInput.text.toString().toIntOrNull()
            if (port == null || port !in 1024..65535) {
                toast("Port harus angka 1024–65535.")
                return@button
            }
            store.port = port
            restartBridge()
            toast("Port disimpan: $port.")
            refreshAll()
        })
        root.addView(mutedView("Alamat bridge: http://127.0.0.1:<port>. Jangan diubah kecuali bentrok dengan aplikasi lain di tablet ini."))

        root.addView(sectionView("Printer USB"))
        printerText = mutedView("Memeriksa printer…")
        root.addView(printerText)
        root.addView(button("Cari printer") { pickPrinter() })
        root.addView(button("Tes cetak") { testPrint() })
        root.addView(mutedView("Printer HS-KH80UL tersambung lewat hub USB. Kalau tidak ditemukan, periksa kabel/hub, lalu tekan Cari printer lagi. Izin USB akan diminta lewat popup sistem."))

        root.addView(sectionView("Status bridge"))
        statusText = mutedView("Memeriksa…")
        root.addView(statusText)
        root.addView(button("Muat ulang status") { refreshAll() })
        root.addView(button("Mulai bridge") { BridgeService.start(this); toast("Bridge dimulai."); refreshAll() })
        root.addView(button("Hentikan bridge") { BridgeService.stop(this); toast("Bridge dihentikan."); refreshAll() })
        root.addView(button("Buka pengaturan baterai") { openBatterySettings() })
        root.addView(mutedView("Bridge harus dikecualikan dari penghemat baterai dan diizinkan jalan otomatis saat tablet menyala, supaya tidak mati diam-diam."))

        root.addView(sectionView("Pekerjaan terakhir"))
        logText = mutedView("Belum ada.")
        root.addView(logText)

        refreshAll()
    }

    override fun onResume() {
        super.onResume()
        refreshAll()
    }

    private fun dp(value: Int): Int = (value * resources.displayMetrics.density).toInt()

    private fun titleView(text: String) = TextView(this).apply {
        this.text = text
        textSize = 24f
        setTypeface(null, android.graphics.Typeface.BOLD)
    }

    private fun sectionView(text: String) = TextView(this).apply {
        this.text = text
        textSize = 17f
        setTypeface(null, android.graphics.Typeface.BOLD)
        setPadding(0, dp(16), 0, dp(4))
    }

    private fun mutedView(text: String) = TextView(this).apply {
        this.text = text
        textSize = 14f
    }

    private fun button(label: String, onClick: () -> Unit) = Button(this).apply {
        text = label
        layoutParams = ViewGroup.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT)
        setOnClickListener { onClick() }
    }

    private fun toast(message: String) =
        Toast.makeText(this, message, Toast.LENGTH_SHORT).show()

    private fun restartBridge() {
        try { BridgeService.stop(this) } catch (_: Exception) { }
        BridgeService.start(this)
    }

    private fun refreshAll() {
        refreshPrinterInfo()
        refreshStatus()
        refreshLog()
    }

    private fun refreshPrinterInfo() {
        val devices = try { printer.listDevices() } catch (_: Exception) { emptyList() }
        val selected = try { printer.findDevice(store) } catch (_: Exception) { null }
        val selectedText = if (selected != null) {
            "Terpilih: ${BridgeHttpServer.deviceName(selected)} · izin USB: " +
                if (printer.hasPermission(selected)) "sudah diberikan" else "belum diberikan"
        } else {
            "Belum ada perangkat yang dipilih."
        }
        printerText.text = "Perangkat USB ditemukan: ${devices.size}. $selectedText"
    }

    private fun refreshLog() {
        val lines = BridgeLog.snapshot()
        val tail = if (lines.isEmpty()) "Belum ada." else lines.joinToString("\n")
        logText.text = "Pekerjaan terakhir: ${store.lastJobId ?: "-"}\n" +
            "Error terakhir: ${store.lastError ?: "-"}\n\n$tail"
    }

    // Status dibaca lewat HTTP lokal yang sama dengan frontend web.
    private fun refreshStatus() {
        statusText.text = "Memeriksa…"
        Thread {
            val (ok, body) = httpGet("http://127.0.0.1:${store.port}/status", 1500)
            runOnUiThread {
                if (!ok) {
                    statusText.text = "Bridge tidak jalan / tidak terjangkau di port ${store.port}. " +
                        "Tekan \"Mulai bridge\". Kalau Salira dipakai, cetak akan jatuh ke cetak browser."
                } else {
                    try {
                        val json = JSONObject(body)
                        statusText.text = "Bridge jalan · peran ${json.optString("role")} · " +
                            "printer terhubung: ${if (json.optBoolean("printer_connected")) "ya" else "tidak"} · " +
                            "printer: ${json.optString("printer_name", "-")} · versi ${json.optString("version")}"
                    } catch (_: Exception) {
                        statusText.text = "Bridge menjawab, tapi jawabannya tidak bisa dibaca: $body"
                    }
                }
                refreshLog()
            }
        }.start()
    }

    private fun pickPrinter() {
        val devices = printer.listDevices()
        if (devices.isEmpty()) {
            toast("Tidak ada perangkat USB yang ditemukan. Periksa kabel dan hub.")
            return
        }
        val labels = devices.map { BridgeHttpServer.deviceName(it) }.toTypedArray()
        val checked = devices.indexOfFirst { it.vendorId == store.vendorId && it.productId == store.productId }
        AlertDialog.Builder(this)
            .setTitle("Pilih printer USB")
            .setSingleChoiceItems(labels, checked) { dialog, which ->
                val device = devices[which]
                store.vendorId = device.vendorId
                store.productId = device.productId
                dialog.dismiss()
                Thread {
                    val granted = try { printer.ensurePermission(device) } catch (_: Exception) { false }
                    runOnUiThread {
                        toast(if (granted) "Izin USB diberikan untuk printer terpilih." else "Izin USB belum diberikan. Coba lagi dan tekan Izinkan di popup sistem.")
                        refreshAll()
                    }
                }.start()
            }
            .setNegativeButton("Batal", null)
            .show()
    }

    // Tes cetak memakai payload yang sama dengan frontend, lewat
    // server lokal. Tes cetak TIDAK menendang laci (kick_drawer=false).
    private fun testPrint() {
        toast("Mengirim tes cetak…")
        Thread {
            val isReceipt = store.role == BridgeStore.ROLE_KASIR
            val payload = JSONObject().apply {
                put("job_id", "test-${System.currentTimeMillis()}")
                put("kind", if (isReceipt) "receipt" else "ticket")
                put("expected_role", store.role)
                put("force", true); put("test_mode", true)
                put("manual", true)
                put("table_number", 1)
                put("bill_code", "SLR-1-001")
                put("items", JSONArray().apply {
                    put(JSONObject().apply {
                        put("qty", 1); put("name", "Tes Cetak Salira")
                        put("variants", JSONArray()); put("note", "")
                        put("subtotal", 1000); put("formatted_subtotal", "¥1.000")
                    })
                })
                put("subtotal", 1000)
                put("tax_label", "Tax"); put("tax_percent", 10); put("tax_enabled", true); put("tax_amount", 100)
                put("total", 1100); put("amount_paid", 2000); put("change", 900)
                put("payment_time_label", "Tes cetak")
                put("printed_at_label", "Tes cetak")
                put("note", "TES CETAK - bukan struk sungguhan")
                put("kick_drawer", false); put("cut", true)
                put("formatted_amounts", JSONObject().apply {
                    put("subtotal", "¥1.000"); put("tax_amount", "¥100"); put("total", "¥1.100")
                    put("amount_paid", "¥2.000"); put("change", "¥900")
                })
            }
            val (code, body) = httpPost("http://127.0.0.1:${store.port}/print", payload.toString(), 5000)
            runOnUiThread {
                BridgeLog.add("Tes cetak: HTTP $code $body")
                toast("Tes cetak: HTTP $code. ${if (code in 200..299) "Periksa printer." else "Lihat status/error di layar."}")
                refreshAll()
            }
        }.start()
    }

    private fun openBatterySettings() {
        try {
            val pm = getSystemService(POWER_SERVICE) as PowerManager
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.M && !pm.isIgnoringBatteryOptimizations(packageName)) {
                startActivity(Intent(Settings.ACTION_REQUEST_IGNORE_BATTERY_OPTIMIZATIONS).apply {
                    data = Uri.parse("package:$packageName")
                })
                return
            }
            toast("Aplikasi ini sudah dikecualikan dari penghemat baterai.")
        } catch (_: Exception) {
            try {
                startActivity(Intent(Settings.ACTION_IGNORE_BATTERY_OPTIMIZATION_SETTINGS))
            } catch (_: Exception) {
                toast("Tidak bisa membuka pengaturan baterai. Buka Pengaturan tablet secara manual.")
            }
        }
    }

    private fun httpGet(url: String, timeoutMs: Int): Pair<Boolean, String> {
        return try {
            val conn = (URL(url).openConnection() as HttpURLConnection).apply {
                requestMethod = "GET"
                setRequestProperty("X-Salira-Bridge", "1")
                connectTimeout = timeoutMs
                readTimeout = timeoutMs
            }
            val code = conn.responseCode
            val body = (if (code in 200..299) conn.inputStream else conn.errorStream)
                ?.bufferedReader()?.readText() ?: ""
            conn.disconnect()
            (code in 200..299) to body
        } catch (e: Exception) {
            false to (e.message ?: "")
        }
    }

    private fun httpPost(url: String, body: String, timeoutMs: Int): Pair<Int, String> {
        return try {
            val conn = (URL(url).openConnection() as HttpURLConnection).apply {
                requestMethod = "POST"
                doOutput = true
                setRequestProperty("Content-Type", "application/json")
                setRequestProperty("X-Salira-Bridge", "1")
                connectTimeout = timeoutMs
                readTimeout = timeoutMs
            }
            OutputStreamWriter(conn.outputStream, Charsets.UTF_8).use { it.write(body) }
            val code = conn.responseCode
            val resp = (if (code in 200..299) conn.inputStream else conn.errorStream)
                ?.bufferedReader()?.readText() ?: ""
            conn.disconnect()
            code to resp
        } catch (e: Exception) {
            0 to (e.message ?: "")
        }
    }

}
