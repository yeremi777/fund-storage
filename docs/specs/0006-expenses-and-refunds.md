# 0006 Expenses and Refunds

## Goal

The Admin records group spending and returns a Member’s available Credit. Every confirmed outflow must reconcile to the Balance.

## Design choice

Use six fixed Expense categories so two exports group the same spending consistently. Admin-managed categories would require rules for renaming and retiring categories. Free text remains available in the description.

## Acceptance criteria

1. Only the Admin can use `POST /api/v1/admin/expenses`. Accept an amount of 1–1,000,000,000 whole IDR, a category (transportation, accommodation, food, attraction_tickets, administration or other), recipient and description (each 1–200 trimmed characters), expense_date (a valid date through tomorrow WIB), and optional proof. Use multipart and the file rules in [0005](0005-deposit-verification.md). All signed-in Users can retrieve that proof at `GET /api/v1/expenses/{id}/proof`. An Expense carries no Member ID.
2. At `POST /api/v1/admin/refunds` accept JSON with an approved member_id, positive whole IDR amount and refund_date through tomorrow WIB. Permit inactive Members. Derive available Credit under [0003](0003-dues-and-credit.md) and [0004](0004-member-lifecycle.md) at confirmation. If Credit is unavailable return 409 CREDIT_UNAVAILABLE. If the amount exceeds Credit return 409 INSUFFICIENT_CREDIT. Then check the Balance for both operations and return 409 INSUFFICIENT_BALANCE if insufficient. Equality passes. Invalid input returns 422 `VALIDATION_FAILED`, an unknown Member or the Admin 404 `NOT_FOUND` and a pending Registration 409 `NOT_APPROVED`, as in [0004](0004-member-lifecycle.md) AC-1.
3. Require a UUID Idempotency-Key for either creation. Scope uniqueness to actor and operation. For an identical retry return the existing result before checking funds again. Changed fields or different proof bytes with that key return 409 IDEMPOTENCY_CONFLICT. On success return 201 with the record, ID and server confirmation time, or 200 for a replay.
4. In one transaction serialize fund writes, check current funds, create the outflow and its single ledger and audit entries, and store any proof. Use one lock order across approvals, Refunds and Expenses (fund first, then Member when needed). Serialize Member-specific Credit changes with lifecycle and rate changes so each authorization uses one consistent state. A failed operation consumes neither funds nor an idempotency key. Transaction isolation and retry handling must produce a valid serial outcome. [PostgreSQL transaction isolation](https://www.postgresql.org/docs/current/transaction-iso.html)
5. The supplied date describes when money changed hands. Confirmation time determines the statement cutoff. Signed-in Members see the outflow, date, category and recipient for Expenses, or the Member for Refunds. Preserve final records. No edit, deletion or compensating-entry workflow ships in this release.

## Non-goals

Category administration, advance reservations and correction journals.

## Verification

At implementation run `make test`, `go test -race ./...` and `make test-integration`. With Rp100,000 Balance and Rp80,000 Credit, race a Rp70,000 Expense and a Rp60,000 Refund. Exactly one succeeds and Balance ends at Rp30,000 or Rp40,000 respectively. Race two Rp60,000 Refunds against Rp80,000 Credit and ample Balance. Exactly one succeeds. Repeat each winner with its original key and verify stable totals. Test equal limits, invalid categories, missing rates, unauthorized proof access, rollback and OpenAPI coverage.
