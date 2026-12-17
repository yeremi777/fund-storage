# 0001-fund-domain: draft

## Destination
A settled spec for the first domain milestone: Members, Dues, Deposits with verification, Credit, Refunds, Expenses and the transparent Balance, built on the [init](0000-init.md) foundation. Terms follow [CONTEXT](../../CONTEXT.md).

## Decisions so far
- [Rule layer]: Go services and repositories own business rules with plain SQL; PostgreSQL enforces invariants through unique keys, CHECKs, immutable triggers and advisory locks taken inside Go transactions.
- [Roles]: two roles, Admin and Member. The Admin is not a Member and owes no Dues. The database allows exactly one Admin.
- [Auth]: sign-in, Registration, sessions and authorization are settled in [0002-auth](0002-auth.md).
- [Transparency]: every signed-in Member sees the Balance, every Expense, every Refund and every Member's verified Deposits and Dues status. Deposits and Refunds carry `member_id`; Expenses carry none.
- [Dues model]: a running account per Member. A Deposit names no month. Each Member owes Dues for every month from their joining month, at the Dues amount in force for that month. Verified Deposits settle the oldest unpaid month first.
- [Installments]: a Member may submit any number of Deposits, including several pending at once. A client-supplied idempotency key makes a resubmission return the original Deposit.
- [Credit]: verified Deposits beyond all Dues owed so far are Credit, which settles later months automatically.
- [Refunds]: the Admin may refund part or all of a Member's Credit. A Refund is a ledger outflow tied to the Member and is refused when it exceeds that Member's Credit or the Balance.
- [Payoff reminder]: the current month shows a payoff reminder while its Dues are not fully covered by verified Deposits and Credit, starting from a configurable reminder day (1 to 28, default 1). Unpaid earlier months always show a reminder.
- [Payment method]: a Deposit records `payment_method` (`bank_transfer`, `cash` or `e_wallet`) and `payment_date`. Proof is required for `bank_transfer` and `e_wallet` and optional for `cash`.

## Open decisions

### Pending and rejected Deposits in the reminder · Mode: HITL
Does a pending Deposit hide the payoff reminder, or does the reminder stay until the Admin verifies it?

### Proof storage · Mode: HITL
Are proof files kept on local disk with Go-signed short-lived links, or in S3-compatible storage from the start?

### Expense categories · Mode: HITL
Which Expense categories exist, and are they fixed values or Admin-managed?

## Not yet specified
- Ledger filters, running-balance display and the PDF/Excel report shape.
- Admin management of Members: joining month, deactivation and how a deactivated Member's Dues and Credit behave.
- Correction of a wrongly verified Deposit or a wrongly recorded Expense.

## Out of scope
- Cloud deployment, Neon migration, monitoring and backups.
- A separate non-owner database role for the API.
- Payment gateways and automatic bank checks.
- More than one Admin account.
