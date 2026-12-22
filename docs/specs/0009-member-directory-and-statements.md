# 0009 Member directory and statements

## Goal

Complete the backend's member discovery and financial read contract, with repeatable acceptance checks, so a future application can use the system without reproducing Dues or Credit calculations or reading database tables.

This specification was settled under the user's delegated design authority. Specifications 0000–0008 remain authoritative except for the explicit additions below. Feature acceptance requires that the acceptance criteria pass against a running local Go API and PostgreSQL; it does not mean a deployed service or a completed client application.

## Decisions so far

- Existing specs 0000–0008 remain the baseline. Later agreed requirements take precedence over the original Supabase reference. Keep Go business rules, PostgreSQL, username/password sessions, one Admin, running Dues, Credit, Refunds and confirmed-only ledger entries.
- Keep `settings_changes`. Each row is a complete settings snapshot; the greatest sequence supplies current settings. Earlier rows preserve history, including the reminder day used by historical status. No active flag is required.
- Bank name, account holder name and account number describe one current destination. These fields are all set or all null. Changing the destination does not identify the receiving account of any Deposit. Multiple selectable accounts and per-account balances remain outside this scope.
- Keep the current hashes, idempotency fields and private proof storage. This work does not require a database simplification or a storage migration.
- Correction journals remain deferred by the user's prior decision. Final financial records stay immutable.
- Add this specification for Member discovery and financial statements; clarify existing specifications only where an agreed decision changes their contract.
- The baseline unit and PostgreSQL integration suites passed before this feature was implemented. The verification commands below establish the completed behavior.

## Baseline findings at the time of the drill

- `cmd/api/main.go` binds to loopback. `internal/httpx/httpx.go` has no CORS handling. Protected routes require both Authorization and x-session-hash.
- `/api/v1/status` returns monthly charge, settlement, outstanding amount and reminder. It omits a Member during a wholly inactive month; it is not a complete member directory.
- The domain calculation produces total Owed and Credit, but no current read response directly exposes those totals. Refund writes calculate Credit internally.
- There is no approved-member directory route. The Admin can list pending Registrations and change a known Member's lifecycle, but cannot discover every inactive Member through a directory.
- The original reference includes overview and member-detail screens. Its six-digit access code, month-bound Deposits and Supabase RPC contracts were superseded. Screen requirements must be mapped to the settled behavior before client readiness can be asserted.
- The original architecture reference calls for a tested restore and an owner procedure for mistaken final records. These are operational requirements beyond the existing local backend milestone.

## Design choice and adopted assumptions

| Approach | Consequence | Decision |
|---|---|---|
| Complete the missing domain reads | Adds member discovery and exposes the existing financial calculation through HTTP. Keeps one owner for financial rules. | Adopted. |
| Freeze the current API | An inactive Member can be absent from status, and an application must reconstruct total outstanding Dues and Credit. | Rejected: it leaves core product workflows incomplete. |
| Redesign around every original screen | Introduces screen aggregates and restores requirements that later decisions replaced. | Rejected: the backend contract should follow the settled domain. |

The user delegated the remaining system decisions and deferred the client connection choice. Adopt these assumptions: this release serves one small fund; complete lists are acceptable; member statements are private to their owner and Admin; public monthly status and verified ledger transparency stay as agreed; a successful read does not reserve Credit or Balance for a later write. No new overview or chart endpoint is required: the existing ledger supplies fund totals and monthly status supplies settlement rows. A monthly cash inflow is never described as settlement of that month's Dues.

## Acceptance criteria

### AC-1: One current destination, with history

`GET /api/v1/settings` returns the snapshot with the greatest settings sequence, or the existing defaults if no snapshot exists. Bank name, account holder and account number are all set or all null. Account holder is the registered recipient name. A changed PATCH appends one snapshot and one audit event atomically; an identical PATCH appends neither. There is no active flag, account directory or Deposit-to-bank-account relation.

Test destination A followed by B: current settings show only B; the earlier snapshot remains. Reopen a status cutoff before a reminder-day change and use the earlier reminder day. A Deposit submitted while A was displayed and reviewed after B becomes current remains reviewable under 0005; changing settings neither approves nor rejects it. The Admin checks actual receipt outside the application. Clearing the bank fields hides transfer instructions but does not disable an existing payment method.

### AC-2: Approved-member directory

Add `GET /api/v1/members`, requiring the existing two session headers for both Admin and active Members. Return a JSON array of `{id, name, status, joined_period}` for every approved Member. `status` is `active` or `inactive`; `joined_period` is the current `YYYY-MM` value. Exclude the Admin and pending Registrations. Return rows ordered by ID, and `[]` when none exist. No pagination or query filters are needed for this release.

Return inactive Members even if they have no ledger entries and no chargeable month in the selected monthly status. Do not expose usernames, credentials, sessions, notes, proof or rejection reasons. Pending Registrations remain available through the existing Admin route. A newly approved Member appears after commit; a deactivated Member remains discoverable under the same ID.

### AC-3: Member financial statement

Add `GET /api/v1/members/{id}/statement` for the Member themselves and the Admin. An active Member requesting another Member's statement gets 404 `NOT_FOUND`, as for an inaccessible proof. Admin requests for an unknown ID, the Admin's ID or a pending Registration also return 404. Malformed UUIDs return 422 `VALIDATION_FAILED` after authentication. Missing, expired or revoked credentials return 401. An inactive Member cannot authenticate; the Admin can read their statement.

Accept optional `as_of=YYYY-MM-DD` from 2000-01-01 through today in WIB. Omitted or today uses the current snapshot; an earlier day uses the exclusive next-midnight cutoff. Invalid dates return 422. Calculate through the month of the requested day, using only membership changes, rates, verified Deposits and Refunds known before the cutoff. The caller cannot supply a different calculation month or financial inputs.

Return this object; all listed fields are required:

| Field | Value |
|---|---|
| `member_id` | Requested approved Member's UUID. |
| `currency` | `IDR`. |
| `as_of` | Requested day, defaulting to the snapshot's current WIB day. |
| `cutoff` | Exclusive calculation boundary as RFC3339 with timezone. |
| `period` | Calculation month, `YYYY-MM`. |
| `calculation_status` | `known`, `rate_missing` or `history_unavailable`. |
| `total_verified_deposits` | Whole-rupiah sum verified before cutoff. |
| `total_refunds` | Whole-rupiah sum confirmed before cutoff. |
| `outstanding_total` | Total unpaid Dues through the calculation month, or null when unavailable. |
| `credit` | Remaining Credit through the calculation month, or null when unavailable. |
| `months` | Chronological array of `{period, charge, settled, outstanding}` from the joining month through the calculation month, including fully inactive months with zero charge. Amounts follow 0003's null rules. |

Use the calculation in 0003 and lifecycle rules in 0004. Missing rates produce `rate_missing`: totals outstanding and Credit are null, while monthly amounts before the first gap remain available. An unavailable legacy membership history produces `history_unavailable`, null outstanding and Credit, and `months: []`; the two confirmed-money totals remain computable from recorded events. A cutoff before actual approval returns 404. No activity with known rates means zero verified Deposits, zero Refunds, zero Credit and the applicable outstanding Dues. A calculation month before the known joining month has an empty month array, zero outstanding and any available funds as Credit.

### AC-4: Consistent reads and authoritative writes

Each directory or statement response reads one consistent database snapshot. A statement uses a cutoff captured with that snapshot and applies it consistently to every input. Do not assemble totals from independent database reads that can observe different committed states. Apply `Cache-Control: private, no-store` to the new read responses. Reads create no success audit event and modify no financial data.

An Expense never reduces a Member's Credit directly. Pending and rejected Deposits affect neither statement totals nor Balance. Refund authorization always recalculates Credit and Balance in its existing serialized write transaction; the statement is informational and does not authorize a subsequent Refund. A concurrent approval or Refund cannot produce a response containing part of that transaction.

### AC-5: Exact money contract

Retain whole IDR amounts, current operation limits and JSON integer representation. Do not silently convert monetary values to floating point or round them. OpenAPI must describe monetary values as integers with int64 format and identify nullable calculated fields. The integration documentation must state that consumers need exact integer parsing when values exceed their runtime's exact integer range; no client technology is selected here.

Calculation and accumulation must not wrap signed 64-bit integers. If an accepted set of inputs would make a required financial result unrepresentable, return 409 `FINANCIAL_RANGE_EXCEEDED`; a write encountering that condition rolls back without consuming its idempotency key or recording a success event. Test rate multiplication across months and summed Deposits at the range boundary. Retain existing per-operation validation errors when an individual supplied amount is outside its allowed range.

### AC-6: Complete, documented API contract

Publish the new routes, schemas, permissions, null cases and errors in OpenAPI. Update the existing financial operation error responses if AC-5 adds an applicable failure. The embedded contract must equal its source. Keep existing auth, errors, multipart limits, idempotency scopes, proof access, confirmed-only ledger and PDF/XLSX contracts.

OpenAPI is the backend usage contract. It maps registration/approval, sign-in/password/logout, member directory/lifecycle, rates/settings, Deposit submission/review/private proof, Expense/proof, Refund, monthly status, member statement, ledger/reports and audit to their routes. It describes the two required session headers, Idempotency-Key behavior and exact integer parsing. A caller must not need SQL or a private internal package to perform an operation in this list. Preserve the existing empty-result conventions on old endpoints. The specification and verification results distinguish settled requirements from implemented behavior.

### AC-7: Acceptance evidence

Automated HTTP and PostgreSQL integration tests cover the cases below, plus permissions, malformed identifiers/dates, empty results, missing rates, historical corrections, WIB midnight and integer range boundaries. Existing concurrency, rollback and proof privacy checks remain passing. A repeatable local HTTP demo uses a dedicated disposable database and no production credentials; its recorded expectations follow the same cases. Test runner results provide the outside check; a demo alone does not establish correctness.

| Case | Required result |
|---|---|
| January joiner, monthly Dues Rp200,000, Rp500,000 verified in January | January statement: outstanding 0, Credit 300,000. |
| Same Member in February, before other events | January and February settled; Credit 100,000. |
| Refund Rp50,000 confirmed in February | Credit 50,000; fund Balance decreases by 50,000. A January 31 statement stays unchanged. |
| Expense Rp20,000 after that Refund | Fund Balance decreases by 20,000; Member Credit stays 50,000. |
| Member deactivated in February, read during March | Directory still includes them; Admin statement charges zero for March. Their old session returns 401. |
| Rp150,000 pending, then rejected | Neither event changes verified totals, outstanding Dues, Credit or Balance. |
| Two simultaneous matching Deposit submissions | One Deposit; replay returns the same ID; one successful review creates one inflow. |
| Another Member requests the statement or Deposit proof | 404, without private data. Public monthly status and verified ledger remain available. |
| Fresh database with no approved Members | Directory is []; ledger Balance is zero; settings return defaults. |

## Verification

Run these commands to verify AC-1–AC-7. The tests must exercise the new Member reads and financial range behavior as well as the existing backend.

```sh
go build ./...
make test
make vet
go test -race ./...
make test-integration
```

The integration harness must continue to create and remove only its isolated test databases. Demo: `make test-integration` includes `TestMemberHTTPFlow`, which runs a replayable HTTP sequence against a disposable PostgreSQL database. It covers Registration, approval, login, the directory and statement, a Deposit and retry, review, Expense, Refund, deactivation and both report downloads. It derives its fixture month and date from the current WIB day; its expected amounts stay fixed across months. The separate statement integration test covers historical cutoffs.

## Non-goals

- Client UI construction and deployment execution.
- Multiple Admins, multiple selectable receiving accounts, automatic bank verification and payment processing.
- Restoring superseded six-digit sign-in or month-bound Deposit rules.
- A correction journal, new analytics product or provider-specific storage migration.
- Client architecture, browser CORS policy, cookie storage, mobile session storage and reverse-proxy trust configuration. The existing local API and two-header authentication remain the contract for backend verification.
- Cloud deployment, public-service hardening, scheduled backups and restore execution. These remain required delivery work before the system becomes the sole record for real money, as described in the original architecture reference; they do not block settling this local backend contract.
- Password recovery, Admin renaming, notifications, charts and new overview endpoints. These are not silently restored from the original screen descriptions.
