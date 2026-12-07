package protocol

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/http"
	"strings"
	"time"
)

func ID() string { var b [16]byte; _, _ = rand.Read(b[:]); return hex.EncodeToString(b[:]) }
func Message(kind, id string, payload any) Envelope {
	b, _ := json.Marshal(payload)
	if id == "" {
		id = ID()
	}
	return Envelope{Type: kind, ID: id, TS: time.Now().UTC().Format(time.RFC3339Nano), Payload: b}
}
func Loopback(r *http.Request) bool {
	h, _, e := net.SplitHostPort(r.RemoteAddr)
	ip := net.ParseIP(h)
	return e == nil && ip != nil && ip.IsLoopback()
}
func Authorized(r *http.Request, token string) bool {
	h := r.Header.Get("Authorization")
	return token != "" && strings.HasPrefix(h, "Bearer ") && subtle.ConstantTimeCompare([]byte(h[7:]), []byte(token)) == 1
}
func JSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func Decode(w http.ResponseWriter, r *http.Request, v any) error {
	r.Body = http.MaxBytesReader(w, r.Body, 8<<20)
	return json.NewDecoder(r.Body).Decode(v)
}
