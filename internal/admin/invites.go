package admin

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"time"
)

func InviteReference(hash []byte) string {
	ref := sha256.Sum256(hash)
	return hex.EncodeToString(ref[:])
}

type PendingInvite struct {
	ID        string    `json:"id"`
	CreatedAt time.Time `json:"createdAt"`
	ExpiresAt time.Time `json:"expiresAt"`
	Bound     bool      `json:"bound"`
}

const pendingInvite = "max_uses = 1 AND uses = 0 AND revoked_at IS NULL AND expires_at > statement_timestamp()"

func (s *Store) PendingInvites(ctx context.Context, page, size int) ([]PendingInvite, bool, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT encode(sha256(code_hash), 'hex') AS id, created_at, expires_at, email IS NOT NULL
		FROM sesame_beta_invites WHERE `+pendingInvite+`
		ORDER BY created_at DESC, id LIMIT $1 OFFSET $2`, size+1, (page-1)*size)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	items := make([]PendingInvite, 0, size)
	for rows.Next() {
		var item PendingInvite
		if err := rows.Scan(&item.ID, &item.CreatedAt, &item.ExpiresAt, &item.Bound); err != nil {
			return nil, false, err
		}
		if len(items) == size {
			return items, true, nil
		}
		items = append(items, item)
	}
	return items, false, rows.Err()
}

func (s *Store) RevokeBetaInvite(ctx context.Context, actor Account, id, ipHash string) error {
	return s.mutate(ctx, actor, "user.invite.revoke", "invite", id, ipHash, map[string]any{"revoked": true}, func(tx *sql.Tx) error {
		var hash []byte
		err := tx.QueryRowContext(ctx, `
			SELECT code_hash FROM sesame_beta_invites
			WHERE `+pendingInvite+` AND encode(sha256(code_hash), 'hex') = $1 FOR UPDATE`, id).Scan(&hash)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		return affected(tx.ExecContext(ctx, `
			UPDATE sesame_beta_invites SET revoked_at = statement_timestamp()
			WHERE code_hash = $1 AND `+pendingInvite, hash))
	})
}
