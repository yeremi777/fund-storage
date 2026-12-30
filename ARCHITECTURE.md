# Architecture

## What this is

Fund Storage records a small group's savings, monthly Dues and actual cash movements. Members submit Deposits and Withdrawal requests, and the Admin confirms financial activity after checking it outside the application.

## Modules

- Identity and membership manage authentication, Registration review and Member lifecycle history.
- Dues and status calculate monthly settlement, Credit and Personal Balance from confirmed activity and effective rules.
- Deposits record Member submissions, Admin review and confirmed inflows.
- Outflows record Expenses, Refunds, Withdrawal requests and confirmed payouts.
- Ledger and reports present confirmed cash movements and the Balance.
- Settings and rates maintain effective-dated Dues and reminder rules. Audit records confirmed administrative changes.

## Seams

- The Go HTTP API exposes the domain through authenticated routes and an embedded OpenAPI contract.
- Go services own financial rules. PostgreSQL stores financial and membership history and enforces transactional invariants.
- Verification evidence is stored in PostgreSQL and read through authenticated endpoints.

## Invariants

- Confirmed inflows and outflows determine the Balance. Pending and rejected requests have no financial effect.
- Personal Balance is derived from a Member's verified Deposits and completed payouts. Group Expenses affect the Balance independently.
- A Withdrawal consumes Credit first. Previously settled Dues remain paid, and withdrawn principal cannot become future Credit.
- The actual payout cannot exceed the request, available Personal Balance or Balance. Confirmation and its outflow, evidence and audit record commit together.
- Personal evidence is visible only to the Admin and the Member involved. Group Expense evidence is visible to signed-in users.
- Confirmed records are immutable. Financial writes are serialized under the fund lock.
