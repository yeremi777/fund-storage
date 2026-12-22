# 0008 Monthly status, settings and audit

## Goal

Show what each Member owes for a selected month. Let the Admin maintain the rates and settings behind the figures and inspect confirmed administrative actions.

## Design choice

Show monthly settlement and Deposit review separately. A pending Deposit has no assigned Dues month, so labeling February “pending” could hide a January shortfall. Keep effective-dated Dues rates in their own write contract. A change to bank details must never change past Dues.

## Acceptance criteria

1. At `GET /api/v1/status?period=YYYY-MM` return each approved Member with a chargeable month under [0004](0004-member-lifecycle.md), ordered by Member ID. Default period to the current WIB month. Reject future or malformed months with 422. Default to what is known now, including later settlements. Optional as_of uses the cutoff rules of [0007](0007-ledger-and-exports.md) and cannot precede the selected month. For an unavailable legacy history return the Member with status history_unavailable and null financial fields. Before actual approval omit the Member.
2. Return member_id, name, period, charge, settled, outstanding, status and reminder. Use paid for zero outstanding, partial for a positive settlement below the charge and unpaid for zero settlement against a known charge. Use rate_missing for a missing charge and settlement_unknown for a known charge after an earlier gap. Follow [0003](0003-dues-and-credit.md) for null amounts. An unavailable settlement has a null reminder. With a known outstanding amount, reminder is true for earlier unpaid months or on/after the configured day of the current WIB month. Evaluate “current” at the statement cutoff. An inactive Member’s historical arrears remain visible to authorized readers.
3. Pending and rejected amounts contribute zero. Only the Member and Admin see the review status and rejection reason in Deposit history. Example: April Dues Rp200,000, a verified Rp50,000 Deposit and another pending Rp150,000 Deposit. On April 25 with reminder day 25 the response is partial, outstanding Rp150,000, reminder true. Rejecting the second Deposit changes none of those fields. Verifying it instead gives paid, outstanding zero, reminder false.
4. Signed-in Users read `GET /api/v1/settings` for app name, destination bank, account holder, account number and reminder day. Default app name to Fund Storage and reminder day to 1. Unconfigured bank fields are null. Admin-only PATCH at `/api/v1/admin/settings` accepts a nonempty subset, trims text and validates the result: app name 1–80 characters, reminder day integer 1–28, bank fields either all null or all set (names 1–100 characters, account number 1–40 digits stored as text). Record effective confirmation time and before/after values. Determine historical reminder day from settings known at cutoff.
5. Admin-only `PUT /api/v1/admin/dues-rates/{YYYY-MM}` accepts a positive whole-rupiah amount within signed bigint range. Read the schedule at authenticated `GET /api/v1/dues-rates`. A rate applies from its month until the next entry. Allow scheduling or replacing a future rate and filling uncovered past/current months. Reject a change that alters any already covered past or current month with 409 RATE_IN_FORCE. A replay of the same value is a no-op. Keep recorded time as well as effective month so a reopened historical statement uses the schedule known by its cutoff. No fallback rate. Serialize schedule writes, create the audit event atomically and coordinate with Refund authorization.
6. At Admin-only `GET /api/v1/admin/audit`, return the latest 200 events by default, with limit 1–1000 and an exclusive cursor over descending confirmation time and event ID. Include the failed sign-in count in the last 24 hours at request time, backed by retained attempt events even after a successful sign-in. Extend the [0002](0002-auth.md) sign-in, approve and reject handlers to write their audit event in the same transaction. Audit successful Admin sign-ins, Registration decisions, lifecycle changes, settings/rate changes, Deposit reviews, Expenses and Refunds. Each committed change records actor, action, target, time and relevant changed fields in its transaction. Exclude credentials, session material, raw bank account numbers and proof contents from responses. A no-op or failed business write creates no success event. Events are append-only.
7. Use [0002](0002-auth.md) auth, role and JSON error conventions and publish the routes in OpenAPI. Settings and rate writes return 200 with the saved representation. Invalid fields or query values return 422.

## Non-goals

Notification delivery, analytics dashboards and audit data export.

## Settled destination-account clarification

`settings_changes` stores complete settings snapshots. The greatest sequence is current; older rows are history, not additional selectable accounts. `account_holder` is the registered recipient name alongside `bank_name` and `account_number`. There is zero or one configured destination, with all three fields either null or set. No active flag or separate bank-account table is required. Changing the destination does not associate it with a Deposit or change a financial calculation. Historical reminder calculations still use the settings known at the cutoff. See [Member directory and statements AC-1](0009-member-directory-and-statements.md) for acceptance cases.

## Verification

At implementation run `make test`, `go test -race ./...` and `make test-integration`. Exercise the April example, a complete inactive month, a missing-rate gap followed by a known rate, a historical correction, WIB midnight, a reminder-day change and leading zeros in account numbers. Verify identical rate retries, rejection of a past overwrite, rollback of a failed audited mutation and role-based audit access. Fetch two audit pages with equal timestamps and confirm their IDs are disjoint.
