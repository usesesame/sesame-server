package maildir

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"usesesame.app/backend/internal/pgpcheck"
)

var (
	ErrKeyBackupChanged     = errors.New("mail key backup changed since it was read")
	ErrKeyBackupOtherKey    = errors.New("mail key backup is not for the published key")
	ErrKeyBackupNotAccepted = errors.New("mail key backup is not sealed as required")
)

type KeyBackup struct {
	Version     int64   `json:"version"`
	Fingerprint *string `json:"fingerprint"`
	Sealed      *string `json:"sealed"`
}

func (s *Service) GetKeyBackup(ctx context.Context, accountID string) (KeyBackup, error) {
	mailboxID, err := s.mailboxIDForActiveAccount(ctx, accountID)
	if err != nil {
		return KeyBackup{}, err
	}
	var backup KeyBackup
	err = s.db.QueryRowContext(ctx, `
		SELECT version, fingerprint, sealed FROM sesame_mail_key_backups WHERE mailbox_id = $1
	`, mailboxID).Scan(&backup.Version, &backup.Fingerprint, &backup.Sealed)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return KeyBackup{}, fmt.Errorf("load mail key backup: %w", err)
	}
	return backup, nil
}

func (s *Service) PutKeyBackup(ctx context.Context, accountID string, version int64, fingerprint, sealed string) (KeyBackup, error) {
	if version < 0 {
		return KeyBackup{}, ErrInvalidInput
	}
	if pgpcheck.ValidatePassphraseSealedKey(sealed) != nil {
		return KeyBackup{}, ErrKeyBackupNotAccepted
	}
	return s.writeKeyBackup(ctx, accountID, version, func(published string) (*string, *string, error) {
		if published == "" || fingerprint != published {
			return nil, nil, ErrKeyBackupOtherKey
		}
		return &fingerprint, &sealed, nil
	})
}

func (s *Service) RemoveKeyBackup(ctx context.Context, accountID string, version int64) (KeyBackup, error) {
	if version < 1 {
		return KeyBackup{}, ErrInvalidInput
	}
	return s.writeKeyBackup(ctx, accountID, version, func(string) (*string, *string, error) {
		return nil, nil, nil
	})
}

func (s *Service) writeKeyBackup(ctx context.Context, accountID string, version int64, content func(published string) (*string, *string, error)) (KeyBackup, error) {
	if _, err := s.mailboxIDForActiveAccount(ctx, accountID); err != nil {
		return KeyBackup{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return KeyBackup{}, fmt.Errorf("begin mail key backup: %w", err)
	}
	defer tx.Rollback()

	var mailboxID string
	var published sql.NullString
	err = tx.QueryRowContext(ctx, `
		SELECT id, pgp_fingerprint FROM sesame_mail_mailboxes WHERE account_id = $1 FOR UPDATE
	`, accountID).Scan(&mailboxID, &published)
	if errors.Is(err, sql.ErrNoRows) {
		return KeyBackup{}, ErrNotFound
	}
	if err != nil {
		return KeyBackup{}, fmt.Errorf("lock mailbox for key backup: %w", err)
	}
	fingerprint, sealed, err := content(published.String)
	if err != nil {
		return KeyBackup{}, err
	}
	saved := KeyBackup{Fingerprint: fingerprint, Sealed: sealed}
	if version == 0 {
		err = tx.QueryRowContext(ctx, `
			INSERT INTO sesame_mail_key_backups (mailbox_id, fingerprint, sealed, version, updated_at)
			VALUES ($1, $2, $3, 1, $4)
			ON CONFLICT (mailbox_id) DO NOTHING
			RETURNING version
		`, mailboxID, fingerprint, sealed, s.now()).Scan(&saved.Version)
	} else {
		err = tx.QueryRowContext(ctx, `
			UPDATE sesame_mail_key_backups
			SET fingerprint = $2, sealed = $3, version = version + 1, updated_at = $5
			WHERE mailbox_id = $1 AND version = $4
			RETURNING version
		`, mailboxID, fingerprint, sealed, version, s.now()).Scan(&saved.Version)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return KeyBackup{}, ErrKeyBackupChanged
	}
	if err != nil {
		return KeyBackup{}, fmt.Errorf("save mail key backup: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return KeyBackup{}, fmt.Errorf("commit mail key backup: %w", err)
	}
	return saved, nil
}

func dropOtherKeyBackup(ctx context.Context, tx *sql.Tx, mailboxID, published string, now time.Time) error {
	_, err := tx.ExecContext(ctx, `
		UPDATE sesame_mail_key_backups
		SET fingerprint = NULL, sealed = NULL, version = version + 1, updated_at = $3
		WHERE mailbox_id = $1 AND fingerprint <> $2
	`, mailboxID, published, now)
	if err != nil {
		return fmt.Errorf("remove backup of the replaced key: %w", err)
	}
	return nil
}
