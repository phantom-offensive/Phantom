package db

import (
	"database/sql"
	"time"
)

// PasswordReset represents a single-use password reset token.
type PasswordReset struct {
	TokenHash string
	Username  string
	ExpiresAt time.Time
	Used      bool
}

// InsertPasswordReset stores a hashed reset token.
func (db *Database) InsertPasswordReset(tokenHash, username string, expiresAt time.Time) error {
	_, err := db.conn.Exec(`INSERT INTO password_resets (token_hash, username, expires_at) VALUES (?, ?, ?)`,
		tokenHash, username, expiresAt)
	return err
}

// GetPasswordReset retrieves a reset record by token hash, or nil if not found.
func (db *Database) GetPasswordReset(tokenHash string) (*PasswordReset, error) {
	p := &PasswordReset{}
	var used int
	err := db.conn.QueryRow(`SELECT token_hash, username, expires_at, used FROM password_resets WHERE token_hash = ?`, tokenHash).
		Scan(&p.TokenHash, &p.Username, &p.ExpiresAt, &used)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	p.Used = used != 0
	return p, nil
}

// MarkPasswordResetUsed marks a reset token as consumed.
func (db *Database) MarkPasswordResetUsed(tokenHash string) error {
	_, err := db.conn.Exec(`UPDATE password_resets SET used = 1 WHERE token_hash = ?`, tokenHash)
	return err
}

// DeletePasswordResetsForUser removes all pending reset tokens for a user.
func (db *Database) DeletePasswordResetsForUser(username string) error {
	_, err := db.conn.Exec(`DELETE FROM password_resets WHERE username = ?`, username)
	return err
}
