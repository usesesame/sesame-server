package maildir

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"usesesame.app/backend/internal/pgpcheck"
)

var ErrKeyPinsChanged = errors.New("saved mail keys changed since they were read")

type KeyPins struct {
	Version int64   `json:"version"`
	Sealed  *string `json:"sealed"`
}

func (s *Service) GetKeyPins(ctx context.Context, accountID string) (KeyPins, error) {
	mailboxID, err := s.mailboxIDForActiveAccount(ctx, accountID)
	if err != nil {
		return KeyPins{}, err
	}
	var pins KeyPins
	var sealed string
	err = s.db.QueryRowContext(ctx, `SELECT sealed, version FROM sesame_mail_key_pins WHERE mailbox_id = $1`, mailboxID).Scan(&sealed, &pins.Version)
	if errors.Is(err, sql.ErrNoRows) {
		return KeyPins{Version: 0}, nil
	}
	if err != nil {
		return KeyPins{}, fmt.Errorf("load mail key pins: %w", err)
	}
	pins.Sealed = &sealed
	return pins, nil
}

func (s *Service) PutKeyPins(ctx context.Context, accountID string, version int64, sealed string) (KeyPins, error) {
	if version < 0 || pgpcheck.ValidateEncryptedMessage(sealed) != nil {
		return KeyPins{}, ErrInvalidInput
	}
	mailboxID, err := s.mailboxIDForActiveAccount(ctx, accountID)
	if err != nil {
		return KeyPins{}, err
	}
	saved := KeyPins{Sealed: &sealed}
	if version == 0 {
		err = s.db.QueryRowContext(ctx, `
			INSERT INTO sesame_mail_key_pins (mailbox_id, sealed, version, updated_at)
			VALUES ($1, $2, 1, $3)
			ON CONFLICT (mailbox_id) DO NOTHING
			RETURNING version
		`, mailboxID, sealed, s.now()).Scan(&saved.Version)
	} else {
		err = s.db.QueryRowContext(ctx, `
			UPDATE sesame_mail_key_pins
			SET sealed = $2, version = version + 1, updated_at = $4
			WHERE mailbox_id = $1 AND version = $3
			RETURNING version
		`, mailboxID, sealed, version, s.now()).Scan(&saved.Version)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return KeyPins{}, ErrKeyPinsChanged
	}
	if err != nil {
		return KeyPins{}, fmt.Errorf("save mail key pins: %w", err)
	}
	return saved, nil
}
