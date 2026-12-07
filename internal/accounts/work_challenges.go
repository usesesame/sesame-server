package accounts

import (
	"context"
	"errors"
	"time"
)

var ErrWorkChallengeSpent = errors.New("work challenge already used")

func (s *PostgresStore) SpendWorkChallenge(ctx context.Context, digest []byte, expiresAt time.Time) error {
	if len(digest) != 32 {
		return errors.New("invalid work challenge digest")
	}
	result, err := s.db.ExecContext(ctx, `
		INSERT INTO sesame_spent_work_challenges (digest, expires_at)
		VALUES ($1, $2)
		ON CONFLICT (digest) DO NOTHING
	`, digest, expiresAt.UTC())
	if err != nil {
		return err
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rows != 1 {
		return ErrWorkChallengeSpent
	}
	return nil
}
