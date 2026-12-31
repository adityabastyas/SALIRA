package id.salira.bridge

import org.json.JSONObject

// Penyimpanan kecil bridge: peran, port, perangkat USB yang dipilih,
// dan 200 job_id terakhir yang selesai dicetak (idempotensi).
// Semuanya di SharedPreferences supaya bertahan setelah restart.
class BridgeStore(context: android.content.Context) {
    private val prefs = context.getSharedPreferences("salira_bridge", android.content.Context.MODE_PRIVATE)

    var role: String
        get() = prefs.getString(KEY_ROLE, ROLE_KASIR) ?: ROLE_KASIR
        set(value) { prefs.edit().putString(KEY_ROLE, value).apply() }

    var port: Int
        get() = prefs.getInt(KEY_PORT, DEFAULT_PORT).takeIf { it in 1024..65535 } ?: DEFAULT_PORT
        set(value) { prefs.edit().putInt(KEY_PORT, value).apply() }

    var vendorId: Int
        get() = prefs.getInt(KEY_VENDOR, -1)
        set(value) { prefs.edit().putInt(KEY_VENDOR, value).apply() }

    var productId: Int
        get() = prefs.getInt(KEY_PRODUCT, -1)
        set(value) { prefs.edit().putInt(KEY_PRODUCT, value).apply() }

    var lastJobId: String?
        get() = prefs.getString(KEY_LAST_JOB, null)
        set(value) { prefs.edit().putString(KEY_LAST_JOB, value).apply() }

    var lastError: String?
        get() = prefs.getString(KEY_LAST_ERROR, null)
        set(value) { prefs.edit().putString(KEY_LAST_ERROR, value).apply() }

    fun isCompleted(jobId: String): Boolean =
        prefs.getStringSet(KEY_JOBS, emptySet())?.contains(jobId) == true

    fun markCompleted(jobId: String) {
        val jobs = LinkedHashSet(prefs.getStringSet(KEY_JOBS, emptySet()) ?: emptySet())
        jobs.add(jobId)
        while (jobs.size > MAX_JOBS) jobs.remove(jobs.first())
        prefs.edit().putStringSet(KEY_JOBS, jobs).apply()
        lastJobId = jobId
        lastError = null
    }

    fun recordError(jobId: String?, message: String) {
        if (jobId != null) lastJobId = jobId
        lastError = message
    }

    companion object {
        const val ROLE_KASIR = "kasir"
        const val ROLE_DAPUR = "dapur"
        const val DEFAULT_PORT = 8765
        const val MAX_JOBS = 200
        private const val KEY_ROLE = "role"
        private const val KEY_PORT = "port"
        private const val KEY_VENDOR = "vendor_id"
        private const val KEY_PRODUCT = "product_id"
        private const val KEY_LAST_JOB = "last_job_id"
        private const val KEY_LAST_ERROR = "last_error"
        private const val KEY_JOBS = "completed_jobs"
    }
}

// Log ringkas di memori untuk layar APK (bukan log sistem).
object BridgeLog {
    private val lines = ArrayDeque<String>()
    @Synchronized fun add(line: String) {
        lines.addLast(line)
        while (lines.size > 20) lines.removeFirst()
    }
    @Synchronized fun snapshot(): List<String> = lines.toList()
}

// Payload POST /print, sesuai bridge-android/PROTOCOL.md.
data class PrintItem(
    val qty: Int,
    val name: String,
    val variants: List<String>,
    val note: String,
    val subtotal: Int,
    val formattedSubtotal: String,
    val formattedUnit: String = "",
    val taxRateType: String = "standard",
)

data class TaxGroupLine(
    val rateType: String,
    val percent: Int,
    val subtotal: Int,
    val taxAmount: Int,
    val formattedSubtotal: String,
    val formattedTaxAmount: String,
    val taxIncluded: Boolean? = null,
)

data class FormattedAmounts(
    val subtotal: String,
    val taxAmount: String,
    val total: String,
    val amountPaid: String,
    val change: String,
)

data class PrintPayload(
    val jobId: String,
    val kind: String,
    val expectedRole: String,
    val force: Boolean,
    val manual: Boolean,
    val tableNumber: Int,
    val billCode: String,
    val items: List<PrintItem>,
    val subtotal: Int,
    val taxLabel: String,
    val taxPercent: Int,
    val taxEnabled: Boolean,
    val taxIncluded: Boolean = false,
    val taxAmount: Int,
    val total: Int,
    val amountPaid: Int,
    val change: Int,
    val paymentTimeLabel: String,
    val printedAtLabel: String,
    val note: String,
    val kickDrawer: Boolean,
    val cut: Boolean,
    val formattedAmounts: FormattedAmounts,
    val restaurantPhone: String = "",
    val restaurantAddress: String = "",
    val companyName: String = "",
    val taxBreakdown: List<TaxGroupLine> = emptyList(),
    val testMode: Boolean = false,
    val suppressTicket: Boolean = false,
) {
    companion object {
        // Parser JSON minimal berbasis JSONObject bawaan Android
        // (tidak ada dependensi eksternal). Field yang hilang memakai
        // default yang aman; job_id/kind/bill_code yang kosong ditolak
        // oleh pemanggil sebagai invalid_payload.
        fun parse(body: String): PrintPayload? {
            return try {
                val root = JSONObject(body)
                val itemsJson = root.optJSONArray("items")
                val items = mutableListOf<PrintItem>()
                if (itemsJson != null) {
                    for (i in 0 until itemsJson.length()) {
                        val it = itemsJson.optJSONObject(i) ?: continue
                        val variants = mutableListOf<String>()
                        val vJson = it.optJSONArray("variants")
                        if (vJson != null) {
                            for (j in 0 until vJson.length()) variants.add(vJson.optString(j))
                        }
                        items.add(
                            PrintItem(
                                qty = it.optInt("qty", 0),
                                name = it.optString("name", ""),
                                variants = variants,
                                note = it.optString("note", ""),
                                subtotal = it.optInt("subtotal", 0),
                                formattedSubtotal = it.optString("formatted_subtotal", ""),
                                formattedUnit = it.optString("formatted_unit", ""),
                                taxRateType = it.optString("tax_rate_type", "standard"),
                            )
                        )
                    }
                }
                val fa = root.optJSONObject("formatted_amounts")
                val breakdown = mutableListOf<TaxGroupLine>()
                val bJson = root.optJSONArray("tax_breakdown")
                if (bJson != null) {
                    for (i in 0 until bJson.length()) {
                        val g = bJson.optJSONObject(i) ?: continue
                        breakdown.add(TaxGroupLine(
                            rateType = g.optString("rate_type", "standard"),
                            percent = g.optInt("percent", 0),
                            subtotal = g.optInt("subtotal", 0),
                            taxAmount = g.optInt("tax_amount", 0),
                            formattedSubtotal = g.optString("formatted_subtotal", ""),
                            formattedTaxAmount = g.optString("formatted_tax_amount", ""),
                            taxIncluded = if (g.has("tax_included")) g.optBoolean("tax_included") else null,
                        ))
                    }
                }
                PrintPayload(
                    jobId = root.optString("job_id", ""),
                    kind = root.optString("kind", ""),
                    expectedRole = root.optString("expected_role", ""),
                    force = root.optBoolean("force", false),
                    manual = root.optBoolean("manual", false),
                    tableNumber = root.optInt("table_number", 0),
                    billCode = root.optString("bill_code", ""),
                    items = items,
                    subtotal = root.optInt("subtotal", 0),
                    taxLabel = root.optString("tax_label", "Tax"),
                    taxPercent = root.optInt("tax_percent", 0),
                    taxEnabled = root.optBoolean("tax_enabled", false),
                    taxIncluded = root.optBoolean("tax_included", false),
                    taxAmount = root.optInt("tax_amount", 0),
                    total = root.optInt("total", 0),
                    amountPaid = root.optInt("amount_paid", 0),
                    change = root.optInt("change", 0),
                    paymentTimeLabel = root.optString("payment_time_label", ""),
                    printedAtLabel = root.optString("printed_at_label", ""),
                    note = root.optString("note", ""),
                    kickDrawer = root.optBoolean("kick_drawer", false),
                    cut = root.optBoolean("cut", true),
                    formattedAmounts = FormattedAmounts(
                        subtotal = fa?.optString("subtotal", "") ?: "",
                        taxAmount = fa?.optString("tax_amount", "") ?: "",
                        total = fa?.optString("total", "") ?: "",
                        amountPaid = fa?.optString("amount_paid", "") ?: "",
                        change = fa?.optString("change", "") ?: "",
                    ),
                    restaurantPhone = root.optString("restaurant_phone", ""),
                    restaurantAddress = root.optString("restaurant_address", ""),
                    companyName = root.optString("company_name", ""),
                    taxBreakdown = breakdown,
                    testMode = root.optBoolean("test_mode", false),
                    suppressTicket = root.optBoolean("suppress_ticket", false) || root.optInt("suppress_ticket", 0) != 0,
                )
            } catch (_: Exception) {
                null
            }
        }
    }
}
