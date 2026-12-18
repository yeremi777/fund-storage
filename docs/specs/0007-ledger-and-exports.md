# 0007 Ledger, statements and exports

## Goal

Give each signed-in User a chronological statement of the fund and downloadable PDF and Excel versions with matching amounts.

## Design choice

Use one statement query for the API and both export formats. Computing running balances from only the displayed rows would give the same transaction a different Balance when filtered. Persisting a separate mutable Balance would add a second amount to reconcile.

## Acceptance criteria

1. Serve `GET /api/v1/ledger` and `GET /api/v1/reports?format=pdf|xlsx` to the Admin and active Members. Support optional year, month (1–12 with year), kind (deposit, expense, refund), member_id and as_of (closed WIB calendar date through today). Combine filters with AND. Missing as_of or today uses the request snapshot through the present instant. A past date ends immediately before the following local midnight. Reject invalid selectors with 422.
2. Include confirmed entries only. Start at zero, add verified Deposits and subtract Expenses and Refunds. Order by confirmation instant, then inflows before outflows at an equal instant, then each table's sequence; the ledger ID is `inflow-<seq>` or `outflow-<seq>`. Apply the cutoff before summing and row filters after computing running Balance. Year and month select confirmation dates in WIB. A Member filter includes their Deposits and Refunds, and an unknown but well-formed member_id returns an empty list. The full-fund closing Balance always includes all confirmed activity through the cutoff. Read rows and summaries in one consistent database snapshot.
3. Return cutoff, currency IDR, applied filters, full-fund closing Balance and filtered inflow/outflow totals, plus chronological rows with ledger ID, source ID, confirmation timestamp, payment/expense/refund date, kind, Member ID and name when applicable, description, inflow, outflow and full-fund running Balance. Use whole rupiah. Exclude private notes, proof and rejection details. An empty selection returns zero filtered totals, the actual closing Balance and an empty list.
4. Generate both files from the same query and cutoff rules, with identical columns, filters, currency, WIB timezone, totals and closing Balance. Render readable PDF headings on each page and avoid splitting an amount across pages. Use real numeric cells for IDR in XLSX and literal text cells for user-supplied text. Return downloadable files with the corresponding PDF or XLSX MIME type. PDF text outside Latin-1 prints as `?` while the API and XLSX keep the original text. An empty result still includes headers and totals.
5. Example in Rp1,000 units. April 1, A deposits 300 (Balance 300). April 2, the fund spends 80 (220). April 3, B deposits 120 (340). April 4, A receives a Refund of 50 (290). Filtering by A on April 4 returns two rows with running Balances 300 and 290, filtered inflow 300, outflow 50 and closing Balance 290. At the April 3 cutoff the closing Balance is 340. A Deposit with a March payment date that is verified on April 1 appears in April.

## Non-goals

Pending and rejected items are available through Deposit history. They produce no ledger entry. This release generates reports on request.

## Verification

At implementation run `make test` and `make test-integration`. Seed the example with amounts in whole IDR, compare the API rows against parsed XLSX cells and extracted PDF text, and open a multi-page PDF for visual inspection. Test a concurrent posting during export, an empty filter, equal timestamps, literal spreadsheet text and access after deactivation. Include both routes in OpenAPI.
