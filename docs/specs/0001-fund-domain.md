# 0001 Fund domain

## Goal
Define the first domain milestone covering Members, Dues, Deposits with verification, Credit, Refunds, Expenses and the transparent Balance, built on the [init](0000-init.md) foundation. Terms follow [CONTEXT](../../CONTEXT.md).

## Decisions so far
- [Rule layer]: Go services and repositories own business rules with plain SQL; PostgreSQL enforces invariants through unique keys, CHECKs, immutable triggers and advisory locks taken inside Go transactions.
- [Roles]: two roles, Admin and Member. The Admin is not a Member and owes no Dues. The database allows exactly one Admin.
- [Auth]: sign-in, Registration, sessions and authorization are settled in [0002-auth](0002-auth.md).
- [Transparency]: every signed-in Member sees the Balance, every Expense, every Refund and every Member's verified Deposits and Dues status. Deposits and Refunds carry `member_id`; Expenses carry none.
- [Dues model]: a running account per Member. A Deposit names no month. Each Member owes Dues for chargeable months under [Member lifecycle](0004-member-lifecycle.md), at the Dues amount in force for that month. Verified Deposits settle the oldest unpaid month first.
- [Multiple Deposits]: a Member may submit any number of Deposits, including several pending at once. A client-supplied idempotency key makes a resubmission return the original Deposit.
- [Credit]: verified Deposits beyond all Dues owed so far are Credit, which settles later months automatically.
- [Refunds]: the Admin may refund part or all of a Member's Credit. A Refund is a ledger outflow tied to the Member and is refused when it exceeds that Member's Credit or the Balance.
- [Payoff reminder]: the current month shows a payoff reminder while its Dues are not fully covered by verified Deposits and Credit, starting from a configurable reminder day (1 to 28, default 1). Unpaid earlier months always show a reminder.
- [Payment method]: a Deposit records `payment_method` (`bank_transfer`, `cash` or `e_wallet`) and `payment_date`. Proof is required before the Admin verifies a `bank_transfer` or `e_wallet` Deposit and optional for `cash`. [0005](0005-deposit-verification.md) lets a Member state that proof went directly to the Admin, who then attaches it.

## Acceptance criteria

A verified Deposit increases the Balance once. An Expense or Refund decreases it once. Pending and rejected Deposits have zero financial effect. An authorized reader can reconcile a filtered statement with the full fund using its cutoff. The examples linked below define acceptance for each operation.

## Shared planning queue

| Planning task | Status | Owner | Result to record |
|---|---|---|---|
| Dues and Credit | Spec settled | — | [0003 Dues and Credit](0003-dues-and-credit.md) gives the calculation, monthly examples and verification criteria. |
| Member lifecycle | Spec settled | — | [0004 Member lifecycle](0004-member-lifecycle.md) covers corrections, deactivation, reactivation and historical statements. |
| Deposit verification | Spec settled | — | [Deposit verification](0005-deposit-verification.md) |
| Expenses and Refunds | Spec settled | — | [Expenses and Refunds](0006-expenses-and-refunds.md) |
| Ledger and exports | Spec settled | — | [Ledger and exports](0007-ledger-and-exports.md) |
| Monthly status, settings and audit | Spec settled | — | [Monthly status, settings and audit](0008-status-settings-and-audit.md) |

## Verification

Run the worked cases in the linked specs with `make test` and `make test-integration` during implementation.

## Out of scope

[Member directory and statements](0009-member-directory-and-statements.md) defines the Member directory, Member statement and API acceptance requirements. Its HTTP and PostgreSQL integration checks cover the added behavior.
- Cloud deployment, Neon migration, monitoring and backups.
- A separate non-owner database role for the API.
- Payment gateways and automatic bank checks.
- More than one Admin account.
