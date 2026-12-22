# 0003 Dues and Credit

## Goal

Given an approved Member, a calculation month, the Dues rate history and the Member's verified Deposits and completed Refunds through the calculation cutoff, return the Dues owed, settled and outstanding for each month, plus remaining Credit.

## Non-goals

Deposit submission and proof storage are specified in [0005](0005-deposit-verification.md), Refund authorization in [0006](0006-expenses-and-refunds.md), and the status and rate contracts in [0008](0008-status-settings-and-audit.md). Reminder delivery is not specified.

## Inputs from existing specs

- [Member directory and statements](0009-member-directory-and-statements.md) exposes this calculation through an authenticated Member statement and defines exact-integer range failures. It adds a read contract without changing allocation order or historical rules.

- Use the approved Member's `joined_period` from [auth AC-7](0002-auth.md). The Admin and pending Registrations accrue no Dues. Chargeable months for an inactive Member follow [0004](0004-member-lifecycle.md), which overrides criterion 1 for months away.
- Apply the [fund domain rules](0001-fund-domain.md) for historical rates, oldest-month-first settlement and Credit. An Expense changes the fund Balance independently of a Member's Dues.

## Acceptance criteria

1. Start with the joining month and include the calculation month. Before the joining month the Member owes zero. Determine each month's charge from the rate in force for that month.
2. Only verified Deposits count toward settlement. Count each Deposit once. Pending and rejected Deposits contribute zero.
3. When every month has a rate, apply the sum of verified Deposits less completed Refunds to monthly charges, oldest first. For every month, settled plus outstanding equals its charge. Credit equals the funds left after all charges are settled.
4. When the next month starts, apply available Credit to that month's charge. A completed Refund reduces the Credit available to carry forward.

5. Use Asia/Jakarta (WIB) for all Members when determining Dues months, reminder dates and statement cutoffs. A daily statement includes events confirmed before the next local midnight. At exactly midnight the new day begins. A Deposit verified at 00:05 WIB on May 1 is excluded from the April 30 statement and can settle outstanding April Dues on May 1.

## Acceptance example

A Member joins in January. Dues are 100 rupiah per month from January and 120 from March. Each row continues from the previous row.

| Event | Outstanding by month | Credit |
|---|---|---:|
| January ends with no Deposit | Jan 100 | 0 |
| February starts. A Deposit of 150 is pending | Jan 100, Feb 100 | 0 |
| The Admin verifies the 150 | Jan 0, Feb 50 | 0 |
| The Admin verifies a second Deposit of 130 | Jan 0, Feb 0 | 80 |
| The Admin refunds 30 | Jan 0, Feb 0 | 50 |
| March starts at the new rate | Jan 0, Feb 0, Mar 70 | 0 |

## Decisions so far

If any month from the joining month through the calculation month lacks a Dues rate, mark each affected month as “rate missing”. Withhold the final amount owed and remaining Credit until the Admin supplies rates covering all missing months. For months before the first gap, calculate settled and outstanding normally. From the first gap onward, report the charge wherever its rate is known, and mark settled and outstanding unavailable until the gap is filled. Then calculate settlement oldest month first.

For example, a Member joins in January and the first recorded rate is 120 rupiah from March. January and February both show “rate missing”. March shows its charge of 120. Settled and outstanding are unavailable for all three months. With 250 rupiah in verified Deposits and no Refunds, the final amount owed and Credit are both unavailable. Once the Admin supplies a rate of 100 covering January and February, total Dues through March are 320, the outstanding amount is 70 and Credit is 0.

Once a Dues rate is in force, the Admin may schedule a change only for a future month. The Admin may still fill a month that has no rate. If January Dues were 100 and a Member settled them in full, an attempt in March to change January to 120 must leave January’s charge at 100 and its outstanding amount at zero.

The fund uses Indonesian rupiah (IDR). Express all monetary amounts as whole rupiah. Accept 10500 rupiah. Reject a fractional amount such as 10500.50 rupiah without rounding it.

At verification, the Admin uses a date picker to confirm the actual payment date. The Member may send proof directly to the Admin, for example through WhatsApp. The application records the verification time when the Admin confirms the Deposit. Include the Deposit in Dues settlement, Credit and Balance from that instant.

For a January 31 payment verified on February 2, the January 31 statement excludes the Deposit even when reopened later. From verification on February 2, the current statement applies the Deposit to the oldest unpaid Dues. The Deposit retains January 31 as its payment date.

A Refund reduces the Member’s Credit and the fund Balance when the Admin confirms the Refund in the application. If the Admin returns Rp50,000 on March 31 and confirms it on April 2, the March 31 statement keeps its original amounts. The reduction takes effect on April 2.

The configurable reminder day does not change when monthly Dues accrue. For example, April Dues of Rp200,000 accrue on April 1. With no earlier arrears or Credit, a verified Rp50,000 Deposit on April 20 leaves Rp150,000 outstanding. If the reminder day is 25, the April reminder starts on April 25 for that Rp150,000.

## Verification

Cover the worked examples, an excluded pending or rejected Deposit, a pre-join month, missing rates, and confirmations immediately before and at local midnight. Run the project checks:

```sh
make test
go test -race ./...
```
