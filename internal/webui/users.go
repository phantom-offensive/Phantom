package webui

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/phantom-c2/phantom/internal/audit"
)

// userInfo is the JSON shape returned by the user list endpoint.
type userInfo struct {
	Username  string `json:"username"`
	Role      string `json:"role"`
	Email     string `json:"email"`
	CreatedAt string `json:"created_at"`
	LastLogin string `json:"last_login"`
}

// operator returns the username of the authenticated session, or "unknown".
func (w *WebUI) operator(r *http.Request) string {
	if s := w.auth.ValidateRequest(r); s != nil {
		return s.Username
	}
	return "unknown"
}

// handleUsers dispatches GET (list) and POST (create) for /api/users.
func (w *WebUI) handleUsers(rw http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		w.handleListUsers(rw, r)
	case http.MethodPost:
		w.handleCreateUser(rw, r)
	default:
		http.Error(rw, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (w *WebUI) handleListUsers(rw http.ResponseWriter, r *http.Request) {
	users, err := w.auth.ListUsers()
	if err != nil {
		writeJSON(rw, map[string]string{"error": err.Error()})
		return
	}

	out := make([]userInfo, 0, len(users))
	for _, u := range users {
		ui := userInfo{
			Username:  u.Username,
			Role:      u.Role,
			Email:     u.Email,
			CreatedAt: u.CreatedAt.Format("2006-01-02 15:04"),
		}
		if u.LastLogin != nil {
			ui.LastLogin = u.LastLogin.Format("2006-01-02 15:04")
		}
		out = append(out, ui)
	}
	writeJSON(rw, out)
}

func (w *WebUI) handleCreateUser(rw http.ResponseWriter, r *http.Request) {
	var req struct {
		Username string `json:"username"`
		Email    string `json:"email"`
		Password string `json:"password"`
		Role     string `json:"role"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(rw, map[string]string{"error": "invalid JSON"})
		return
	}
	if err := w.auth.CreateUser(req.Username, req.Email, req.Password, req.Role); err != nil {
		writeJSON(rw, map[string]string{"error": err.Error()})
		return
	}
	audit.Add(w.operator(r), "", "user create", req.Username+" ("+req.Role+")")
	writeJSON(rw, map[string]string{"status": "created"})
}

func (w *WebUI) handleUserDelete(rw http.ResponseWriter, r *http.Request) {
	var req struct {
		Username string `json:"username"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(rw, map[string]string{"error": "invalid JSON"})
		return
	}
	req.Username = strings.TrimSpace(req.Username)
	actor := w.operator(r)

	if req.Username == actor {
		writeJSON(rw, map[string]string{"error": "cannot delete your own account"})
		return
	}

	users, err := w.auth.ListUsers()
	if err != nil {
		writeJSON(rw, map[string]string{"error": err.Error()})
		return
	}
	targetRole := ""
	for _, u := range users {
		if u.Username == req.Username {
			targetRole = u.Role
			break
		}
	}
	if targetRole == "" {
		writeJSON(rw, map[string]string{"error": "user not found"})
		return
	}
	if targetRole == "admin" && w.auth.CountAdmins() <= 1 {
		writeJSON(rw, map[string]string{"error": "cannot delete the last admin"})
		return
	}

	if err := w.auth.DeleteUser(req.Username); err != nil {
		writeJSON(rw, map[string]string{"error": err.Error()})
		return
	}
	audit.Add(actor, "", "user delete", req.Username)
	writeJSON(rw, map[string]string{"status": "deleted"})
}

func (w *WebUI) handleUserReset(rw http.ResponseWriter, r *http.Request) {
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(rw, map[string]string{"error": "invalid JSON"})
		return
	}
	if err := w.auth.ResetPassword(req.Username, req.Password); err != nil {
		writeJSON(rw, map[string]string{"error": err.Error()})
		return
	}
	audit.Add(w.operator(r), "", "user reset-password", req.Username)
	writeJSON(rw, map[string]string{"status": "reset"})
}

func (w *WebUI) handleUserEmail(rw http.ResponseWriter, r *http.Request) {
	var req struct {
		Username string `json:"username"`
		Email    string `json:"email"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(rw, map[string]string{"error": "invalid JSON"})
		return
	}
	if err := w.auth.SetUserEmail(req.Username, req.Email); err != nil {
		writeJSON(rw, map[string]string{"error": err.Error()})
		return
	}
	audit.Add(w.operator(r), "", "user set-email", req.Username)
	writeJSON(rw, map[string]string{"status": "updated"})
}
