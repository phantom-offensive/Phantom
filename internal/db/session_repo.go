package db

import "time"

// SaveAgentSession stores an encrypted session key for an agent so active
// sessions survive server restarts.
func (db *Database) SaveAgentSession(agentID string, wrappedKey []byte) error {
	_, err := db.conn.Exec(`
		INSERT INTO agent_sessions (agent_id, wrapped_key, updated_at)
		VALUES (?, ?, ?)
		ON CONFLICT(agent_id) DO UPDATE SET
			wrapped_key = excluded.wrapped_key,
			updated_at = excluded.updated_at`,
		agentID, wrappedKey, time.Now())
	return err
}

// LoadAgentSessions returns all persisted wrapped session keys keyed by agent ID.
func (db *Database) LoadAgentSessions() (map[string][]byte, error) {
	rows, err := db.conn.Query(`SELECT agent_id, wrapped_key FROM agent_sessions`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make(map[string][]byte)
	for rows.Next() {
		var agentID string
		var wrapped []byte
		if err := rows.Scan(&agentID, &wrapped); err != nil {
			return nil, err
		}
		out[agentID] = wrapped
	}
	return out, rows.Err()
}

// DeleteAgentSession removes a persisted session key.
func (db *Database) DeleteAgentSession(agentID string) error {
	_, err := db.conn.Exec(`DELETE FROM agent_sessions WHERE agent_id = ?`, agentID)
	return err
}
