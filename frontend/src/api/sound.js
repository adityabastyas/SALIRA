// Bunyi pesanan baru untuk layar dapur dan kasir, tanpa file suara,
// dibuat dari Web Audio API saat pertama kali dibutuhkan. Dapur dan
// kasir sengaja beda bunyi supaya staf tahu layar mana yang dipanggil:
// dapur = pola tegas 5 detik (tiga rangkaian bip naik), kasir =
// pin-pon lembut dua nada. Pola dapur yang panjang supaya terdengar
// di dapur yang ramai; pengulangan pengingatnya diatur KitchenPage
// (maksimal 4 kali, jeda 15 detik, selama masih ada pesanan baru).
//
// Browser hanya mengizinkan suara setelah ada interaksi pengguna
// (klik/tombol), jadi unlockSound() dipanggil dari aksi login dan dari
// tombol bisu. Kalau suara belum dibuka (mis. pesanan datang sebelum
// ada klik apa pun), bip pertama dilewati diam-diam dan percobaan
// berikutnya yang akan berbunyi, begitu konteks audio sudah jalan.
// Tombol bisu disimpan per layar di localStorage, bukan di backend.
let audioCtx = null

export function unlockSound() {
  try {
    if (!audioCtx) {
      const AudioCtx = window.AudioContext || window.webkitAudioContext
      if (!AudioCtx) return
      audioCtx = new AudioCtx()
    }
    if (audioCtx.state === 'suspended') void audioCtx.resume()
  } catch {
    // Browser tanpa Web Audio: halaman tetap jalan tanpa bunyi.
  }
}

function beep(atSeconds, durationSeconds = 0.16, frequency = 880, volume = 0.25) {
  const ctx = audioCtx
  if (!ctx) return
  const osc = ctx.createOscillator()
  const gain = ctx.createGain()
  osc.type = 'sine'
  osc.frequency.value = frequency
  gain.gain.setValueAtTime(0.0001, ctx.currentTime + atSeconds)
  gain.gain.exponentialRampToValueAtTime(volume, ctx.currentTime + atSeconds + 0.02)
  gain.gain.exponentialRampToValueAtTime(0.0001, ctx.currentTime + atSeconds + durationSeconds)
  osc.connect(gain)
  gain.connect(ctx.destination)
  osc.start(ctx.currentTime + atSeconds)
  osc.stop(ctx.currentTime + atSeconds + durationSeconds + 0.05)
}

// Lama pola bunyi dapur; KitchenPage memakai ini supaya bunyi
// pengingat/batch baru tidak tumpang tindih dengan yang sedang jalan.
export const KITCHEN_SOUND_MS = 5000

// Dipanggil sekali per batch pesanan baru yang terdeteksi (deduplikasi
// dilakukan di halaman yang memanggil). kind: 'dapur' | 'kasir'.
// Mengembalikan true hanya kalau bunyi benar-benar mulai; false bila
// bisu atau konteks audio belum dibuka browser, supaya pemanggil
// tidak menghitungnya sebagai bunyi yang sudah terdengar.
export function playOrderSound(muted, kind = 'kasir') {
  if (muted) return false
  try {
    unlockSound()
    if (!audioCtx || audioCtx.state !== 'running') return false
    if (kind === 'dapur') {
      // Tiga rangkaian "bip-bip-biiip" naik dalam 5 detik:
      // 0,0-1,2 dtk, 1,7-2,9 dtk, 3,4-4,9 dtk.
      for (const start of [0, 1.7, 3.4]) {
        beep(start, 0.16, 988, 0.32)
        beep(start + 0.24, 0.16, 988, 0.32)
        beep(start + 0.48, 0.34, 1319, 0.32)
      }
      // Nada penutup pendek tepat sebelum 5 detik.
      beep(4.55, 0.4, 1568, 0.3)
    } else {
      beep(0, 0.28, 659, 0.22)
      beep(0.32, 0.42, 523, 0.22)
    }
    return true
  } catch {
    // Gagal bunyi tidak boleh merusak halaman.
    return false
  }
}
