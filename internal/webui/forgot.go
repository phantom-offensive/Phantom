package webui

import (
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/phantom-c2/phantom/internal/audit"
)

// HandleForgot serves the "forgot password" request page.
func (wa *WebAuth) HandleForgot(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html")
	fmt.Fprint(w, forgotPageHTML)
}

// HandleForgotSubmit processes a password reset request.
func (wa *WebAuth) HandleForgotSubmit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST required", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Identifier string `json:"identifier"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)

	if err := wa.RequestPasswordReset(req.Identifier, requestBaseURL(r)); err != nil {
		writeJSON(w, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, map[string]string{"status": "ok"})
}

// HandleReset serves the "set a new password" page for a valid token.
func (wa *WebAuth) HandleReset(w http.ResponseWriter, r *http.Request) {
	token := r.URL.Query().Get("token")
	w.Header().Set("Content-Type", "text/html")
	if !wa.ResetTokenValid(token) {
		fmt.Fprint(w, resetInvalidHTML)
		return
	}
	fmt.Fprint(w, resetPageHTML)
}

// HandleResetSubmit completes a password reset.
func (wa *WebAuth) HandleResetSubmit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST required", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Token       string `json:"token"`
		NewPassword string `json:"new_password"`
		Confirm     string `json:"confirm"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)

	if req.NewPassword != req.Confirm {
		writeJSON(w, map[string]string{"error": "passwords do not match"})
		return
	}
	if err := wa.CompletePasswordReset(req.Token, req.NewPassword); err != nil {
		writeJSON(w, map[string]string{"error": err.Error()})
		return
	}
	audit.Add("system", "", "password reset complete", "")
	writeJSON(w, map[string]string{"status": "ok"})
}

func requestBaseURL(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

const forgotPageHTML = `<!DOCTYPE html><html lang="en"><head>
<meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Phantom C2 — Forgot Password</title>
<style>` + authPageCSS + `</style></head><body>
` + authFXHTML + `
<div class="card">
  <div class="termbar"><span class="dots"><span></span><span></span><span></span></span><span class="path">password reset — request link</span><span>recovery</span></div>
  <div class="inner">
    <h1>Forgot Password</h1>
    <div class="sub">// enter your email address or username to request a reset link</div>
    <div class="msg" id="msg"></div>
    <div class="err" id="err"></div>
    <div class="field"><label>Email or Username</label><input id="identifier" autofocus required placeholder="operator or operator@example.com"></div>
    <button class="btn" onclick="doForgot()">Request Reset</button>
    <a class="back" href="/login">← back to sign in</a>
  </div>
</div>
<script>
async function doForgot(){
  const identifier = document.getElementById('identifier').value.trim();
  const msg = document.getElementById('msg');
  const err = document.getElementById('err');
  msg.style.display = 'none'; err.style.display = 'none';
  if (!identifier) { err.textContent = 'Email or username is required'; err.style.display = 'block'; return; }
  const resp = await fetch('/api/forgot', {method:'POST', headers:{'Content-Type':'application/json'}, body:JSON.stringify({identifier})});
  const data = await resp.json();
  if (data.error) { err.textContent = data.error; err.style.display = 'block'; return; }
  msg.textContent = 'If an account exists, a password reset link has been sent to the email address on file.';
  msg.style.display = 'block';
}
</script>
` + authFXScript + `
</body></html>`

const resetPageHTML = `<!DOCTYPE html><html lang="en"><head>
<meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Phantom C2 — Reset Password</title>
<style>` + authPageCSS + `</style></head><body>
` + authFXHTML + `
<div class="card">
  <div class="termbar"><span class="dots"><span></span><span></span><span></span></span><span class="path">password reset — new credentials</span><span>recovery</span></div>
  <div class="inner">
    <h1>Reset Password</h1>
    <div class="sub">// set a new password for your account</div>
    <div class="err" id="err"></div>
    <div class="field"><label>New Password</label><input id="password" type="password" required placeholder="••••••••"></div>
    <div class="field"><label>Confirm Password</label><input id="confirm" type="password" required placeholder="••••••••"></div>
    <button class="btn" onclick="doReset()">Reset Password</button>
  </div>
</div>
<script>
async function doReset(){
  const token = new URLSearchParams(window.location.search).get('token') || '';
  const password = document.getElementById('password').value;
  const confirm = document.getElementById('confirm').value;
  const err = document.getElementById('err');
  err.style.display = 'none';
  if (password !== confirm) { err.textContent = 'Passwords do not match'; err.style.display = 'block'; return; }
  const resp = await fetch('/api/reset', {method:'POST', headers:{'Content-Type':'application/json'}, body:JSON.stringify({token, new_password:password, confirm})});
  const data = await resp.json();
  if (data.error) { err.textContent = data.error; err.style.display = 'block'; return; }
  window.location.href = '/login';
}
</script>
` + authFXScript + `
</body></html>`

const resetInvalidHTML = `<!DOCTYPE html><html lang="en"><head>
<meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Phantom C2 — Reset Link Invalid</title>
<style>` + authPageCSS + `</style></head><body>
` + authFXHTML + `
<div class="card center">
  <div class="termbar"><span class="dots"><span></span><span></span><span></span></span><span class="path">reset link — invalid</span><span>recovery</span></div>
  <div class="inner">
    <h1>Invalid or Expired Link</h1>
    <p class="note" style="margin-bottom:20px">This password reset link is invalid or has expired. Please request a new one.</p>
    <a href="/forgot" style="font-family:var(--mono);font-size:13px">→ request a new reset link</a>
  </div>
</div>
` + authFXScript + `
</body></html>`
