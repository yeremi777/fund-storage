# 0005 Deposit submission, verification and proof

## Goal

An active Member can submit Deposits in several parts. The Admin can verify each Deposit exactly once. Every inflow identifies its verified Deposit.

## Design choice

Store private proof bytes in PostgreSQL for this local, nine-Member fund. A bounded file and its business record can commit or roll back together. Local disk requires cleanup and a coordinated file backup. Object storage adds a service and also needs cleanup across two stores. Revisit storage if file volume changes. Keep file access behind the API, use generated IDs and validate the content on the server. [OWASP file upload guidance](https://cheatsheetseries.owasp.org/cheatsheets/File_Upload_Cheat_Sheet.html)

## Acceptance criteria

1. An active Member sends multipart data to `POST /api/v1/deposits`. Derive the Member ID from the session. Require a UUID Idempotency-Key header, whole IDR amount from 1,000 through 100,000,000, method (bank_transfer, cash or e_wallet), and a valid local payment_date from 400 days before today through tomorrow inclusive in WIB. Accept an optional note up to 500 characters. Reject a supplied month or Member ID. Return 201 with the pending Deposit ID, status and submitted fields. Several distinct requests may remain pending.
2. For an electronic method accept either a file or an explicit indication that proof was sent directly to the Admin. Mark the latter as awaiting attachment. Cash needs neither. Before verifying an electronic Deposit the Admin must attach the actual file if it is missing. Keep the payment method, amount, submitter and submitted date immutable. The Admin supplies the confirmed payment date separately under the same date bounds relative to submission. Never require a Member to upload the same evidence twice.
3. A matching retry by the same Member returns 200 with the original ID and current status, including after review. Compare normalized fields and the digest of the submitted file, excluding subsequent review data. Reuse with changed input returns 409 IDEMPOTENCY_CONFLICT. Unique keys scoped to the Member serialize concurrent retries. A failed validation consumes no key.
4. List own Deposits at `GET /api/v1/deposits`; the Admin lists all at `GET /api/v1/admin/deposits`. Accept an optional status filter. Return newest submissions first with ID as tie-breaker. Only the submitting Member and Admin see notes, review reasons and Deposit proof. Public ledger data follows [0007](0007-ledger-and-exports.md).
5. At `POST /api/v1/admin/deposits/{id}/approve`, accept confirmed payment_date and the missing proof if required. At the sibling `reject` route require a trimmed reason of 3–500 characters. Only pending Deposits can transition. Return 200 with the reviewed Deposit, 404 for an unknown ID and 409 ALREADY_REVIEWED for any repeat or losing review. Permit Admin review after deactivation. On approval record server confirmation time, reviewer, one unique inflow and one audit event atomically. Rejection writes one audit event and zero inflows. Resubmission after rejection needs a new key.
6. Accept JPEG, PNG and PDF up to 4,194,304 bytes inclusive. Enforce the size while reading, verify type from content, and reject empty, malformed or mismatched files. Limit multipart requests to 5 MiB including overhead. Return 413 `PAYLOAD_TOO_LARGE` for size and 422 `VALIDATION_FAILED` for invalid fields or content. The 5 MiB limit replaces the 1 MiB body limit of [0000](0000-init.md) AC-8 on the multipart Deposit and Expense routes only. Use the shared auth and error envelope. A failed write stores no proof bytes, and a verified Deposit's proof cannot be replaced.
7. `GET /api/v1/deposits/{id}/proof` is a protected route under [0002](0002-auth.md) AC-15 and needs both headers. It resolves access from the session on every request. Serve the bytes as an attachment with the verified MIME type and private, no-store caching. Missing files and inaccessible IDs both return 404. An Expense proof uses the same rules with the visibility defined in [0006](0006-expenses-and-refunds.md).
8. Only confirmation changes Dues, Credit and Balance. A pending or rejected Deposit leaves the payoff reminder visible whenever [0008](0008-status-settings-and-audit.md) says Dues are outstanding. A mistaken final decision remains visible in history. The first release has no correction journal or edit/delete API.

## Non-goals

Automatic bank verification, cloud storage and payment processing.

## Verification

Run `make test`, `go test -race ./...` and `make test-integration` during implementation. Race 20 matching submissions and 20 mixed reviews against real PostgreSQL. Expect one Deposit and one final review, with exactly one inflow for approval and zero for rejection. Exercise a missing external attachment, a rollback after attaching it, the size boundary and one byte above it, another Member’s session on the proof route and a request without `x-session-hash`. Document these routes in OpenAPI.
