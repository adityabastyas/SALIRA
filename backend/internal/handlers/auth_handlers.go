package handlers

import (
	"database/sql"
	"net"
	"net/http"
	"strings"
	"time"

	"salira-backend/internal/auth"
)

// POST /api/auth/login — publik. Body: {username, password}.
// Mengembalikan token JWT + data user. Token dipakai di header:
// Authorization: Bearer <token>
func (s *Server) Login(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if body.Username == "" || body.Password == "" {
		writeError(w, http.StatusBadRequest, "username dan password wajib diisi")
		return
	}
	// Lockout: 5 gagal dalam 15 menit untuk akun+IP yang sama ->
	// tolak 15 menit sejak gagal terakhir, password benar pun ditolak
	// selama terkunci (supaya tidak jadi oracle tebak password).
	lockKey := strings.ToLower(strings.TrimSpace(body.Username)) + "|" + clientIP(r)
	if s.loginLocked(lockKey) {
		writeError(w, http.StatusTooManyRequests, "terlalu banyak percobaan login gagal, coba lagi 15 menit lagi")
		return
	}

	var user struct {
		ID           int64
		PasswordHash string
		Role         string
		IsActive     int
	}
	err := s.DB.QueryRow(
		"SELECT id, password_hash, role, is_active FROM users WHERE username = ?", body.Username,
	).Scan(&user.ID, &user.PasswordHash, &user.Role, &user.IsActive)
	if err == sql.ErrNoRows || !auth.CheckPassword(body.Password, user.PasswordHash) {
		s.recordLoginFailure(lockKey)
		// Pesan sengaja sama untuk username salah / password salah,
		// supaya tidak bocor username mana yang terdaftar.
		writeError(w, http.StatusUnauthorized, "username atau password salah")
		return
	}
	if user.IsActive == 0 {
		writeError(w, http.StatusUnauthorized, "akun sudah dinonaktifkan, hubungi admin")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "gagal membaca user")
		return
	}

	s.clearLoginFailures(lockKey)
	token, err := auth.GenerateToken(s.JWTSecret, user.ID, body.Username, user.Role)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "gagal membuat token")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"token": token,
		"user": map[string]any{
			"id": user.ID, "username": body.Username, "role": user.Role,
		},
	})
}

// GET /api/me — butuh login. Mengembalikan user dari token.
func (s *Server) Me(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	writeJSON(w, http.StatusOK, map[string]any{
		"id": u.ID, "username": u.Username, "role": u.Role,
	})
}

// POST /api/auth/refresh — butuh login. Sesi geser: token yang masih
// berlaku ditukar token baru 30 hari, jadi perangkat yang dipakai
// tiap hari tidak pernah diminta login lagi. Tidak aktif 30 hari
// berarti token habis dan wajib login ulang.
func (s *Server) Refresh(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	var isActive int
	err := s.DB.QueryRow("SELECT is_active FROM users WHERE id = ?", u.ID).Scan(&isActive)
	if err != nil || isActive == 0 {
		writeError(w, http.StatusUnauthorized, "akun sudah dinonaktifkan, hubungi admin")
		return
	}
	token, err := auth.GenerateToken(s.JWTSecret, u.ID, u.Username, u.Role)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "gagal membuat token")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"token": token,
		"user":  map[string]any{"id": u.ID, "username": u.Username, "role": u.Role},
	})
}

// clientIP: IP klien; di belakang Caddy, X-Forwarded-For pertama.
func clientIP(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		return strings.TrimSpace(strings.Split(xff, ",")[0])
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func (s *Server) loginLocked(key string) bool {
	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	if s.loginFailures == nil {
		return false
	}
	cutoff := time.Now().Add(-15 * time.Minute)
	kept := s.loginFailures[key][:0]
	for _, at := range s.loginFailures[key] {
		if at.After(cutoff) {
			kept = append(kept, at)
		}
	}
	s.loginFailures[key] = kept
	return len(kept) >= 5
}

func (s *Server) recordLoginFailure(key string) {
	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	if s.loginFailures == nil {
		s.loginFailures = map[string][]time.Time{}
	}
	s.loginFailures[key] = append(s.loginFailures[key], time.Now())
}

func (s *Server) clearLoginFailures(key string) {
	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	delete(s.loginFailures, key)
}
