package maildir

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

const (
	RemoteImagesAsk   = "ask"
	RemoteImagesNever = "never"
)

var ErrPreferencesChanged = errors.New("mail preferences changed since they were read")

type Preferences struct {
	RemoteImages string `json:"remoteImages"`
	SummaryCards bool   `json:"summaryCards"`
	Version      int64  `json:"version"`
}

func DefaultPreferences() Preferences {
	return Preferences{RemoteImages: RemoteImagesAsk, SummaryCards: true, Version: 0}
}

func (s *Service) mailboxIDForActiveAccount(ctx context.Context, accountID string) (string, error) {
	state, err := s.loadAccountState(ctx, s.db, accountID, s.now())
	if err != nil {
		return "", err
	}
	if state.Suspended {
		return "", ErrAccountSuspended
	}
	var mailboxID string
	err = s.db.QueryRowContext(ctx, `SELECT id FROM sesame_mail_mailboxes WHERE account_id = $1`, accountID).Scan(&mailboxID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("lookup mailbox for preferences: %w", err)
	}
	return mailboxID, nil
}

func (s *Service) GetPreferences(ctx context.Context, accountID string) (Preferences, error) {
	mailboxID, err := s.mailboxIDForActiveAccount(ctx, accountID)
	if err != nil {
		return Preferences{}, err
	}
	prefs := DefaultPreferences()
	err = s.db.QueryRowContext(ctx, `
		SELECT remote_images, summary_cards, version
		FROM sesame_mail_preferences
		WHERE mailbox_id = $1
	`, mailboxID).Scan(&prefs.RemoteImages, &prefs.SummaryCards, &prefs.Version)
	if errors.Is(err, sql.ErrNoRows) {
		return DefaultPreferences(), nil
	}
	if err != nil {
		return Preferences{}, fmt.Errorf("load mail preferences: %w", err)
	}
	return prefs, nil
}

func (s *Service) UpdatePreferences(ctx context.Context, accountID string, next Preferences) (Preferences, error) {
	if next.RemoteImages != RemoteImagesAsk && next.RemoteImages != RemoteImagesNever {
		return Preferences{}, ErrInvalidInput
	}
	if next.Version < 0 {
		return Preferences{}, ErrInvalidInput
	}
	mailboxID, err := s.mailboxIDForActiveAccount(ctx, accountID)
	if err != nil {
		return Preferences{}, err
	}
	saved := Preferences{RemoteImages: next.RemoteImages, SummaryCards: next.SummaryCards}
	if next.Version == 0 {
		err = s.db.QueryRowContext(ctx, `
			INSERT INTO sesame_mail_preferences (mailbox_id, remote_images, summary_cards, version, updated_at)
			VALUES ($1, $2, $3, 1, $4)
			ON CONFLICT (mailbox_id) DO NOTHING
			RETURNING version
		`, mailboxID, next.RemoteImages, next.SummaryCards, s.now()).Scan(&saved.Version)
	} else {
		err = s.db.QueryRowContext(ctx, `
			UPDATE sesame_mail_preferences
			SET remote_images = $2, summary_cards = $3, version = version + 1, updated_at = $5
			WHERE mailbox_id = $1 AND version = $4
			RETURNING version
		`, mailboxID, next.RemoteImages, next.SummaryCards, next.Version, s.now()).Scan(&saved.Version)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return Preferences{}, ErrPreferencesChanged
	}
	if err != nil {
		return Preferences{}, fmt.Errorf("save mail preferences: %w", err)
	}
	return saved, nil
}

func (s *Service) HasMailbox(ctx context.Context, accountID string) (bool, error) {
	var exists bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM sesame_mail_mailboxes WHERE account_id = $1)`, accountID).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("check mailbox: %w", err)
	}
	return exists, nil
}
