package handlers

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"
)

// nowStr mengembalikan waktu sekarang dalam format RFC3339 (UTC).
func nowStr() string {
	return time.Now().UTC().Format(time.RFC3339)
}

func jsonMarshal(v any) ([]byte, error) { return json.Marshal(v) }

func jsonUnmarshal(data []byte, v any) error { return json.Unmarshal(data, v) }

func nullStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// Pesan penolakan transaksi tanpa kunci anti-dobel: halaman lama
// (tab belum refresh sesudah update) tidak mengirim kunci, dan
// transaksi seperti itu tidak boleh tercatat karena bisa dobel.
const idemKeyRequiredMsg = "halaman ini versi lama, refresh halaman dulu lalu ulangi transaksi"

// isUniqueErr mengenali bentrok indeks unik SQLite (mis. dua request
// bersamaan dengan kunci anti-dobel yang sama).
func isUniqueErr(err error) bool {
	return err != nil && strings.Contains(err.Error(), "UNIQUE")
}

// payloadHash: sidik jari isi transaksi untuk mengikat kunci
// anti-dobel ke payload-nya. Kunci sama + hash beda = 409.
func payloadHash(v any) string {
	b, _ := json.Marshal(v)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

const idemPayloadMismatchMsg = "kunci anti-dobel sudah dipakai transaksi lain, refresh halaman lalu ulangi transaksi baru"
