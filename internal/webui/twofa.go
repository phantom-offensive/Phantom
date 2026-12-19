package webui

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/phantom-c2/phantom/internal/audit"
	"golang.org/x/crypto/bcrypt"
)

var errInvalidTOTP = errors.New("invalid 2FA code")

var totpEncoding = base32.StdEncoding.WithPadding(base32.NoPadding)

// generateTOTPSecret returns a random base32-encoded TOTP secret.
func generateTOTPSecret() (string, error) {
	b := make([]byte, 20)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return totpEncoding.EncodeToString(b), nil
}

// totpCode computes the 6-digit RFC 6238 TOTP code for a secret at time t.
func totpCode(secret string, t time.Time) (string, error) {
	key, err := totpEncoding.DecodeString(strings.ToUpper(strings.TrimSpace(secret)))
	if err != nil {
		return "", err
	}
	var counter [8]byte
	binary.BigEndian.PutUint64(counter[:], uint64(t.Unix()/30))
	mac := hmac.New(sha1.New, key)
	mac.Write(counter[:])
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 0x0f
	code := (uint32(sum[offset]&0x7f)<<24 |
		uint32(sum[offset+1])<<16 |
		uint32(sum[offset+2])<<8 |
		uint32(sum[offset+3])) % 1000000
	return fmt.Sprintf("%06d", code), nil
}

// validateTOTP accepts the current 30s step and one step of skew either side.
func validateTOTP(secret, code string) bool {
	code = strings.TrimSpace(code)
	if len(code) != 6 {
		return false
	}
	for _, c := range code {
		if c < '0' || c > '9' {
			return false
		}
	}
	now := time.Now()
	for _, delta := range []int64{-1, 0, 1} {
		want, err := totpCode(secret, now.Add(time.Duration(delta*30)*time.Second))
		if err != nil {
			return false
		}
		if subtle.ConstantTimeCompare([]byte(want), []byte(code)) == 1 {
			return true
		}
	}
	return false
}

func otpauthURL(username, secret string) string {
	label := url.PathEscape("Phantom C2:" + username)
	return fmt.Sprintf("otpauth://totp/%s?secret=%s&issuer=%s", label, secret, url.QueryEscape("Phantom C2"))
}

// ClearTOTP disables and clears TOTP for a user (used on account recovery).
func (wa *WebAuth) ClearTOTP(username string) error {
	return wa.db.UpdateUserTOTP(username, "", false)
}

// Handle2FAStatus reports whether TOTP is enabled for the current user.
func (wa *WebAuth) Handle2FAStatus(w http.ResponseWriter, r *http.Request) {
	session := wa.ValidateRequest(r)
	if session == nil {
		writeJSON(w, map[string]string{"error": "not authenticated"})
		return
	}
	u, err := wa.db.GetUserByUsername(session.Username)
	if err != nil || u == nil {
		writeJSON(w, map[string]string{"error": "user not found"})
		return
	}
	writeJSON(w, map[string]interface{}{"enabled": u.TOTPEnabled, "username": u.Username})
}

// Handle2FASetup generates a pending TOTP secret for the current user.
func (wa *WebAuth) Handle2FASetup(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST required", http.StatusMethodNotAllowed)
		return
	}
	session := wa.ValidateRequest(r)
	if session == nil {
		writeJSON(w, map[string]string{"error": "not authenticated"})
		return
	}
	u, err := wa.db.GetUserByUsername(session.Username)
	if err != nil || u == nil {
		writeJSON(w, map[string]string{"error": "user not found"})
		return
	}
	if u.TOTPEnabled {
		writeJSON(w, map[string]string{"error": "2FA is already enabled; disable it first"})
		return
	}
	secret, err := generateTOTPSecret()
	if err != nil {
		writeJSON(w, map[string]string{"error": err.Error()})
		return
	}
	if err := wa.db.UpdateUserTOTP(session.Username, secret, false); err != nil {
		writeJSON(w, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, map[string]string{
		"secret":      secret,
		"otpauth_url": otpauthURL(session.Username, secret),
	})
}

// Handle2FAEnable verifies a code against the pending secret and enables TOTP.
func (wa *WebAuth) Handle2FAEnable(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST required", http.StatusMethodNotAllowed)
		return
	}
	session := wa.ValidateRequest(r)
	if session == nil {
		writeJSON(w, map[string]string{"error": "not authenticated"})
		return
	}
	var req struct {
		Code string `json:"code"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, map[string]string{"error": "invalid JSON"})
		return
	}
	u, err := wa.db.GetUserByUsername(session.Username)
	if err != nil || u == nil {
		writeJSON(w, map[string]string{"error": "user not found"})
		return
	}
	if u.TOTPSecret == "" {
		writeJSON(w, map[string]string{"error": "start 2FA setup first"})
		return
	}
	if !validateTOTP(u.TOTPSecret, req.Code) {
		writeJSON(w, map[string]string{"error": "invalid 2FA code"})
		return
	}
	if err := wa.db.UpdateUserTOTP(session.Username, u.TOTPSecret, true); err != nil {
		writeJSON(w, map[string]string{"error": err.Error()})
		return
	}
	audit.Add(session.Username, "", "2fa enabled", "")
	writeJSON(w, map[string]string{"status": "enabled"})
}

// Handle2FADisable verifies the current password and disables TOTP.
func (wa *WebAuth) Handle2FADisable(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST required", http.StatusMethodNotAllowed)
		return
	}
	session := wa.ValidateRequest(r)
	if session == nil {
		writeJSON(w, map[string]string{"error": "not authenticated"})
		return
	}
	var req struct {
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, map[string]string{"error": "invalid JSON"})
		return
	}
	u, err := wa.db.GetUserByUsername(session.Username)
	if err != nil || u == nil {
		writeJSON(w, map[string]string{"error": "user not found"})
		return
	}
	if bcrypt.CompareHashAndPassword([]byte(u.PassHash), []byte(req.Password+u.Salt)) != nil {
		writeJSON(w, map[string]string{"error": "invalid password"})
		return
	}
	if err := wa.db.UpdateUserTOTP(session.Username, "", false); err != nil {
		writeJSON(w, map[string]string{"error": err.Error()})
		return
	}
	audit.Add(session.Username, "", "2fa disabled", "")
	writeJSON(w, map[string]string{"status": "disabled"})
}
