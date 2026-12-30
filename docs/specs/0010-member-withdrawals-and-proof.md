# 0010 Member withdrawals and proof

## Goal

Let a Member request a Withdrawal from personal savings. The Admin confirms the payout after checking the transfer. Support a verification reason when the Admin confirms a Deposit, Expense, Refund or Withdrawal without a file.

## Non-goals

Frontend work, password recovery, automatic bank transfers, notifications, changes to monthly rates, and a correction journal belong to separate work. Human agreements about unpaid amounts stay outside the system.

## Acceptance criteria

### AC-1. Request and review

All paths below use the existing /api/v1 prefix and session headers. An active Member submits a positive whole-IDR requested_amount to POST /withdrawals with a UUID Idempotency-Key. Derive ownership from the session. Return 201 pending if Personal Balance covers it, even when group cash is zero. A matching retry returns the same request. Changed input with the same key, insufficient Personal Balance or a second pending request returns 409. Concurrent distinct submissions from one Member yield at most one pending request.

GET /withdrawals lists the caller's own requests. GET /admin/withdrawals lists all requests for the Admin. Both support a status filter and return newest first. Include the original amount, status, timestamps and final decision details when available. For each pending request the Admin can see current Personal Balance, fund Balance, whether Credit is known and the maximum payable now (the least of the request and both balances, or unavailable when Credit is unknown). This is an informational snapshot for checking before a manual transfer. The Admin can resolve a request after member deactivation. Pending requests have no expiry or cancellation workflow in this release.

POST /admin/withdrawals/{id}/approve accepts approved_amount, payout_date and evidence as multipart. Use the existing Refund date convention and server confirmation time for the financial cutoff. POST /admin/withdrawals/{id}/reject takes a trimmed reason of 3–500 characters. Successful decisions return 200. A completed decision is final. Unknown IDs return 404, invalid input returns 422, insufficient funds or an already reviewed request returns 409. A lost review response can be recovered by reading the request. A retry must never create a second payout.

### AC-2. Accounting and concurrency

Apply the money rules and worked cases below. In one serialized transaction recheck request status, current member funds, Credit and fund Balance. Store the actual payout and its Credit portion, one ledger outflow, evidence and one audit event together. Serialize against Expenses, Refunds and changes that affect Credit. Failed approval leaves the request pending and creates no financial or evidence record. After a conflict the Admin checks the existing record and reconciles any transfer already made outside the application before retrying confirmation.

Personal Balance is computable from confirmed cash movements even if Credit is unknown. Permit submission in that case. Defer approval with 409 until Credit can be determined. At each statement cutoff, deduct the full payout once from Personal Balance and fund Balance. For dues settlement, deduct only its recorded Credit portion from the funds available to settle dues. The withdrawn principal remains eligible for dues through its payout month. If a later membership correction removes some of those dues, unused withdrawn principal expires at that month and cannot become Credit or settle later dues. Preserve existing WIB cutoff, exact-integer and overflow rules. Reversing the order of a Refund and Withdrawal must never pay the same Credit twice.

### AC-3. Evidence at confirmation

For new Deposit approvals (including cash), Expenses, Refunds and Withdrawal approvals, require a valid file or an Admin-authored verification_note. With a file the note is optional. Trim the note and require 1–500 characters of valid text when supplied. A member submission note, expense description or rejection reason serves a separate purpose. Record the confirming Admin and time. Keep note text and file contents out of audit event payloads.

Allow a Member to submit a pending Deposit without a file for manual verification. Preserve proof_sent_directly for electronic deposits and reject combining that flag with an uploaded file. Accept an already attached file at approval. Represent a completed manual verification distinctly from awaiting an attachment. Keep existing file validation, 4 MiB limit, 5 MiB multipart body limit, immutable PostgreSQL bytea storage and authenticated downloads.

Extend existing Expense and Refund writes with verification_note. Refunds support multipart for file uploads and JSON for notes. Preserve replay of successful pre-change idempotency keys under their original input rules. For new keys include evidence in retry comparisons. Apply the new confirmation rule to old pending Deposits when reviewed. Retain historical final records as recorded, including absent proof or notes. Never invent evidence during migration.

### AC-4. Reads and privacy

| Record | Shared ledger and PDF/XLSX reports | Evidence readers |
|---|---|---|
| Deposit | Verified inflow under existing rules | Admin and depositing Member |
| Expense | Group spending under existing rules | All signed-in users may read the receipt and verification note |
| Refund | Date, recipient and confirmed outflow | Admin and recipient |
| Withdrawal | Date, recipient and actual confirmed outflow | Admin and requesting Member |

Provide authenticated GET /{resource}/{id}/evidence for deposits, expenses, refunds and withdrawals, returning has_proof and the verification note when present. Use the existing /{resource}/{id}/proof download convention for bytes. Evidence reads use private, no-store caching. Return 404 for an inaccessible record. Public-facing financial rows and exports omit notes and attachments, including Expense notes that members may read separately. Keep rejection reasons and original Withdrawal requests on owner/Admin reads.

Extend the existing member statement with personal_balance and total_withdrawals. The Admin can read each approved member's statement. Extend ledger kind and member filters, running and closing Balance, outflow totals, PDF and XLSX to include confirmed Withdrawals. Preserve all existing IDs and ordering. Update source and embedded OpenAPI contracts with evidence requirements, roles and errors.

### AC-5. Acceptance checks

Use disposable PostgreSQL integration tests through the HTTP routes. Cover partial approval, rejection, exact limits, insufficient cash, unknown Credit, month rollover, concurrent submissions and competing approve/reject/expense/refund operations. Force a write failure and verify rollback. Verify old final records and retries, another Member's denied evidence reads, and a group member's successful Expense note read. Inspect actual PDF and XLSX output for the approved amount and absence of private request details.

## Verification

Run during implementation:

```sh
go build ./...
make test
make vet
go test -race ./...
make test-integration
```

Repeatable acceptance demo for the integration suite: set monthly Dues to Rp200,000, verify six deposits of Rp200,000 and one of Rp300,000 across seven months, and record a Rp1,200,000 group Expense with a verification note. Request Rp1,000,000. Approve Rp300,000 with a note. Read the private statement and shared ledger as two different Members. Expect Personal Balance Rp1,200,000, fund Balance zero, Credit zero and seven settled months. The other Member sees one Rp300,000 Withdrawal and receives 404 for its evidence.

## Decisions so far

- Personal balance equals the Member's verified Deposits less completed Refunds and completed Withdrawals. Credit forms part of that balance. Six verified Deposits of Rp200,000 and one of Rp300,000 yield Rp1,500,000 before any payouts. With seven months of Rp200,000 Dues, Rp100,000 is Credit.
- Previously settled Dues stay paid after a Withdrawal. A Refund returns excess Credit. Each payout reduces personal balance once.
- At confirmation, apply the actual payout to available Credit first. With Rp1,500,000 in Personal Balance including Rp100,000 in Credit, a Rp300,000 payout consumes Rp100,000 in Credit and Rp200,000 from the rest of Personal Balance. Personal Balance becomes Rp1,200,000 and Credit becomes zero. Consumed Credit cannot cover future Dues or a later Refund.
- Store uploaded proof in PostgreSQL as bytea. Only the requesting Member and the Admin may retrieve Withdrawal proof.
- For each new Refund the Admin must supply a proof file, such as a transfer photo, or a nonblank custom verification note. Either is sufficient. Reject a Refund with neither before recording an outflow.
- Only the Admin and the Member who received a Refund may read its proof file or verification note. Other signed-in Members can see the amount, date and recipient in the shared ledger. Apply the same evidence restrictions to API reads and exported reports.
- The shared ledger and its reports show the date, recipient and actual payout amount for a completed Withdrawal, just as for a Refund. For a Rp1,000,000 request approved at Rp300,000, other Members see a single Rp300,000 Withdrawal. Only the requesting Member and Admin can read the requested amount, proof or notes. Pending and rejected requests produce no shared ledger entry.
- Group Expenses reduce the shared fund Balance independently of Personal Balance. A Withdrawal request does not reserve shared fund cash at submission. When the fund cannot cover the full request, the Admin can hold the request or agree on a smaller payout with the Member outside the application.
- Use pending, approved and rejected request statuses. The Admin manually transfers and confirms the actual payout, with evidence or a verification reason. Approval can be partial: the approved amount is positive and no greater than the requested amount, the Member's remaining Personal Balance or the current shared fund Balance. Only the actual payout reduces both balances. The unpaid portion is subject to human agreement outside the application.
- A partial approval closes the request as approved. For a Rp1,000,000 request and Rp300,000 payout, record the requested amount for history and exactly Rp300,000 as the confirmed outflow. No outstanding withdrawal obligation is created for Rp700,000. An optional note can describe the agreement; a verification reason remains required when proof is absent.
- Allow at most one pending Withdrawal request per Member. The request amount must be positive and within Personal Balance at submission; concurrent submissions enforce the same rule.
- While a Withdrawal request is pending, Credit continues to settle new Dues and remains available for Refunds. For Rp200,000 in new Dues and Rp100,000 of Credit, Rp100,000 remains unpaid. Applying Credit to Dues keeps Personal Balance unchanged. A completed Refund reduces Personal Balance. At payout confirmation recheck the current Personal Balance, Credit and shared fund Balance.
