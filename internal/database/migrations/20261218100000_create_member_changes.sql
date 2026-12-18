-- +goose Up
CREATE TABLE member_changes (
    seq bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    member_id uuid NOT NULL REFERENCES users (id),
    kind text NOT NULL CHECK (kind IN ('approved', 'joined_corrected', 'deactivated', 'reactivated', 'baseline')),
    actor_id uuid REFERENCES users (id),
    confirmed_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    joined_before date CHECK (extract(day FROM joined_before) = 1),
    joined_after date CHECK (extract(day FROM joined_after) = 1),
    status_before text CHECK (status_before IN ('pending', 'active', 'inactive')),
    status_after text NOT NULL CHECK (status_after IN ('active', 'inactive')),
    assumed_continuous boolean NOT NULL DEFAULT false,
    CHECK (kind NOT IN ('approved', 'reactivated') OR status_after = 'active'),
    CHECK (kind <> 'deactivated' OR status_after = 'inactive'),
    CHECK ((kind = 'baseline') = (actor_id IS NULL)),
    CHECK ((kind = 'baseline') = assumed_continuous),
    CHECK ((kind IN ('approved', 'joined_corrected', 'baseline')) = (joined_after IS NOT NULL)),
    CHECK ((kind = 'joined_corrected') = (joined_before IS NOT NULL))
);

CREATE INDEX member_changes_member_id ON member_changes (member_id, seq);

INSERT INTO member_changes (member_id, kind, confirmed_at, joined_after, status_after, assumed_continuous)
SELECT id, 'baseline', now(), joined_period, status, true
FROM users
WHERE role = 'member' AND status IN ('active', 'inactive')
ORDER BY created_at, id;

-- +goose Down
DROP TABLE member_changes;
