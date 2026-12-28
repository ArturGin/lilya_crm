-- Invitations: an admin invites someone by email and shares a one-time link.
-- Opening the link creates the account and spends the invite (used_at).
-- Like sessions, only the SHA-256 of the link's token is stored, so a leaked
-- database cannot be turned into working invite links.
CREATE TABLE invites (
    id         BIGSERIAL PRIMARY KEY,
    token_hash BYTEA       NOT NULL UNIQUE,
    email      CITEXT      NOT NULL,
    role       TEXT        NOT NULL DEFAULT 'member' CHECK (role IN ('member', 'admin')),
    created_by BIGINT      REFERENCES users (id) ON DELETE SET NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at TIMESTAMPTZ NOT NULL,
    used_at    TIMESTAMPTZ,
    user_id    BIGINT      REFERENCES users (id) ON DELETE SET NULL, -- the account created from it
    revoked_at TIMESTAMPTZ
);

CREATE INDEX invites_email_idx ON invites (email);
