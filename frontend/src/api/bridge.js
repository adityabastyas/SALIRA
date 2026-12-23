// Klien bridge ESC/POS Salira.
//
// Bridge adalah program kecil (APK Android "Salira Bridge") yang jalan
// di perangkat yang sama dengan printer thermal, mendengarkan HTTP di
// alamat lokal (default http://127.0.0.1:8765), dan menerjemahkan
// perintah cetak JSON menjadi perintah ESC/POS mentah lewat USB.
// Lihat ~/workspace/salira/bridge-android/PROTOCOL.md untuk skema
// lengkapnya.
//
// Kalau bridge tidak terjangkau (belum dipasang, belum jalan, printer
// tidak terhubung, atau browser memblokir panggilan ke alamat lokal),
// pemanggil HARUS jatuh kembali ke cetak browser Batch D dan tidak
// boleh memblokir pemesanan/pembayaran. Fungsi-fungsi di sini tidak
// pernah melempar: kegagalan selalu dikembalikan sebagai objek
// {ok:false, error}.

export const BRIDGE_DEFAULT_URL = 'http://127.0.0.1:8765'

const BRIDGE_URL_KEY = 'salira_bridge_url'

export function getBridgeUrl() {
  try {
    const stored = localStorage.getItem(BRIDGE_URL_KEY)
    if (stored && stored.trim()) return stored.trim().replace(/\/+$/, '')
  } catch {
    // localStorage tidak tersedia: pakai default.
  }
  return BRIDGE_DEFAULT_URL
}

export function setBridgeUrl(url) {
  try {
    if (url && url.trim()) localStorage.setItem(BRIDGE_URL_KEY, url.trim())
    else localStorage.removeItem(BRIDGE_URL_KEY)
  } catch {
    // Abaikan: URL default tetap dipakai.
  }
}

async function fetchWithTimeout(url, options, timeoutMs) {
  const controller = new AbortController()
  const timer = window.setTimeout(() => controller.abort(), timeoutMs)
  try {
    return await fetch(url, { ...options, signal: controller.signal })
  } finally {
    window.clearTimeout(timer)
  }
}

// GET /status di bridge. Timeout sengaja pendek (1200ms) supaya
// indikator status tidak membuat halaman terasa lambat.
export async function getBridgeStatus() {
  const base = getBridgeUrl()
  try {
    const response = await fetchWithTimeout(`${base}/status`, { method: 'GET', headers: { 'X-Salira-Bridge': '1' } }, 1200)
    const data = await response.json().catch(() => null)
    if (!response.ok) {
      return {
        reachable: true,
        ok: false,
        printer_connected: false,
        role: data?.role ?? null,
        version: data?.version ?? null,
        error: data?.error || `Bridge menjawab HTTP ${response.status}`,
      }
    }
    return {
      reachable: true,
      ok: true,
      printer_connected: Boolean(data?.printer_connected),
      printer_name: data?.printer_name ?? null,
      role: data?.role ?? null,
      version: data?.version ?? null,
      last_job_id: data?.last_job_id ?? null,
      last_error: data?.last_error ?? null,
      error: null,
    }
  } catch (err) {
    return {
      reachable: false,
      ok: false,
      printer_connected: false,
      role: null,
      version: null,
      error: err?.name === 'AbortError' ? 'timeout' : String(err?.message || err),
    }
  }
}

// POST /print di bridge. Mengembalikan {ok:true, data} kalau bridge
// menjawab 2xx (termasuk jawaban duplicate untuk job_id yang sama),
// atau {ok:false, error, status} untuk semua kegagalan lain, termasuk
// role_mismatch (409) dan printer_error (503). Pemanggil memutuskan
// fallback ke cetak browser dari nilai ok ini.
export async function sendPrintJob(payload) {
  const base = getBridgeUrl()
  try {
    const response = await fetchWithTimeout(
      `${base}/print`,
      {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', 'X-Salira-Bridge': '1' },
        body: JSON.stringify(payload),
      },
      3000,
    )
    const data = await response.json().catch(() => null)
    if (!response.ok) {
      return {
        ok: false,
        status: response.status,
        error: data?.error || `Bridge menjawab HTTP ${response.status}`,
        data,
      }
    }
    return { ok: true, status: response.status, data }
  } catch (err) {
    return {
      ok: false,
      status: 0,
      error: err?.name === 'AbortError' ? 'timeout' : String(err?.message || err),
      data: null,
    }
  }
}
