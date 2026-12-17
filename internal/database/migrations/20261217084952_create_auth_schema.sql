-- +goose Up
CREATE TABLE users (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    username text NOT NULL UNIQUE CHECK (username ~ '^[a-z0-9_.]{3,30}$'),
    password_hash text NOT NULL,
    role text NOT NULL CHECK (role IN ('admin', 'member')),
    name text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 60),
    status text NOT NULL CHECK (status IN ('pending', 'active', 'inactive')),
    joined_period date CHECK (extract(day FROM joined_period) = 1),
    created_at timestamptz NOT NULL DEFAULT now(),
    CHECK (
        (role = 'admin' AND status = 'active' AND joined_period IS NULL)
        OR (role = 'member' AND (status = 'pending') = (joined_period IS NULL))
    )
);

CREATE UNIQUE INDEX users_single_admin ON users (role) WHERE role = 'admin';
CREATE INDEX users_pending ON users (created_at, id) WHERE status = 'pending';

CREATE TABLE user_sessions (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id uuid NOT NULL REFERENCES users (id),
    token_hash bytea NOT NULL UNIQUE CHECK (octet_length(token_hash) = 32),
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL,
    revoked_at timestamptz
);

CREATE INDEX user_sessions_user_id ON user_sessions (user_id);

CREATE TABLE user_login_attempts (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    username text NOT NULL,
    ip_hash bytea NOT NULL CHECK (octet_length(ip_hash) = 32),
    success boolean NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX user_login_attempts_username ON user_login_attempts (username, created_at DESC);
CREATE INDEX user_login_attempts_ip_hash ON user_login_attempts (ip_hash, created_at DESC);

-- +goose Down
DROP TABLE user_login_attempts;
DROP TABLE user_sessions;
DROP TABLE users;
