package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// Invite states, derived from the timestamps (see Invite.Status).
const (
	InvitePending = "pending"
	InviteUsed    = "used"
	InviteRevoked = "revoked"
	InviteExpired = "expired"
)

var (
	// ErrInviteUsed: the link was already opened once.
	ErrInviteUsed = errors.New("invite already used")
	// ErrInviteExpired: the invite expired or an admin revoked it.
	ErrInviteExpired = errors.New("invite expired")
)

type Invite struct {
	ID        int64      `json:"id"`
	Email     string     `json:"email"`
	Role      string     `json:"role"`
	CreatedBy *string    `json:"created_by"` // inviter's email
	CreatedAt time.Time  `json:"created_at"`
	ExpiresAt time.Time  `json:"expires_at"`
	UsedAt    *time.Time `json:"used_at"`
	UserEmail *string    `json:"user_email"` // the account's current email (may differ from the invited one)
	RevokedAt *time.Time `json:"revoked_at"`
	Status    string     `json:"status"` // pending | used | revoked | expired
}

func inviteStatus(i Invite, now time.Time) string {
	switch {
	case i.UsedAt != nil:
		return InviteUsed
	case i.RevokedAt != nil:
		return InviteRevoked
	case !now.Before(i.ExpiresAt):
		return InviteExpired
	}
	return InvitePending
}

// CreateInvite stores a new invite and revokes any earlier pending invite for
// the same email, so only the newest link for an address works.
func (s *Store) CreateInvite(ctx context.Context, email, role string, tokenHash []byte, createdBy int64, expiresAt time.Time) (Invite, error) {
	var id int64
	err := s.InTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE invites SET revoked_at = now()
			WHERE email = $1 AND used_at IS NULL AND revoked_at IS NULL`, email); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `
			INSERT INTO invites (token_hash, email, role, created_by, expires_at)
			VALUES ($1, $2, $3, $4, $5) RETURNING id`,
			tokenHash, email, role, createdBy, expiresAt).Scan(&id)
	})
	if err != nil {
		return Invite{}, mapErr(err)
	}
	return s.InviteByID(ctx, id)
}

const inviteSelect = `
	SELECT i.id, i.email, i.role, c.email, i.created_at, i.expires_at, i.used_at, u.email, i.revoked_at
	FROM invites i
	LEFT JOIN users c ON c.id = i.created_by
	LEFT JOIN users u ON u.id = i.user_id`

func scanInvite(row interface{ Scan(...any) error }) (Invite, error) {
	var i Invite
	err := row.Scan(&i.ID, &i.Email, &i.Role, &i.CreatedBy, &i.CreatedAt, &i.ExpiresAt, &i.UsedAt, &i.UserEmail, &i.RevokedAt)
	if err != nil {
		return i, mapErr(err)
	}
	i.Status = inviteStatus(i, time.Now())
	return i, nil
}

func (s *Store) InviteByID(ctx context.Context, id int64) (Invite, error) {
	return scanInvite(s.pool.QueryRow(ctx, inviteSelect+` WHERE i.id = $1`, id))
}

// ListInvites returns the most recent invites, newest first.
func (s *Store) ListInvites(ctx context.Context, limit int) ([]Invite, error) {
	rows, err := s.pool.Query(ctx, inviteSelect+` ORDER BY i.id DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Invite{}
	for rows.Next() {
		i, err := scanInvite(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, i)
	}
	return out, rows.Err()
}

// RevokeInvite cancels a pending invite. ErrNotFound if there is no pending
// invite with that id.
func (s *Store) RevokeInvite(ctx context.Context, id int64) error {
	tag, err := s.pool.Exec(ctx, `UPDATE invites SET revoked_at = now()
		WHERE id = $1 AND used_at IS NULL AND revoked_at IS NULL AND expires_at > now()`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// AcceptInvite spends an invite and creates its account in one transaction:
// the invite is only consumed if the account was created, so an email that
// got registered in the meantime (ErrConflict) leaves the link usable after
// the admin sorts it out. Returns ErrNotFound for an unknown token,
// ErrInviteUsed or ErrInviteExpired for a stale one.
func (s *Store) AcceptInvite(ctx context.Context, tokenHash []byte, passwordHash string) (User, error) {
	var user User
	err := s.InTx(ctx, func(tx pgx.Tx) error {
		var (
			id                int64
			email, role       string
			expires           time.Time
			usedAt, revokedAt *time.Time
		)
		err := tx.QueryRow(ctx, `SELECT id, email, role, expires_at, used_at, revoked_at
			FROM invites WHERE token_hash = $1 FOR UPDATE`, tokenHash).
			Scan(&id, &email, &role, &expires, &usedAt, &revokedAt)
		if err != nil {
			return mapErr(err)
		}
		switch {
		case usedAt != nil:
			return ErrInviteUsed
		case revokedAt != nil, !time.Now().Before(expires):
			return ErrInviteExpired
		}
		user, err = scanUser(tx.QueryRow(ctx, `
			INSERT INTO users (email, role, password_hash) VALUES ($1, $2, $3)
			RETURNING `+userCols, email, role, passwordHash))
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE invites SET used_at = now(), user_id = $2 WHERE id = $1`, id, user.ID)
		return err
	})
	return user, err
}

// InviteByTokenHash looks an invite up without spending it.
func (s *Store) InviteByTokenHash(ctx context.Context, tokenHash []byte) (Invite, error) {
	return scanInvite(s.pool.QueryRow(ctx, inviteSelect+` WHERE i.token_hash = $1`, tokenHash))
}
