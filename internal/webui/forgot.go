package webui

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"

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
		Username string `json:"username"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	req.Username = strings.TrimSpace(req.Username)

	if req.Username == "" {
		writeJSON(w, map[string]string{"status": "ok"})
		return
	}

	token, err := wa.CreatePasswordReset(req.Username)
	if err != nil {
		writeJSON(w, map[string]string{"error": err.Error()})
		return
	}
	if token == "" {
		// Unknown user — respond identically to success to avoid enumeration.
		writeJSON(w, map[string]string{"status": "ok"})
		return
	}

	// Deliver the one-time link out-of-band: the server console/log. This is
	// the operator's trusted channel (there is no SMTP/email in this project).
	log.Printf("[password-reset] user=%q reset link: %s", req.Username, resetURL(r, token))
	audit.Add("system", "", "password reset request", req.Username)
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

func resetURL(r *http.Request, token string) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return scheme + "://" + r.Host + "/reset?token=" + token
}

const forgotPageHTML = `<!DOCTYPE html><html><head>
<meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Phantom C2 — Forgot Password</title>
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
.msg{display:none;background:rgba(52,211,153,0.12);color:#34d399;border:1px solid rgba(52,211,153,0.3);padding:11px;border-radius:10px;margin-bottom:16px;font-size:13px}
.err{display:none;background:rgba(244,63,94,0.12);color:#f43f5e;border:1px solid rgba(244,63,94,0.3);padding:11px;border-radius:10px;margin-bottom:16px;font-size:13px}
.back{display:block;text-align:center;margin-top:20px;font-size:12px;color:#8b96b5;text-decoration:none}
.back:hover{color:#c4b5fd}
</style></head><body>
<div class="bg"></div>
<div class="card">
<h1>Forgot Password</h1>
<div class="sub">Enter your username to request a reset link.</div>
<div class="msg" id="msg"></div>
<div class="err" id="err"></div>
<div class="field"><label>Username</label><input id="username" autofocus required></div>
<button class="btn" onclick="doForgot()">Request Reset</button>
<a class="back" href="/login">Back to sign in</a>
</div>
<script>
async function doForgot(){
  const username = document.getElementById('username').value.trim();
  const msg = document.getElementById('msg');
  const err = document.getElementById('err');
  msg.style.display = 'none'; err.style.display = 'none';
  if (!username) { err.textContent = 'Username is required'; err.style.display = 'block'; return; }
  const resp = await fetch('/api/forgot', {method:'POST', headers:{'Content-Type':'application/json'}, body:JSON.stringify({username})});
  const data = await resp.json();
  if (data.error) { err.textContent = data.error; err.style.display = 'block'; return; }
  msg.textContent = 'If an account exists for that username, a reset link has been generated. Check the server console/log for the link.';
  msg.style.display = 'block';
}
</script>
</body></html>`

const resetPageHTML = `<!DOCTYPE html><html><head>
<meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Phantom C2 — Reset Password</title>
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
.err{display:none;background:rgba(244,63,94,0.12);color:#f43f5e;border:1px solid rgba(244,63,94,0.3);padding:11px;border-radius:10px;margin-bottom:16px;font-size:13px}
</style></head><body>
<div class="bg"></div>
<div class="card">
<h1>Reset Password</h1>
<div class="sub">Set a new password for your account.</div>
<div class="err" id="err"></div>
<div class="field"><label>New Password</label><input id="password" type="password" required></div>
<div class="field"><label>Confirm Password</label><input id="confirm" type="password" required></div>
<button class="btn" onclick="doReset()">Reset Password</button>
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
</body></html>`

const resetInvalidHTML = `<!DOCTYPE html><html><head>
<meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Phantom C2 — Reset Link Invalid</title>
<style>*{margin:0;padding:0;box-sizing:border-box}
body{min-height:100vh;display:flex;align-items:center;justify-content:center;background:#05070f;font-family:'Segoe UI',system-ui,-apple-system,sans-serif;color:#eef1f8;padding:20px}
.card{width:100%;max-width:440px;border-radius:20px;box-shadow:0 24px 80px rgba(0,0,0,0.6);border:1px solid #1c2440;background:rgba(14,20,36,0.92);padding:40px;text-align:center}
h1{font-size:22px;font-weight:800;margin-bottom:12px}
p{color:#8b96b5;font-size:13px;line-height:1.6;margin-bottom:20px}
a{color:#8b5cf6;font-size:13px;text-decoration:none}
a:hover{color:#c4b5fd}
</style></head><body>
<div class="card">
<h1>Invalid or Expired Link</h1>
<p>This password reset link is invalid or has expired. Please request a new one.</p>
<a href="/forgot">Request a new reset link</a>
</div>
</body></html>`
