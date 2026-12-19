package db

import (
	"database/sql"
	"time"
)

// User represents an operator account for the Web UI.
type User struct {
	ID          string
	Username    string
	PassHash    string
	Salt        string
	Role        string
	Email       string
	TOTPSecret  string
	TOTPEnabled bool
	CreatedAt   time.Time
	UpdatedAt   time.Time
	LastLogin   *time.Time
}

// InsertUser adds a new operator account.
func (db *Database) InsertUser(u *User) error {
	totpEnabled := 0
	if u.TOTPEnabled {
		totpEnabled = 1
	}
	_, err := db.conn.Exec(`
		INSERT INTO users (id, username, pass_hash, salt, role, email, totp_secret, totp_enabled, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		u.ID, u.Username, u.PassHash, u.Salt, u.Role, u.Email, u.TOTPSecret, totpEnabled, u.CreatedAt, u.UpdatedAt,
	)
	return err
}

// GetUserByUsername retrieves a user by username, or nil if not found.
func (db *Database) GetUserByUsername(username string) (*User, error) {
	u := &User{}
	var lastLogin sql.NullTime
	var totpEnabled int
	err := db.conn.QueryRow(`
		SELECT id, username, pass_hash, salt, role, email, totp_secret, totp_enabled, created_at, updated_at, last_login
		FROM users WHERE username = ?`, username).
		Scan(&u.ID, &u.Username, &u.PassHash, &u.Salt, &u.Role, &u.Email, &u.TOTPSecret, &totpEnabled, &u.CreatedAt, &u.UpdatedAt, &lastLogin)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	u.TOTPEnabled = totpEnabled != 0
	if lastLogin.Valid {
		t := lastLogin.Time
		u.LastLogin = &t
	}
	return u, nil
}

// GetUserByEmail retrieves a user by email address, or nil if not found.
func (db *Database) GetUserByEmail(email string) (*User, error) {
	u := &User{}
	var lastLogin sql.NullTime
	var totpEnabled int
	err := db.conn.QueryRow(`
		SELECT id, username, pass_hash, salt, role, email, totp_secret, totp_enabled, created_at, updated_at, last_login
		FROM users WHERE email = ?`, email).
		Scan(&u.ID, &u.Username, &u.PassHash, &u.Salt, &u.Role, &u.Email, &u.TOTPSecret, &totpEnabled, &u.CreatedAt, &u.UpdatedAt, &lastLogin)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	u.TOTPEnabled = totpEnabled != 0
	if lastLogin.Valid {
		t := lastLogin.Time
		u.LastLogin = &t
	}
	return u, nil
}

// ListUsers returns all operator accounts ordered by creation time.
func (db *Database) ListUsers() ([]*User, error) {
	rows, err := db.conn.Query(`
		SELECT id, username, pass_hash, salt, role, email, totp_secret, totp_enabled, created_at, updated_at, last_login
		FROM users ORDER BY created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var users []*User
	for rows.Next() {
		u := &User{}
		var lastLogin sql.NullTime
		var totpEnabled int
		if err := rows.Scan(&u.ID, &u.Username, &u.PassHash, &u.Salt, &u.Role, &u.Email, &u.TOTPSecret, &totpEnabled, &u.CreatedAt, &u.UpdatedAt, &lastLogin); err != nil {
			return nil, err
		}
		u.TOTPEnabled = totpEnabled != 0
		if lastLogin.Valid {
			t := lastLogin.Time
			u.LastLogin = &t
		}
		users = append(users, u)
	}
	return users, rows.Err()
}

// CountUsers returns the number of operator accounts.
func (db *Database) CountUsers() (int, error) {
	var n int
	err := db.conn.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&n)
	return n, err
}

// CountAdmins returns the number of users with the admin role.
func (db *Database) CountAdmins() (int, error) {
	var n int
	err := db.conn.QueryRow(`SELECT COUNT(*) FROM users WHERE role = 'admin'`).Scan(&n)
	return n, err
}

// DeleteUser removes a user by username.
func (db *Database) DeleteUser(username string) error {
	_, err := db.conn.Exec(`DELETE FROM users WHERE username = ?`, username)
	return err
}

// UpdateUserPassword replaces a user's password hash and salt.
func (db *Database) UpdateUserPassword(username, passHash, salt string) error {
	_, err := db.conn.Exec(`UPDATE users SET pass_hash = ?, salt = ?, updated_at = ? WHERE username = ?`,
		passHash, salt, time.Now(), username)
	return err
}

// UpdateUserEmail sets a user's email address.
func (db *Database) UpdateUserEmail(username, email string) error {
	_, err := db.conn.Exec(`UPDATE users SET email = ?, updated_at = ? WHERE username = ?`,
		email, time.Now(), username)
	return err
}

// UpdateUserTOTP sets a user's TOTP secret and enabled state.
func (db *Database) UpdateUserTOTP(username, secret string, enabled bool) error {
	enabledInt := 0
	if enabled {
		enabledInt = 1
	}
	_, err := db.conn.Exec(`UPDATE users SET totp_secret = ?, totp_enabled = ?, updated_at = ? WHERE username = ?`,
		secret, enabledInt, time.Now(), username)
	return err
}

// TouchUserLogin records a successful login time.
func (db *Database) TouchUserLogin(username string) error {
	_, err := db.conn.Exec(`UPDATE users SET last_login = ? WHERE username = ?`, time.Now(), username)
	return err
}
