-- +goose Up
ALTER TABLE deposits ADD COLUMN verification_note text CHECK (char_length(btrim(verification_note)) BETWEEN 1 AND 500);
ALTER TABLE deposits DROP CONSTRAINT deposits_proof_status_check;
ALTER TABLE deposits ADD CONSTRAINT deposits_proof_status_check CHECK (proof_status IN ('none','attached','awaiting_attachment','manual'));
ALTER TABLE deposits DROP CONSTRAINT deposits_check1;
ALTER TABLE deposits ADD CONSTRAINT deposits_check1 CHECK (status <> 'verified' OR method = 'cash' OR proof_status IN ('attached','manual'));
ALTER TABLE deposits ADD CONSTRAINT deposits_manual_note_check CHECK (proof_status <> 'manual' OR (status = 'verified' AND verification_note IS NOT NULL));
ALTER TABLE expenses ADD COLUMN verification_note text CHECK (char_length(btrim(verification_note)) BETWEEN 1 AND 500);
ALTER TABLE refunds ADD COLUMN verification_note text CHECK (char_length(btrim(verification_note)) BETWEEN 1 AND 500);
CREATE TABLE refund_proofs (
    refund_id uuid PRIMARY KEY REFERENCES refunds (id),
    mime text NOT NULL CHECK (mime IN ('image/jpeg','image/png','application/pdf')),
    size integer NOT NULL CHECK (size BETWEEN 1 AND 4194304),
    sha256 bytea NOT NULL CHECK (octet_length(sha256)=32),
    content bytea NOT NULL CHECK (octet_length(content)=size)
);
CREATE TRIGGER refund_proofs_final BEFORE UPDATE OR DELETE ON refund_proofs FOR EACH ROW EXECUTE FUNCTION forbid_change();

-- +goose Down
DROP TABLE refund_proofs;
ALTER TABLE refunds DROP COLUMN verification_note;
ALTER TABLE expenses DROP COLUMN verification_note;
ALTER TABLE deposits DROP CONSTRAINT deposits_proof_status_check, DROP CONSTRAINT deposits_check1, DROP CONSTRAINT deposits_manual_note_check;
ALTER TABLE deposits ADD CONSTRAINT deposits_proof_status_check CHECK (proof_status IN ('none', 'attached', 'awaiting_attachment')),
    ADD CONSTRAINT deposits_check1 CHECK (status <> 'verified' OR method = 'cash' OR proof_status = 'attached');
ALTER TABLE deposits DROP COLUMN verification_note;
