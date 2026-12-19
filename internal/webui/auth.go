package webui

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/phantom-c2/phantom/internal/audit"
	"github.com/phantom-c2/phantom/internal/db"
	"github.com/phantom-c2/phantom/internal/server"
	"golang.org/x/crypto/bcrypt"
)

// WebAuth handles authentication for the Web UI. Users are persisted in SQLite;
// only active sessions are kept in memory.
type WebAuth struct {
	db                *db.Database
	smtp              server.SMTPConfig
	allowRegistration bool
	loginGuard        *loginGuard
	mu                sync.RWMutex
	sessions          map[string]*WebSession // token -> session
}

type WebSession struct {
	Token     string
	Username  string
	Role      string
	CreatedAt time.Time
	ExpiresAt time.Time
}

var validRoles = map[string]bool{"admin": true, "operator": true, "viewer": true}

// validEmail performs a lightweight sanity check on an email address.
func validEmail(email string) bool {
	email = strings.TrimSpace(email)
	if email == "" || len(email) > 254 {
		return false
	}
	at := strings.Index(email, "@")
	return at > 0 && at < len(email)-1 && strings.Contains(email[at+1:], ".")
}

func NewWebAuth(db *db.Database, smtp server.SMTPConfig, allowRegistration bool) *WebAuth {
	return &WebAuth{
		db:                db,
		smtp:              smtp,
		allowRegistration: allowRegistration,
		loginGuard:        newLoginGuard(),
		sessions:          make(map[string]*WebSession),
	}
}

// HasUsers reports whether at least one operator account exists.
func (wa *WebAuth) HasUsers() bool {
	n, err := wa.db.CountUsers()
	return err == nil && n > 0
}

// SetupAdmin creates the first user account (admin role, first-run only).
func (wa *WebAuth) SetupAdmin(username, email, password string) error {
	if wa.HasUsers() {
		return errors.New("setup already complete")
	}
	return wa.CreateUser(username, email, password, "operator")
}

// CreateUser adds a new operator account.
func (wa *WebAuth) CreateUser(username, email, password, role string) error {
	username = strings.TrimSpace(username)
	email = strings.TrimSpace(email)
	if username == "" {
		return errors.New("username is required")
	}
	if !validEmail(email) {
		return errors.New("a valid email address is required")
	}
	if len(password) < 6 {
		return errors.New("password must be at least 6 characters")
	}
	if !validRoles[role] {
		return errors.New("invalid role (admin, operator, viewer)")
	}

	existing, err := wa.db.GetUserByUsername(username)
	if err != nil {
		return err
	}
	if existing != nil {
		return errors.New("username already exists")
	}

	salt := randomHex(16)
	now := time.Now()
	return wa.db.InsertUser(&db.User{
		ID:        randomHex(16),
		Username:  username,
		Email:     email,
		PassHash:  hashPass(password, salt),
		Salt:      salt,
		Role:      role,
		CreatedAt: now,
		UpdatedAt: now,
	})
}

// ListUsers returns all operator accounts.
func (wa *WebAuth) ListUsers() ([]*db.User, error) {
	return wa.db.ListUsers()
}

// CountAdmins returns the number of admin accounts.
func (wa *WebAuth) CountAdmins() int {
	n, _ := wa.db.CountAdmins()
	return n
}

// DeleteUser removes an operator account and invalidates its sessions.
func (wa *WebAuth) DeleteUser(username string) error {
	if err := wa.db.DeleteUser(username); err != nil {
		return err
	}
	wa.InvalidateUserSessions(username)
	return nil
}

// InvalidateUserSessions removes every active session for a username.
func (wa *WebAuth) InvalidateUserSessions(username string) {
	wa.mu.Lock()
	for token, s := range wa.sessions {
		if s.Username == username {
			delete(wa.sessions, token)
		}
	}
	wa.mu.Unlock()
}

// ResetPassword sets a new password for a user (admin-driven reset).
func (wa *WebAuth) ResetPassword(username, newPassword string) error {
	if len(newPassword) < 6 {
		return errors.New("password must be at least 6 characters")
	}
	u, err := wa.db.GetUserByUsername(username)
	if err != nil {
		return err
	}
	if u == nil {
		return errors.New("user not found")
	}
	salt := randomHex(16)
	if err := wa.db.UpdateUserPassword(username, hashPass(newPassword, salt), salt); err != nil {
		return err
	}
	// Invalidate active sessions and any outstanding reset tokens for this user.
	wa.InvalidateUserSessions(username)
	return wa.db.DeletePasswordResetsForUser(username)
}

// SetUserEmail updates a user's email address (admin action).
func (wa *WebAuth) SetUserEmail(username, email string) error {
	email = strings.TrimSpace(email)
	if !validEmail(email) {
		return errors.New("a valid email address is required")
	}
	u, err := wa.db.GetUserByUsername(username)
	if err != nil {
		return err
	}
	if u == nil {
		return errors.New("user not found")
	}
	return wa.db.UpdateUserEmail(username, email)
}

// RequestPasswordReset generates a single-use reset token for the account
// matching identifier (username or email) and delivers the reset link by email.
// It returns nil even when the account does not exist, has no email on file,
// or email sending fails, so callers can respond identically and avoid
// username enumeration.
func (wa *WebAuth) RequestPasswordReset(identifier, baseURL string) error {
	identifier = strings.TrimSpace(identifier)
	if identifier == "" {
		return nil
	}

	u, err := wa.db.GetUserByUsername(identifier)
	if err != nil {
		return err
	}
	if u == nil {
		u, err = wa.db.GetUserByEmail(identifier)
		if err != nil {
			return err
		}
	}
	if u == nil {
		return nil
	}
	if u.Email == "" {
		log.Printf("[password-reset] user %q has no email on file; cannot send reset link", u.Username)
		return nil
	}

	token := randomHex(32)
	hash := sha256.Sum256([]byte(token))
	if err := wa.db.InsertPasswordReset(hex.EncodeToString(hash[:]), u.Username, time.Now().Add(15*time.Minute)); err != nil {
		return err
	}

	link := strings.TrimRight(baseURL, "/") + "/reset?token=" + token
	body := fmt.Sprintf("A password reset was requested for your Phantom C2 account (%s).\n\n"+
		"To reset your password, open this link within 15 minutes:\n%s\n\n"+
		"If you did not request this, you can ignore this email.\n", u.Username, link)

	if smtpEnabled(wa.smtp) {
		if err := sendResetEmail(wa.smtp, u.Email, "Phantom C2 password reset", body); err != nil {
			log.Printf("[password-reset] failed to email reset link for %q (%s): %v", u.Username, u.Email, err)
		} else {
			log.Printf("[password-reset] reset link emailed to %q (%s)", u.Username, u.Email)
		}
	}

	// Always also log the link to the console as an operator fallback.
	log.Printf("[password-reset] user=%q reset link: %s", u.Username, link)
	audit.Add("system", "", "password reset request", u.Username)
	return nil
}

// ResetTokenValid reports whether a reset token exists and is still redeemable.
func (wa *WebAuth) ResetTokenValid(token string) bool {
	rec, err := wa.validateResetToken(token)
	return err == nil && rec != nil && !rec.Used && time.Now().Before(rec.ExpiresAt)
}

// CompletePasswordReset validates a reset token and sets a new password.
func (wa *WebAuth) CompletePasswordReset(token, newPassword string) error {
	rec, err := wa.validateResetToken(token)
	if err != nil {
		return err
	}
	if rec == nil || rec.Used || time.Now().After(rec.ExpiresAt) {
		return errors.New("invalid or expired reset link")
	}
	if err := wa.ResetPassword(rec.Username, newPassword); err != nil {
		return err
	}
	return wa.db.MarkPasswordResetUsed(rec.TokenHash)
}

func (wa *WebAuth) validateResetToken(token string) (*db.PasswordReset, error) {
	hash := sha256.Sum256([]byte(token))
	return wa.db.GetPasswordReset(hex.EncodeToString(hash[:]))
}

// ChangePassword verifies the current password and sets a new one.
func (wa *WebAuth) ChangePassword(username, currentPassword, newPassword string) error {
	u, err := wa.db.GetUserByUsername(username)
	if err != nil {
		return err
	}
	if u == nil {
		return errors.New("user not found")
	}
	if bcrypt.CompareHashAndPassword([]byte(u.PassHash), []byte(currentPassword+u.Salt)) != nil {
		return errors.New("current password is incorrect")
	}
	return wa.ResetPassword(username, newPassword)
}

func (wa *WebAuth) verifyPassword(username, password string) (*db.User, error) {
	u, err := wa.db.GetUserByUsername(username)
	if err != nil {
		return nil, err
	}
	if u == nil || bcrypt.CompareHashAndPassword([]byte(u.PassHash), []byte(password+u.Salt)) != nil {
		return nil, errors.New("invalid credentials")
	}
	return u, nil
}

func (wa *WebAuth) newSession(u *db.User) (string, string) {
	_ = wa.db.TouchUserLogin(u.Username)
	token := randomHex(32)
	wa.mu.Lock()
	wa.sessions[token] = &WebSession{
		Token: token, Username: u.Username, Role: u.Role,
		CreatedAt: time.Now(), ExpiresAt: time.Now().Add(24 * time.Hour),
	}
	wa.mu.Unlock()
	return token, u.Role
}

func (wa *WebAuth) Authenticate(username, password string) (string, string, error) {
	u, err := wa.verifyPassword(username, password)
	if err != nil {
		return "", "", err
	}
	token, role := wa.newSession(u)
	return token, role, nil
}

// AuthenticateWithTOTP validates username/password and, when TOTP is enabled
// for the account, a 6-digit TOTP code.
func (wa *WebAuth) AuthenticateWithTOTP(username, password, totp string) (string, string, error) {
	u, err := wa.verifyPassword(username, password)
	if err != nil {
		return "", "", err
	}
	if u.TOTPEnabled && !validateTOTP(u.TOTPSecret, totp) {
		return "", "", errInvalidTOTP
	}
	token, role := wa.newSession(u)
	return token, role, nil
}

func (wa *WebAuth) ValidateRequest(r *http.Request) *WebSession {
	// Check cookie
	c, err := r.Cookie("phantom_session")
	if err != nil || c.Value == "" {
		return nil
	}

	wa.mu.RLock()
	session, ok := wa.sessions[c.Value]
	wa.mu.RUnlock()

	if !ok || time.Now().After(session.ExpiresAt) {
		return nil
	}
	return session
}

// authenticateRequest resolves the acting username and role from either a
// session cookie or an API key. Returns ok=false when neither is valid.
func (wa *WebAuth) authenticateRequest(r *http.Request) (string, string, bool) {
	if s := wa.ValidateRequest(r); s != nil {
		return s.Username, s.Role, true
	}
	if key := ValidateAPIKeyInfo(r); key != nil {
		role := key.Role
		if role == "" {
			role = "operator"
		}
		return "apikey:" + key.Name, role, true
	}
	return "", "", false
}

// RequireRole is kept for route compatibility but no longer restricts by role:
// every authenticated account has access to all features.
func (wa *WebAuth) RequireRole(_ string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		session := wa.ValidateRequest(r)
		if session == nil {
			if ValidateAPIKeyInfo(r) == nil {
				if strings.HasPrefix(r.URL.Path, "/api/") {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusUnauthorized)
					fmt.Fprint(w, `{"error":"session expired — please log in again"}`)
					return
				}
				http.Redirect(w, r, "/login", 302)
				return
			}
		} else if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions && !sameOrigin(r) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			fmt.Fprint(w, `{"error":"cross-origin request rejected"}`)
			return
		}
		next(w, r)
	}
}

// RequireRoleWrite applies the same authentication-only check for all methods.
func (wa *WebAuth) RequireRoleWrite(_, _ string, next http.HandlerFunc) http.HandlerFunc {
	return wa.RequireRole("", next)
}

// AuthMiddleware requires an authenticated session or API key.
func (wa *WebAuth) AuthMiddleware(next http.HandlerFunc) http.HandlerFunc {
	return wa.RequireRole("", next)
}

// AdminMiddleware now only requires authentication (roles are no longer used).
func (wa *WebAuth) AdminMiddleware(next http.HandlerFunc) http.HandlerFunc {
	return wa.RequireRole("", next)
}

func (wa *WebAuth) HandleLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method == "GET" {
		w.Header().Set("Content-Type", "text/html")
		if wa.HasUsers() {
			fmt.Fprint(w, loginPageHTML)
		} else {
			fmt.Fprint(w, setupPageHTML)
		}
		return
	}

	// POST — API login
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
		Totp     string `json:"totp"`
	}

	contentType := r.Header.Get("Content-Type")
	if contentType == "application/json" {
		json.NewDecoder(r.Body).Decode(&req)
	} else {
		req.Username = r.FormValue("username")
		req.Password = r.FormValue("password")
		req.Totp = r.FormValue("totp")
	}

	req.Username = strings.TrimSpace(req.Username)
	ip := clientIP(r)

	if allowed, wait := wa.loginGuard.Allow(req.Username, ip); !allowed {
		secs := int(wait.Seconds()) + 1
		msg := fmt.Sprintf("Too many failed attempts. Try again in %d seconds.", secs)
		if contentType == "application/json" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusTooManyRequests)
			json.NewEncoder(w).Encode(map[string]string{"error": msg})
		} else {
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(http.StatusTooManyRequests)
			fmt.Fprint(w, loginErrorHTML(msg))
		}
		return
	}

	token, _, err := wa.AuthenticateWithTOTP(req.Username, req.Password, req.Totp)
	if err != nil {
		wa.loginGuard.Fail(req.Username, ip)
		audit.Add(req.Username, "", "login failed", "ip="+ip)
		msg := "invalid credentials"
		if errors.Is(err, errInvalidTOTP) {
			msg = "invalid 2FA code"
		}
		if contentType == "application/json" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"error": msg})
		} else {
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(http.StatusUnauthorized)
			if errors.Is(err, errInvalidTOTP) {
				fmt.Fprint(w, loginErrorHTML("Invalid 2FA code"))
			} else {
				fmt.Fprint(w, loginPageHTMLError)
			}
		}
		return
	}
	wa.loginGuard.Success(req.Username)
	audit.Add(req.Username, "", "login", "ip="+ip)

	http.SetCookie(w, &http.Cookie{
		Name: "phantom_session", Value: token, Path: "/",
		MaxAge: 86400, HttpOnly: true, SameSite: http.SameSiteLaxMode,
		Secure: r.TLS != nil,
	})

	if contentType == "application/json" {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{"status": "ok", "token": token})
	} else {
		http.Redirect(w, r, "/", 302)
	}
}

func (wa *WebAuth) HandleLogout(w http.ResponseWriter, r *http.Request) {
	c, _ := r.Cookie("phantom_session")
	if c != nil {
		wa.mu.Lock()
		delete(wa.sessions, c.Value)
		wa.mu.Unlock()
	}
	http.SetCookie(w, &http.Cookie{Name: "phantom_session", Value: "", Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: r.TLS != nil})
	http.Redirect(w, r, "/login", 302)
}

// HandleMe returns the current authenticated operator.
func (wa *WebAuth) HandleMe(w http.ResponseWriter, r *http.Request) {
	session := wa.ValidateRequest(r)
	if session == nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprint(w, `{"error":"not authenticated"}`)
		return
	}
	writeJSON(w, map[string]string{"username": session.Username, "role": session.Role})
}

// HandleSetup creates the first user account when no users exist.
func (wa *WebAuth) HandleSetup(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST required", http.StatusMethodNotAllowed)
		return
	}
	if wa.HasUsers() {
		writeJSON(w, map[string]string{"error": "setup already complete"})
		return
	}
	var req struct {
		Username string `json:"username"`
		Email    string `json:"email"`
		Password string `json:"password"`
		Confirm  string `json:"confirm"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, map[string]string{"error": "invalid JSON"})
		return
	}
	if req.Password != req.Confirm {
		writeJSON(w, map[string]string{"error": "passwords do not match"})
		return
	}
	if err := wa.SetupAdmin(req.Username, req.Email, req.Password); err != nil {
		writeJSON(w, map[string]string{"error": err.Error()})
		return
	}
	audit.Add(req.Username, "", "account setup", "first user")
	token, _, err := wa.Authenticate(req.Username, req.Password)
	if err != nil {
		writeJSON(w, map[string]string{"error": err.Error()})
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: "phantom_session", Value: token, Path: "/",
		MaxAge: 86400, HttpOnly: true, SameSite: http.SameSiteLaxMode,
		Secure: r.TLS != nil,
	})
	writeJSON(w, map[string]string{"status": "ok"})
}

// HandleChangePassword changes the current operator's password.
func (wa *WebAuth) HandleChangePassword(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST required", http.StatusMethodNotAllowed)
		return
	}
	session := wa.ValidateRequest(r)
	if session == nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprint(w, `{"error":"not authenticated"}`)
		return
	}
	var req struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, map[string]string{"error": "invalid JSON"})
		return
	}
	if err := wa.ChangePassword(session.Username, req.CurrentPassword, req.NewPassword); err != nil {
		writeJSON(w, map[string]string{"error": err.Error()})
		return
	}
	// ChangePassword invalidated all sessions for this user; issue a fresh
	// session so the current operator stays signed in.
	if token, _, err := wa.Authenticate(session.Username, req.NewPassword); err == nil {
		http.SetCookie(w, &http.Cookie{
			Name: "phantom_session", Value: token, Path: "/",
			MaxAge: 86400, HttpOnly: true, SameSite: http.SameSiteLaxMode,
			Secure: r.TLS != nil,
		})
	}
	audit.Add(session.Username, "", "password change", "self-service")
	writeJSON(w, map[string]string{"status": "ok"})
}

// HandleSignupPage serves the self-registration page.
func (wa *WebAuth) HandleSignupPage(w http.ResponseWriter, r *http.Request) {
	if !wa.allowRegistration {
		http.Redirect(w, r, "/login", http.StatusFound)
		return
	}
	w.Header().Set("Content-Type", "text/html")
	fmt.Fprint(w, signupPageHTML)
}

// HandleSignup creates a new account via public self-registration. The first
// registered account bootstraps as admin; subsequent accounts default to operator.
func (wa *WebAuth) HandleSignup(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST required", http.StatusMethodNotAllowed)
		return
	}
	if !wa.allowRegistration {
		writeJSON(w, map[string]string{"error": "self-registration is disabled"})
		return
	}
	var req struct {
		Username string `json:"username"`
		Email    string `json:"email"`
		Password string `json:"password"`
		Confirm  string `json:"confirm"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, map[string]string{"error": "invalid JSON"})
		return
	}
	if req.Password != req.Confirm {
		writeJSON(w, map[string]string{"error": "passwords do not match"})
		return
	}

	const role = "operator"
	if err := wa.CreateUser(req.Username, req.Email, req.Password, role); err != nil {
		writeJSON(w, map[string]string{"error": err.Error()})
		return
	}
	audit.Add(req.Username, "", "account signup", role)

	if token, _, err := wa.Authenticate(req.Username, req.Password); err == nil {
		http.SetCookie(w, &http.Cookie{
			Name: "phantom_session", Value: token, Path: "/",
			MaxAge: 86400, HttpOnly: true, SameSite: http.SameSiteLaxMode,
			Secure: r.TLS != nil,
		})
	}
	writeJSON(w, map[string]string{"status": "ok", "role": role})
}

func (wa *WebAuth) GetOnlineOperators() []string {
	wa.mu.RLock()
	defer wa.mu.RUnlock()
	seen := map[string]bool{}
	var ops []string
	for _, s := range wa.sessions {
		if !time.Now().After(s.ExpiresAt) && !seen[s.Username] {
			ops = append(ops, s.Username)
			seen[s.Username] = true
		}
	}
	return ops
}

func hashPass(password, salt string) string {
	hash, err := bcrypt.GenerateFromPassword([]byte(password+salt), bcrypt.DefaultCost)
	if err != nil {
		return ""
	}
	return string(hash)
}

func randomHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

const loginPageHTML = `<!DOCTYPE html><html><head>
<meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Phantom C2 — Login</title>
<style>*{margin:0;padding:0;box-sizing:border-box}
body{min-height:100vh;display:flex;align-items:center;justify-content:center;background:#05070f;font-family:'Segoe UI',system-ui,-apple-system,sans-serif;color:#eef1f8;overflow:hidden;padding:20px}
.bg{position:fixed;inset:0;z-index:-1;background:radial-gradient(900px 600px at 85% -10%,rgba(139,92,246,0.22),transparent 60%),radial-gradient(700px 500px at -10% 30%,rgba(34,211,238,0.14),transparent 55%),radial-gradient(600px 500px at 50% 110%,rgba(232,121,249,0.12),transparent 55%),#05070f;animation:drift 18s ease-in-out infinite}
@keyframes drift{0%,100%{transform:scale(1)}50%{transform:scale(1.06)}}
.card{display:flex;width:100%;max-width:780px;border-radius:24px;overflow:hidden;box-shadow:0 24px 80px rgba(0,0,0,0.6),0 0 60px rgba(139,92,246,0.15);border:1px solid #1c2440;background:rgba(14,20,36,0.92)}
.brand{flex:1.1;padding:48px 40px;background:linear-gradient(160deg,rgba(139,92,246,0.20),rgba(14,20,36,0.55));display:flex;flex-direction:column;justify-content:center;gap:16px;border-right:1px solid rgba(255,255,255,0.04)}
.brand .mark{display:block;margin:0 0 6px;filter:drop-shadow(0 0 24px rgba(139,92,246,0.35))}
.brand .mark svg{width:100%;max-width:250px;height:auto;display:block}
.brand h1{font-size:28px;font-weight:800;letter-spacing:-0.5px;background:linear-gradient(135deg,#c4b5fd,#e879f9 55%,#a5f3fc);-webkit-background-clip:text;background-clip:text;-webkit-text-fill-color:transparent}
.brand p{color:#8b96b5;font-size:13px;line-height:1.7;max-width:280px}
.form{flex:1;padding:48px 40px}
.form h2{font-size:22px;font-weight:700;margin-bottom:4px}
.form .sub{color:#556183;font-size:12px;margin-bottom:26px}
.field{margin-bottom:16px}
.field label{display:block;font-size:11px;color:#8b96b5;text-transform:uppercase;letter-spacing:1px;margin-bottom:6px}
.field input{width:100%;padding:12px 14px;background:#0a101f;border:1px solid #273154;border-radius:10px;color:#eef1f8;font-size:14px;outline:none;transition:border .2s,box-shadow .2s}
.field input:focus{border-color:#8b5cf6;box-shadow:0 0 0 3px rgba(139,92,246,0.18)}
.btn{width:100%;padding:12px;background:linear-gradient(135deg,#8b5cf6,#e879f9 55%,#22d3ee);color:#fff;border:none;border-radius:10px;font-size:14px;font-weight:700;cursor:pointer;box-shadow:0 4px 20px rgba(139,92,246,0.35);transition:filter .2s,transform .2s}
.btn:hover{filter:brightness(1.12);transform:translateY(-1px)}
.error{background:rgba(244,63,94,0.12);color:#f43f5e;border:1px solid rgba(244,63,94,0.3);padding:11px;border-radius:10px;margin-bottom:16px;font-size:13px;text-align:center}
.foot{text-align:center;margin-top:22px;font-size:11px;color:#556183}
@media(max-width:640px){.card{flex-direction:column}.brand{padding:30px;border-right:none;border-bottom:1px solid rgba(255,255,255,0.04)}.form{padding:30px}}</style></head><body>
<div class="bg"></div>
<div class="card">
<div class="brand">
<div class="mark"><svg viewBox="0 0 260 130" xmlns="http://www.w3.org/2000/svg"><defs><linearGradient id="b2g" x1="0%" y1="0%" x2="100%" y2="100%"><stop offset="0%" stop-color="#8b5cf6"/><stop offset="55%" stop-color="#e879f9"/><stop offset="100%" stop-color="#22d3ee"/></linearGradient></defs><path d="M130 10 L232 78 L206 92 L158 84 L144 74 L132 88 L130 80 L128 88 L116 74 L102 84 L54 92 L28 78 Z" fill="url(#b2g)" opacity="0.95"/><path d="M130 18 L204 80 L150 74 L130 66 Z" fill="rgba(10,14,26,0.35)"/><circle cx="130" cy="54" r="3" fill="#a5f3fc" opacity="0.9"/></svg></div>
<h1>Phantom C2</h1>
<p>Command &amp; Control for authorized red team operations. Stealth. Precision. Control.</p>
</div>
<div class="form">
<h2>Sign in</h2>
<div class="sub">Access your operations dashboard</div>
<form method="POST" action="/login">
<div class="field"><label>Username</label><input type="text" name="username" autofocus required></div>
<div class="field"><label>Password</label><input type="password" name="password" required></div>
<div class="field"><label>2FA Code (if enabled)</label><input type="text" name="totp" inputmode="numeric" autocomplete="one-time-code"></div>
<button type="submit" class="btn">Sign In</button>
</form>
<div class="foot">Phantom C2 Framework · <a href="/forgot" style="color:#8b5cf6">Forgot password?</a> · <a href="/signup" style="color:#8b5cf6">Create account</a></div>
</div>
</div>
</body></html>`

const loginPageHTMLError = `<!DOCTYPE html><html><head>
<meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Phantom C2 — Login</title>
<style>*{margin:0;padding:0;box-sizing:border-box}
body{min-height:100vh;display:flex;align-items:center;justify-content:center;background:#05070f;font-family:'Segoe UI',system-ui,-apple-system,sans-serif;color:#eef1f8;overflow:hidden;padding:20px}
.bg{position:fixed;inset:0;z-index:-1;background:radial-gradient(900px 600px at 85% -10%,rgba(139,92,246,0.22),transparent 60%),radial-gradient(700px 500px at -10% 30%,rgba(34,211,238,0.14),transparent 55%),radial-gradient(600px 500px at 50% 110%,rgba(232,121,249,0.12),transparent 55%),#05070f;animation:drift 18s ease-in-out infinite}
@keyframes drift{0%,100%{transform:scale(1)}50%{transform:scale(1.06)}}
.card{display:flex;width:100%;max-width:780px;border-radius:24px;overflow:hidden;box-shadow:0 24px 80px rgba(0,0,0,0.6),0 0 60px rgba(139,92,246,0.15);border:1px solid #1c2440;background:rgba(14,20,36,0.92)}
.brand{flex:1.1;padding:48px 40px;background:linear-gradient(160deg,rgba(139,92,246,0.20),rgba(14,20,36,0.55));display:flex;flex-direction:column;justify-content:center;gap:16px;border-right:1px solid rgba(255,255,255,0.04)}
.brand .mark{display:block;margin:0 0 6px;filter:drop-shadow(0 0 24px rgba(139,92,246,0.35))}
.brand .mark svg{width:100%;max-width:250px;height:auto;display:block}
.brand h1{font-size:28px;font-weight:800;letter-spacing:-0.5px;background:linear-gradient(135deg,#c4b5fd,#e879f9 55%,#a5f3fc);-webkit-background-clip:text;background-clip:text;-webkit-text-fill-color:transparent}
.brand p{color:#8b96b5;font-size:13px;line-height:1.7;max-width:280px}
.form{flex:1;padding:48px 40px}
.form h2{font-size:22px;font-weight:700;margin-bottom:4px}
.form .sub{color:#556183;font-size:12px;margin-bottom:26px}
.field{margin-bottom:16px}
.field label{display:block;font-size:11px;color:#8b96b5;text-transform:uppercase;letter-spacing:1px;margin-bottom:6px}
.field input{width:100%;padding:12px 14px;background:#0a101f;border:1px solid #273154;border-radius:10px;color:#eef1f8;font-size:14px;outline:none;transition:border .2s,box-shadow .2s}
.field input:focus{border-color:#8b5cf6;box-shadow:0 0 0 3px rgba(139,92,246,0.18)}
.btn{width:100%;padding:12px;background:linear-gradient(135deg,#8b5cf6,#e879f9 55%,#22d3ee);color:#fff;border:none;border-radius:10px;font-size:14px;font-weight:700;cursor:pointer;box-shadow:0 4px 20px rgba(139,92,246,0.35);transition:filter .2s,transform .2s}
.btn:hover{filter:brightness(1.12);transform:translateY(-1px)}
.error{background:rgba(244,63,94,0.12);color:#f43f5e;border:1px solid rgba(244,63,94,0.3);padding:11px;border-radius:10px;margin-bottom:16px;font-size:13px;text-align:center}
.foot{text-align:center;margin-top:22px;font-size:11px;color:#556183}
@media(max-width:640px){.card{flex-direction:column}.brand{padding:30px;border-right:none;border-bottom:1px solid rgba(255,255,255,0.04)}.form{padding:30px}}</style></head><body>
<div class="bg"></div>
<div class="card">
<div class="brand">
<div class="mark"><svg viewBox="0 0 260 130" xmlns="http://www.w3.org/2000/svg"><defs><linearGradient id="b2g" x1="0%" y1="0%" x2="100%" y2="100%"><stop offset="0%" stop-color="#8b5cf6"/><stop offset="55%" stop-color="#e879f9"/><stop offset="100%" stop-color="#22d3ee"/></linearGradient></defs><path d="M130 10 L232 78 L206 92 L158 84 L144 74 L132 88 L130 80 L128 88 L116 74 L102 84 L54 92 L28 78 Z" fill="url(#b2g)" opacity="0.95"/><path d="M130 18 L204 80 L150 74 L130 66 Z" fill="rgba(10,14,26,0.35)"/><circle cx="130" cy="54" r="3" fill="#a5f3fc" opacity="0.9"/></svg></div>
<h1>Phantom C2</h1>
<p>Command &amp; Control for authorized red team operations. Stealth. Precision. Control.</p>
</div>
<div class="form">
<h2>Sign in</h2>
<div class="sub">Access your operations dashboard</div>
<div class="error">Invalid username or password</div><form method="POST" action="/login">
<div class="field"><label>Username</label><input type="text" name="username" autofocus required></div>
<div class="field"><label>Password</label><input type="password" name="password" required></div>
<div class="field"><label>2FA Code (if enabled)</label><input type="text" name="totp" inputmode="numeric" autocomplete="one-time-code"></div>
<button type="submit" class="btn">Sign In</button>
</form>
<div class="foot">Phantom C2 Framework · <a href="/forgot" style="color:#8b5cf6">Forgot password?</a> · <a href="/signup" style="color:#8b5cf6">Create account</a></div>
</div>
</div>
</body></html>`

const setupPageHTML = `<!DOCTYPE html><html><head>
<meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Phantom C2 — First-Time User Account Setup</title>
<style>*{margin:0;padding:0;box-sizing:border-box}
body{min-height:100vh;display:flex;align-items:center;justify-content:center;background:#05070f;font-family:'Segoe UI',system-ui,-apple-system,sans-serif;color:#eef1f8;padding:20px}
.bg{position:fixed;inset:0;z-index:-1;background:radial-gradient(900px 600px at 85% -10%,rgba(139,92,246,0.22),transparent 60%),radial-gradient(700px 500px at -10% 30%,rgba(34,211,238,0.14),transparent 55%),#05070f}
.card{width:100%;max-width:440px;border-radius:20px;overflow:hidden;box-shadow:0 24px 80px rgba(0,0,0,0.6);border:1px solid #1c2440;background:rgba(14,20,36,0.92);padding:40px}
h1{font-size:24px;font-weight:800;margin-bottom:6px}
.sub{color:#8b96b5;font-size:13px;margin-bottom:24px}
.field{margin-bottom:16px}
.field label{display:block;font-size:11px;color:#8b96b5;text-transform:uppercase;letter-spacing:1px;margin-bottom:6px}
.field input{width:100%;padding:12px 14px;background:#0a101f;border:1px solid #273154;border-radius:10px;color:#eef1f8;font-size:14px;outline:none;box-sizing:border-box}
.field input:focus{border-color:#8b5cf6;box-shadow:0 0 0 3px rgba(139,92,246,0.18)}
.btn{width:100%;padding:12px;background:linear-gradient(135deg,#8b5cf6,#e879f9 55%,#22d3ee);color:#fff;border:none;border-radius:10px;font-size:14px;font-weight:700;cursor:pointer}
.btn:hover{filter:brightness(1.12)}
.error{display:none;background:rgba(244,63,94,0.12);color:#f43f5e;border:1px solid rgba(244,63,94,0.3);padding:11px;border-radius:10px;margin-bottom:16px;font-size:13px}
</style></head><body>
<div class="bg"></div>
<div class="card">
<h1>First-Time User Account Setup</h1>
<div class="sub">Create the first user account for this Phantom C2 instance.</div>
<div class="error" id="err"></div>
<div class="field"><label>Username</label><input id="username" autofocus required></div>
<div class="field"><label>Email</label><input id="email" type="email" required></div>
<div class="field"><label>Password</label><input id="password" type="password" required></div>
<div class="field"><label>Confirm Password</label><input id="confirm" type="password" required></div>
<button class="btn" onclick="doSetup()">Create Account</button>
</div>
<script>
async function doSetup(){
  const username = document.getElementById('username').value.trim();
  const email = document.getElementById('email').value.trim();
  const password = document.getElementById('password').value;
  const confirm = document.getElementById('confirm').value;
  const err = document.getElementById('err');
  err.style.display = 'none';
  const resp = await fetch('/api/setup', {method:'POST', headers:{'Content-Type':'application/json'}, body:JSON.stringify({username, email, password, confirm})});
  const data = await resp.json();
  if (!resp.ok || data.error) { err.textContent = data.error || 'Setup failed'; err.style.display = 'block'; return; }
  window.location.href = '/';
}
</script>
</body></html>`

const signupPageHTML = `<!DOCTYPE html><html><head>
<meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Phantom C2 — Create Account</title>
<style>*{margin:0;padding:0;box-sizing:border-box}
body{min-height:100vh;display:flex;align-items:center;justify-content:center;background:#05070f;font-family:'Segoe UI',system-ui,-apple-system,sans-serif;color:#eef1f8;padding:20px}
.bg{position:fixed;inset:0;z-index:-1;background:radial-gradient(900px 600px at 85% -10%,rgba(139,92,246,0.22),transparent 60%),radial-gradient(700px 500px at -10% 30%,rgba(34,211,238,0.14),transparent 55%),#05070f}
.card{width:100%;max-width:440px;border-radius:20px;overflow:hidden;box-shadow:0 24px 80px rgba(0,0,0,0.6);border:1px solid #1c2440;background:rgba(14,20,36,0.92);padding:40px}
h1{font-size:24px;font-weight:800;margin-bottom:6px}
.sub{color:#8b96b5;font-size:13px;margin-bottom:24px}
.field{margin-bottom:16px}
.field label{display:block;font-size:11px;color:#8b96b5;text-transform:uppercase;letter-spacing:1px;margin-bottom:6px}
.field input{width:100%;padding:12px 14px;background:#0a101f;border:1px solid #273154;border-radius:10px;color:#eef1f8;font-size:14px;outline:none;box-sizing:border-box}
.field input:focus{border-color:#8b5cf6;box-shadow:0 0 0 3px rgba(139,92,246,0.18)}
.btn{width:100%;padding:12px;background:linear-gradient(135deg,#8b5cf6,#e879f9 55%,#22d3ee);color:#fff;border:none;border-radius:10px;font-size:14px;font-weight:700;cursor:pointer}
.btn:hover{filter:brightness(1.12)}
.error{display:none;background:rgba(244,63,94,0.12);color:#f43f5e;border:1px solid rgba(244,63,94,0.3);padding:11px;border-radius:10px;margin-bottom:16px;font-size:13px}
.back{display:block;text-align:center;margin-top:20px;font-size:12px;color:#8b96b5;text-decoration:none}
.back:hover{color:#c4b5fd}
</style></head><body>
<div class="bg"></div>
<div class="card">
<h1>Create Account</h1>
<div class="sub">Register a new Phantom C2 operator account.</div>
<div class="error" id="err"></div>
<div class="field"><label>Username</label><input id="username" autofocus required></div>
<div class="field"><label>Email</label><input id="email" type="email" required></div>
<div class="field"><label>Password</label><input id="password" type="password" required></div>
<div class="field"><label>Confirm Password</label><input id="confirm" type="password" required></div>
<button class="btn" onclick="doSignup()">Create Account</button>
<a class="back" href="/login">Back to sign in</a>
</div>
<script>
async function doSignup(){
  const username = document.getElementById('username').value.trim();
  const email = document.getElementById('email').value.trim();
  const password = document.getElementById('password').value;
  const confirm = document.getElementById('confirm').value;
  const err = document.getElementById('err');
  err.style.display = 'none';
  const resp = await fetch('/api/signup', {method:'POST', headers:{'Content-Type':'application/json'}, body:JSON.stringify({username, email, password, confirm})});
  const data = await resp.json();
  if (!resp.ok || data.error) { err.textContent = data.error || 'Signup failed'; err.style.display = 'block'; return; }
  window.location.href = '/';
}
</script>
</body></html>`
