package maildir

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"time"
)

const (
	MaxLeftoverAddresses = 500
	deletionPageSize     = 10
)

var deletionIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{16,128}$`)

type Deletion struct {
	ID        string    `json:"id"`
	Address   string    `json:"address"`
	Aliases   []string  `json:"aliases"`
	DeletedAt time.Time `json:"deletedAt"`
}

type DeletionPage struct {
	Deletions []Deletion `json:"deletions"`
	Withheld  int        `json:"withheld"`
}

type Leftovers struct {
	Leftover int `json:"leftover"`
	Waiting  int `json:"waiting"`
}

func (s *Service) ListDeletions(ctx context.Context, after string) (DeletionPage, error) {
	if after != "" && !deletionIDPattern.MatchString(after) {
		return DeletionPage{}, ErrInvalidInput
	}
	page := DeletionPage{Deletions: []Deletion{}}
	if err := s.db.QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM sesame_mail_deletions deletion
		WHERE EXISTS (SELECT 1 FROM sesame_mail_aliases alias WHERE alias.address = deletion.address)
		   OR EXISTS (SELECT 1 FROM sesame_mail_mailboxes mailbox WHERE mailbox.primary_address = deletion.address)
	`).Scan(&page.Withheld); err != nil {
		return DeletionPage{}, fmt.Errorf("count withheld mail deletions: %w", err)
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT deletion.id, deletion.address, array_to_json(deletion.aliases), deletion.deleted_at
		FROM sesame_mail_deletions deletion
		WHERE deletion.id > $1
		  AND NOT EXISTS (SELECT 1 FROM sesame_mail_aliases alias WHERE alias.address = deletion.address)
		  AND NOT EXISTS (SELECT 1 FROM sesame_mail_mailboxes mailbox WHERE mailbox.primary_address = deletion.address)
		ORDER BY deletion.id
		LIMIT $2
	`, after, deletionPageSize)
	if err != nil {
		return DeletionPage{}, fmt.Errorf("list mail deletions: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var deletion Deletion
		var aliases []byte
		if err := rows.Scan(&deletion.ID, &deletion.Address, &aliases, &deletion.DeletedAt); err != nil {
			return DeletionPage{}, fmt.Errorf("scan mail deletion: %w", err)
		}
		if err := json.Unmarshal(aliases, &deletion.Aliases); err != nil {
			return DeletionPage{}, fmt.Errorf("read mail deletion aliases: %w", err)
		}
		deletion.DeletedAt = deletion.DeletedAt.UTC()
		page.Deletions = append(page.Deletions, deletion)
	}
	if err := rows.Err(); err != nil {
		return DeletionPage{}, fmt.Errorf("read mail deletions: %w", err)
	}
	return page, nil
}

func (s *Service) ForgetDeletion(ctx context.Context, id string) error {
	if !deletionIDPattern.MatchString(id) {
		return ErrInvalidInput
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM sesame_mail_deletions WHERE id = $1`, id); err != nil {
		return fmt.Errorf("forget mail deletion: %w", err)
	}
	return nil
}

func (s *Service) CountLeftovers(ctx context.Context, addresses []string) (Leftovers, error) {
	if len(addresses) > MaxLeftoverAddresses {
		return Leftovers{}, ErrInvalidInput
	}
	normalized := make([]string, 0, len(addresses))
	for _, address := range addresses {
		clean := normalizeEmailAddress(address)
		if clean == "" {
			return Leftovers{}, ErrInvalidInput
		}
		normalized = append(normalized, clean)
	}
	list, err := json.Marshal(normalized)
	if err != nil {
		return Leftovers{}, fmt.Errorf("encode mailbox addresses: %w", err)
	}
	var counts Leftovers
	if err := s.db.QueryRowContext(ctx, `
		SELECT COUNT(*) FILTER (WHERE NOT waiting), COUNT(*) FILTER (WHERE waiting)
		FROM (
			SELECT EXISTS (SELECT 1 FROM sesame_mail_deletions deletion WHERE deletion.address = listed.address) AS waiting
			FROM (SELECT DISTINCT value AS address FROM jsonb_array_elements_text($1::jsonb)) listed
			WHERE NOT EXISTS (SELECT 1 FROM sesame_mail_mailboxes mailbox WHERE mailbox.primary_address = listed.address)
		) gone
	`, string(list)).Scan(&counts.Leftover, &counts.Waiting); err != nil {
		return Leftovers{}, fmt.Errorf("count leftover mailboxes: %w", err)
	}
	return counts, nil
}
