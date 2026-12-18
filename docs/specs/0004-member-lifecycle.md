# 0004 Member lifecycle

## Goal

Let the Admin correct a Member’s first Dues month, deactivate the Member and welcome them back under the same identity. A statement must explain what the fund knew at its cutoff, even after a correction.

## Non-goals

Deposit review, Refund execution, reminder delivery, exports and an audit-log browsing API belong to their respective specs. This milestone defines the membership inputs those features consume.

## Design choice

Keep the current User row for authentication and append a dated history of membership changes for statements. Editing only the User row would make a reopened statement use today’s joining month. Freezing the joining month at approval would preserve history but leave an input mistake on every subsequent statement. Separate the month a correction describes from the instant the Admin recorded it. [Bitemporal history](https://martinfowler.com/articles/bitemporal-history.html)

## Acceptance criteria

1. **Admin commands.** Use `PUT /api/v1/admin/members/{id}/joined-period` with `{"joined_period":"2026-01"}` and `PUT /api/v1/admin/members/{id}/status` with `{"status":"active"}` or `{"status":"inactive"}`. Return 200 with the User in the same envelope as Registration approval. Apply [auth](0002-auth.md) authentication, authorization and JSON error conventions. Return 404 `NOT_FOUND` for an unknown ID or the Admin, 409 `NOT_APPROVED` for a pending Registration and 422 `VALIDATION_FAILED` for invalid field values. Publish both contracts in OpenAPI.
2. **Joining month.** For an approved active or inactive Member, allow moving the initial month earlier or later, within the bounds of [0002](0002-auth.md) AC-7, 2000-01 through the current WIB month inclusive. If the first active period has closed, its final chargeable month is also an upper bound. Keep subsequent departures and returns at their recorded dates. Accept a correction even after money has been recorded. Recalculate eligible monthly charges and allocate verified funds less completed Refunds oldest first under [0003](0003-dues-and-credit.md). A correction produces no cash movement.
3. **Departure and return.** Deactivation takes effect for access immediately upon commit. Charge full Dues through the departure month. Charge zero in each full month away, even if no Dues rate covers that month. Reactivation restores the same Member ID and charges full Dues from the return month. Count each eligible month once across all active periods. Use the server’s confirmation time in Asia/Jakarta for both transitions. At 00:00 WIB on May 1, deactivation includes May under the departure-month rule. The Admin cannot backdate a status transition.
4. **Access.** Revoke all of the Member’s sessions on deactivation. Sign-in while inactive follows [0002](0002-auth.md) AC-11. A previously issued session returns 401 `UNAUTHENTICATED`, including after reactivation. The Member can sign in again after returning. Other Members retain the fund transparency defined in [0001](0001-fund-domain.md), including the inactive Member’s verified history.
5. **Money while inactive.** Preserve outstanding Dues and Credit. Deactivation creates no Refund and forgives no debt. The Admin may review a Deposit submitted before departure. A verification still takes effect at confirmation, even while the Member is inactive. The Admin can refund available Credit subject to the Balance limit. Unused Credit carries into a return month. When a correction introduces a missing rate, apply 0003’s missing-rate rule only to chargeable months and withhold Refund authorization until Credit is known.
6. **Historical statements.** Record approval, joining-month corrections and status transitions with the Member, actor, confirmation instant, stable sequence and before/after values. An as-of statement uses changes known at its cutoff and financial events within that same cutoff. A daily close excludes a change at the following midnight. Reopening an earlier statement yields the original lifecycle inputs. Approval under [0002](0002-auth.md) AC-7 writes the approval record in the same transaction, with the joining month the Admin chose.
7. **Migration.** Existing Users have current status and joining month but lack a reliable status-transition history in the auth schema. At migration, capture a baseline for each approved Member using the stored values, migration time and a system attribution. Preserve IDs, credentials and existing active sessions. For the opening calculation assume continuous membership from the stored joining month through the baseline month, including for an already inactive Member. Flag this assumption in the baseline. For pre-baseline cutoffs report lifecycle history unavailable for those Members. Exclude pending Users and the Admin. For later approvals, cutoffs before actual approval show no approved Member.
8. **Atomicity and retries.** In one transaction serialize changes on the Member row, validate the latest state, write the current state and history, and revoke sessions when applicable. Sign-in under [0002](0002-auth.md) AC-10 takes the same Member row lock before it issues a session, so a session is never issued to a Member being deactivated. Repeated writes of the current value return 200 with no additional history entry. Concurrent conflicting commands take effect in serialized order. An aborted write exposes no partial change. Refund authorization and lifecycle correction must likewise observe a serial order, as [0006](0006-expenses-and-refunds.md) AC-4 requires. [PostgreSQL row locks](https://www.postgresql.org/docs/current/explicit-locking.html#LOCKING-ROWS)

## Worked statements

Assume Rp200,000 monthly Dues throughout. Each row is a separate case.

| Case | Expected result |
|---|---|
| A February joiner pays Rp200,000 in February. On March 5 the Admin corrects the start to January. | February 28 still shows February paid. On March 5 January is paid, February and March each owe Rp200,000, and Credit is zero. |
| A January joiner has Rp600,000 verified through March. In March the Admin corrects the start to February. | February and March are paid. Credit becomes Rp200,000. Balance does not change. |
| A January joiner leaves February 10 with Rp300,000 verified and Rp50,000 pending. The Admin verifies the remainder in March. | At departure February owes Rp100,000. After verification February owes Rp50,000. March adds no Dues. |
| A Member leaves February 10 with Rp250,000 Credit, receives a confirmed Rp30,000 Refund in March and returns April 12. | March ends with Rp220,000 Credit. April Dues consume Rp200,000, leaving Rp20,000 Credit. |
| A Member leaves and returns twice in April. | April has one Rp200,000 charge. Only a fresh session after the last return grants access. |

## Verification

During implementation, exercise the commands through the HTTP handler and the real PostgreSQL integration harness. Cover the worked statements, approval bounds, missing rates, baseline migration and the WIB midnight boundary. Race 20 identical deactivations against sign-in, verify exactly one deactivation record and confirm every pre-deactivation session stays revoked after return. Inject a history-write failure and verify rollback of both status and session revocation.

```sh
make test
go test -race ./...
make test-integration
```
