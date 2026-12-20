package handlers

import (
	"encoding/json"
	"time"
)

// nowStr mengembalikan waktu sekarang dalam format RFC3339 (UTC).
func nowStr() string {
	return time.Now().UTC().Format(time.RFC3339)
}

func jsonMarshal(v any) ([]byte, error) { return json.Marshal(v) }

func jsonUnmarshal(data []byte, v any) error { return json.Unmarshal(data, v) }

func nullStr(s string) any { if s == "" { return nil }; return s }
