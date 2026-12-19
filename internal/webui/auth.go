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

const authPageCSS = `
*{margin:0;padding:0;box-sizing:border-box}
:root{--acc:#00ff88;--acc2:#22d3ee;--bg:#020805;--panel:rgba(5,16,10,0.9);--border:rgba(0,255,136,0.22);--border2:rgba(0,255,136,0.5);--text:#e6fff0;--muted:#7fae94;--dim:#4c7a60;--mono:'JetBrains Mono','Cascadia Code',Consolas,ui-monospace,monospace}
html,body{min-height:100%}
body{min-height:100vh;display:flex;align-items:center;justify-content:center;background:var(--bg);font-family:'Inter','Segoe UI',system-ui,-apple-system,sans-serif;color:var(--text);padding:20px;overflow-x:hidden;position:relative}
#fx-matrix,#fx-grid,#fx-scan,#fx-vignette{position:fixed;inset:0;width:100%;height:100%;z-index:-1;pointer-events:none}
#fx-grid{inset:-2px;background-image:linear-gradient(rgba(255,255,255,0.035) 1px,transparent 1px),linear-gradient(90deg,rgba(255,255,255,0.035) 1px,transparent 1px);background-size:44px 44px;-webkit-mask-image:radial-gradient(ellipse at 50% 45%,rgba(0,0,0,0.9),transparent 78%);mask-image:radial-gradient(ellipse at 50% 45%,rgba(0,0,0,0.9),transparent 78%);animation:gridpan 28s linear infinite}
@keyframes gridpan{from{background-position:0 0,0 0}to{background-position:0 44px,44px 0}}
#fx-scan{background:repeating-linear-gradient(0deg,rgba(255,255,255,0.025) 0 1px,transparent 1px 3px);mix-blend-mode:overlay;opacity:.55;overflow:hidden}
#fx-scan::after{content:'';position:absolute;left:0;right:0;top:-160px;height:140px;background:linear-gradient(180deg,transparent,color-mix(in srgb,var(--acc) 12%,transparent),transparent);animation:scanbar 8s linear infinite}
@keyframes scanbar{0%{top:-160px}100%{top:110%}}
#fx-vignette{background:radial-gradient(ellipse at 50% 0%,color-mix(in srgb,var(--acc) 16%,transparent),transparent 55%),radial-gradient(ellipse at 0% 100%,color-mix(in srgb,var(--acc2) 12%,transparent),transparent 55%),radial-gradient(ellipse at 50% 50%,transparent 50%,rgba(0,0,0,0.6) 100%)}
@keyframes blink{0%,49%{opacity:1}50%,100%{opacity:0}}
@keyframes pulseglow{0%,100%{box-shadow:0 4px 22px color-mix(in srgb,var(--acc) 25%,transparent)}50%{box-shadow:0 4px 34px color-mix(in srgb,var(--acc) 45%,transparent)}}
a{color:var(--acc);text-decoration:none;transition:color .2s,text-shadow .2s}
a:hover{color:var(--text);text-shadow:0 0 12px color-mix(in srgb,var(--acc) 60%,transparent)}
.card{position:relative;width:100%;max-width:460px;border-radius:18px;overflow:hidden;border:1px solid var(--border);background:var(--panel);backdrop-filter:blur(14px);-webkit-backdrop-filter:blur(14px);box-shadow:0 30px 90px rgba(0,0,0,0.7),0 0 60px color-mix(in srgb,var(--acc) 12%,transparent);z-index:1}
.card::before{content:'';position:absolute;top:0;left:0;width:16px;height:16px;border-top:2px solid var(--acc);border-left:2px solid var(--acc);opacity:.7;pointer-events:none}
.card::after{content:'';position:absolute;bottom:0;right:0;width:16px;height:16px;border-bottom:2px solid var(--acc2);border-right:2px solid var(--acc2);opacity:.7;pointer-events:none}
.card.wide{max-width:880px}
.two-body{display:flex}
.termbar{display:flex;align-items:center;gap:8px;padding:10px 16px;background:rgba(0,0,0,0.4);border-bottom:1px solid var(--border);font-family:var(--mono);font-size:11px;color:var(--muted);letter-spacing:.4px}
.termbar .dots{display:flex;gap:6px;margin-right:6px}
.termbar .dots span{width:10px;height:10px;border-radius:50%;background:var(--border2);opacity:.6}
.termbar .dots span:nth-child(2){background:var(--acc2);opacity:.55}
.termbar .dots span:nth-child(3){background:var(--acc);opacity:.55}
.termbar .path{flex:1;text-align:center;white-space:nowrap;overflow:hidden;text-overflow:ellipsis}
.inner{padding:36px 36px 32px}
.brandpane{flex:1.05;padding:40px 34px;display:flex;flex-direction:column;justify-content:center;gap:14px;background:linear-gradient(160deg,color-mix(in srgb,var(--acc) 12%,transparent),transparent 62%);border-right:1px solid var(--border)}
.brandpane .mark{filter:drop-shadow(0 0 24px color-mix(in srgb,var(--acc) 45%,transparent))}
.brandpane .mark svg{width:100%;max-width:240px;height:auto;display:block}
.brandpane h1{font-size:28px;margin:0;background:linear-gradient(135deg,var(--acc),var(--acc2) 60%,var(--text));-webkit-background-clip:text;background-clip:text;-webkit-text-fill-color:transparent}
.shell{margin-top:4px;font-family:var(--mono);font-size:11px;line-height:1.95;color:var(--muted)}
.shell .ok{color:var(--acc)}
.cursor{display:inline-block;width:8px;height:13px;background:var(--acc);vertical-align:-2px;animation:blink 1.1s steps(1) infinite}
h1,h2{font-family:var(--mono);font-weight:700;letter-spacing:-0.2px}
h1{font-size:22px;margin-bottom:6px}
h2{font-size:19px;margin-bottom:4px}
.sub{color:var(--muted);font-size:12px;margin-bottom:24px;font-family:var(--mono)}
.prompt{color:var(--acc)}
.field{margin-bottom:16px}
.field label{display:block;font-size:10px;color:var(--muted);text-transform:uppercase;letter-spacing:1.4px;margin-bottom:6px;font-family:var(--mono)}
.field input{width:100%;padding:12px 14px;background:rgba(0,0,0,0.45);border:1px solid var(--border);border-radius:10px;color:var(--text);font-size:14px;font-family:var(--mono);outline:none;box-sizing:border-box;transition:border .2s,box-shadow .2s}
.field input:focus{border-color:var(--acc);box-shadow:0 0 0 3px color-mix(in srgb,var(--acc) 18%,transparent),0 0 22px color-mix(in srgb,var(--acc) 20%,transparent)}
.field input::placeholder{color:var(--dim)}
.btn{width:100%;padding:13px;background:linear-gradient(135deg,var(--acc),var(--acc2));color:#02120a;border:none;border-radius:10px;font-size:13px;font-weight:800;font-family:var(--mono);letter-spacing:.8px;text-transform:uppercase;cursor:pointer;box-shadow:0 4px 24px color-mix(in srgb,var(--acc) 35%,transparent);transition:filter .2s,transform .15s;animation:pulseglow 3.2s ease-in-out infinite}
.btn:hover{filter:brightness(1.15);transform:translateY(-1px)}
.error,.err,.msg{display:none;padding:11px 13px;border-radius:10px;margin-bottom:16px;font-size:12px;font-family:var(--mono);line-height:1.5}
.error,.err{background:rgba(244,63,94,0.12);color:#fda4af;border:1px solid rgba(244,63,94,0.35)}
.msg{background:color-mix(in srgb,var(--acc) 10%,transparent);color:var(--acc);border:1px solid var(--border2)}
.foot{text-align:center;margin-top:22px;font-size:11px;color:var(--dim);font-family:var(--mono)}
.foot a{margin:0 4px}
.back{display:block;text-align:center;margin-top:20px;font-size:12px;color:var(--muted);text-decoration:none;font-family:var(--mono)}
.back:hover{color:var(--acc)}
.note{color:var(--muted);font-size:12px;line-height:1.7;font-family:var(--mono)}
.center{text-align:center}
@media(prefers-reduced-motion:reduce){#fx-matrix{display:none!important}#fx-grid,#fx-scan::after,.btn,.cursor{animation:none!important}}
@media(max-width:720px){.two-body{flex-direction:column}.brandpane{border-right:none;border-bottom:1px solid var(--border);padding:30px 24px}.inner{padding:28px 24px}}
`

const authFXHTML = `<canvas id="fx-matrix" aria-hidden="true"></canvas><div id="fx-grid" aria-hidden="true"></div><div id="fx-art" aria-hidden="true">` + fxArtSVG + `</div><div id="fx-scan" aria-hidden="true"></div><div id="fx-vignette" aria-hidden="true"></div>`

const authFXScript = `<script>
(function(){
  var presets={matrix:['#00ff88','#22d3ee'],phantom:['#a855f7','#22d3ee'],dark:['#a855f7','#22d3ee'],neon:['#22d3ee','#a855f7'],abyss:['#38bdf8','#818cf8'],ice:['#38bdf8','#818cf8'],blood:['#f43f5e','#fb7185'],toxic:['#4ade80','#a3e635'],gold:['#f59e0b','#fbbf24'],amber:['#fb923c','#fbbf24'],sunset:['#fb923c','#f43f5e']};
  var saved=localStorage.getItem('phantom-theme-preset')||'matrix';
  var pal=presets[saved]||presets.matrix;
  document.documentElement.style.setProperty('--acc',pal[0]);
  document.documentElement.style.setProperty('--acc2',pal[1]);
  var c=document.getElementById('fx-matrix');
  if(!c) return;
  var ctx=c.getContext('2d');
  var glyphs='アイウエオカキクケコサシスセソタチツテトナニヌネノ0123456789ABCDEF<>{}[]/\\$#%&*+=';
  if(window.matchMedia&&window.matchMedia('(prefers-reduced-motion: reduce)').matches){ c.style.display='none'; return; }
  var fs=14,cols=0,drops=[],last=0,raf=0,dpr=1;
  function resize(){ dpr=Math.min(window.devicePixelRatio||1,2); c.width=Math.floor(innerWidth*dpr); c.height=Math.floor(innerHeight*dpr); c.style.width=innerWidth+'px'; c.style.height=innerHeight+'px'; ctx.setTransform(dpr,0,0,dpr,0,0); fs=innerWidth<700?12:14; cols=Math.ceil(innerWidth/fs); drops=[]; for(var i=0;i<cols;i++) drops.push(Math.random()*-70); }
  function draw(ts){ raf=0; if(!document.hidden){ if(ts-last>=55){ last=ts; var w=innerWidth,h=innerHeight; ctx.fillStyle='rgba(2,8,5,0.14)'; ctx.fillRect(0,0,w,h); ctx.font=fs+'px "JetBrains Mono",Consolas,ui-monospace,monospace'; for(var i=0;i<cols;i++){ var y=drops[i]*fs; if(y>0){ var ch=glyphs[(Math.random()*glyphs.length)|0]; ctx.fillStyle=Math.random()>0.975?'#eafff2':(Math.random()>0.45?pal[0]:pal[1]); ctx.globalAlpha=Math.random()>0.4?0.9:0.45; ctx.fillText(ch,i*fs,y); ctx.globalAlpha=1; } drops[i]++; if(y>h&&Math.random()>0.975) drops[i]=Math.random()*-30; } } raf=requestAnimationFrame(draw); } }
  function start(){ if(!raf){ resize(); raf=requestAnimationFrame(draw); } }
  window.addEventListener('resize',function(){ if(!raf) resize(); });
  document.addEventListener('visibilitychange',function(){ if(!document.hidden) start(); });
  start();
})();
</script>`

const authLogoSVG = `<svg viewBox="0 0 260 130" xmlns="http://www.w3.org/2000/svg"><defs><linearGradient id="b2g" x1="0%" y1="0%" x2="100%" y2="100%"><stop offset="0%" stop-color="#00ff88"/><stop offset="55%" stop-color="#22d3ee"/><stop offset="100%" stop-color="#7dffc0"/></linearGradient></defs><path d="M130 10 L232 78 L206 92 L158 84 L144 74 L132 88 L130 80 L128 88 L116 74 L102 84 L54 92 L28 78 Z" fill="url(#b2g)" opacity="0.95"/><path d="M130 18 L204 80 L150 74 L130 66 Z" fill="rgba(2,8,5,0.4)"/><circle cx="130" cy="54" r="3" fill="#e6fff0" opacity="0.9"/></svg>`

const authFieldForm = `<form method="POST" action="/login">
<div class="field"><label>Username</label><input type="text" name="username" autofocus required autocomplete="username" placeholder="operator"></div>
<div class="field"><label>Password</label><input type="password" name="password" required autocomplete="current-password" placeholder="••••••••"></div>
<div class="field"><label>2FA Code (if enabled)</label><input type="text" name="totp" inputmode="numeric" autocomplete="one-time-code" placeholder="6-digit code"></div>
<button type="submit" class="btn">Authenticate</button>
</form>`

const authLoginHead = `<!DOCTYPE html><html lang="en"><head>
<meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Phantom C2 — Login</title>
<style>` + authPageCSS + `</style></head><body>
` + authFXHTML + `
<div class="card wide">
  <div class="termbar"><span class="dots"><span></span><span></span><span></span></span><span class="path">root@phantom:~/c2 — secure shell</span><span>enc: aes-256-gcm</span></div>
  <div class="two-body">
    <div class="brandpane">
      <div class="mark">` + authLogoSVG + `</div>
      <h1>PHANTOM C2</h1>
      <p class="note">Command &amp; Control for authorized red team operations. Stealth. Precision. Control.</p>
      <div class="shell">
        <div><span class="prompt">root@phantom:~$</span> ./phantom --status</div>
        <div>[<span class="prompt">+</span>] tunnel: <span class="ok">encrypted</span></div>
        <div>[<span class="prompt">+</span>] operator console: <span class="ok">ready</span></div>
        <div><span class="prompt">root@phantom:~$</span> <span class="cursor"></span></div>
      </div>
    </div>
    <div class="inner" style="flex:1">
      <h2>Sign in</h2>
      <div class="sub">// authenticate to access the operations dashboard</div>
`

const authLoginFoot = `
      <div class="foot"><a href="/forgot">Forgot password?</a>·<a href="/signup">Create account</a></div>
    </div>
  </div>
</div>
` + authFXScript + `
</body></html>`

const loginPageHTML = authLoginHead + authFieldForm + authLoginFoot

const loginPageHTMLError = authLoginHead + `<div class="error" style="display:block">Invalid username or password</div>` + authFieldForm + authLoginFoot

const setupPageHTML = `<!DOCTYPE html><html lang="en"><head>
<meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Phantom C2 — First-Time User Account Setup</title>
<style>` + authPageCSS + `</style></head><body>
` + authFXHTML + `
<div class="card">
  <div class="termbar"><span class="dots"><span></span><span></span><span></span></span><span class="path">first-run — account setup</span><span>setup</span></div>
  <div class="inner">
    <h1>First-Time User Account Setup</h1>
    <div class="sub">// create the first user account for this Phantom C2 instance</div>
    <div class="error" id="err"></div>
    <div class="field"><label>Username</label><input id="username" autofocus required placeholder="operator"></div>
    <div class="field"><label>Email</label><input id="email" type="email" required placeholder="operator@example.com"></div>
    <div class="field"><label>Password</label><input id="password" type="password" required placeholder="••••••••"></div>
    <div class="field"><label>Confirm Password</label><input id="confirm" type="password" required placeholder="••••••••"></div>
    <button class="btn" onclick="doSetup()">Create Account</button>
  </div>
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
` + authFXScript + `
</body></html>`

const signupPageHTML = `<!DOCTYPE html><html lang="en"><head>
<meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Phantom C2 — Create Account</title>
<style>` + authPageCSS + `</style></head><body>
` + authFXHTML + `
<div class="card">
  <div class="termbar"><span class="dots"><span></span><span></span><span></span></span><span class="path">operator registration — new account</span><span>signup</span></div>
  <div class="inner">
    <h1>Create Account</h1>
    <div class="sub">// register a new Phantom C2 operator account</div>
    <div class="error" id="err"></div>
    <div class="field"><label>Username</label><input id="username" autofocus required placeholder="operator"></div>
    <div class="field"><label>Email</label><input id="email" type="email" required placeholder="operator@example.com"></div>
    <div class="field"><label>Password</label><input id="password" type="password" required placeholder="••••••••"></div>
    <div class="field"><label>Confirm Password</label><input id="confirm" type="password" required placeholder="••••••••"></div>
    <button class="btn" onclick="doSignup()">Create Account</button>
    <a class="back" href="/login">← back to sign in</a>
  </div>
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
` + authFXScript + `
</body></html>`
