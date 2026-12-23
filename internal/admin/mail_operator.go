package admin

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

type MailOperator struct {
	store Store
	actor Account
}

func NewMailOperator(db *sql.DB) *MailOperator {
	return &MailOperator{
		store: Store{db: db},
		actor: Account{Email: "local-mail-operator"},
	}
}

func (op *MailOperator) Invite(ctx context.Context) (string, error) {
	return op.store.CreateBetaInvite(ctx, op.actor, "", time.Now().UTC().Add(24*time.Hour), "")
}

func (op *MailOperator) Pending(ctx context.Context, page int) ([]PendingInvite, bool, error) {
	return op.store.PendingInvites(ctx, page, 50)
}

func (op *MailOperator) Revoke(ctx context.Context, reference string) error {
	return op.store.RevokeBetaInvite(ctx, op.actor, reference, "")
}

func (op *MailOperator) SignOut(ctx context.Context, username string) error {
	var id string
	err := op.store.db.QueryRowContext(ctx, "SELECT id FROM sesame_accounts WHERE username = $1", username).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	return op.store.RevokeUserSessions(ctx, op.actor, id, "")
}
