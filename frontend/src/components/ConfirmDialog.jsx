import { useEffect } from 'react'
import './ConfirmDialog.css'

// Popup konfirmasi buatan Salira, pengganti popup konfirmasi bawaan browser.
// Dipakai untuk semua konfirmasi penting: batalkan pesanan, bayar,
// nonaktifkan meja/menu/user. Pesan boleh beberapa baris (\n).
// banner opsional: teks besar mencolok di bawah judul (mis. "MEJA 7"
// di popup kirim pelanggan, supaya salah meja kelihatan sebelum kirim).
export default function ConfirmDialog({
  open,
  title,
  banner = '',
  message,
  confirmLabel = 'Ya, lanjutkan',
  cancelLabel = 'Batal',
  danger = false,
  busy = false,
  onConfirm,
  onCancel,
}) {
  useEffect(() => {
    if (!open) return
    function onKey(event) {
      if (event.key === 'Escape') onCancel()
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [open, onCancel])

  if (!open) return null

  return (
    <div className="confirm-overlay" onClick={onCancel}>
      <div
        className="confirm-dialog"
        role="dialog"
        aria-modal="true"
        aria-label={title}
        onClick={(event) => event.stopPropagation()}
      >
        <h2 className="confirm-title">{title}</h2>
        {banner && (
          <p className="confirm-banner" role="status">
            {banner}
          </p>
        )}
        <p className="confirm-message">{message}</p>
        <div className="confirm-actions">
          <button type="button" className="confirm-cancel" onClick={onCancel} disabled={busy} autoFocus>
            {cancelLabel}
          </button>
          <button
            type="button"
            className={danger ? 'confirm-ok confirm-ok--danger' : 'confirm-ok'}
            onClick={onConfirm}
            disabled={busy}
          >
            {busy ? 'Memproses…' : confirmLabel}
          </button>
        </div>
      </div>
    </div>
  )
}
