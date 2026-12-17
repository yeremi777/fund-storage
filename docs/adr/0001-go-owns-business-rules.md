# Go owns the business rules and PostgreSQL enforces the invariants

The original design put every rule in `SECURITY DEFINER` database functions that only a server key could call. The Go API instead holds the rules in services and repositories with plain SQL, because Go code is easier to test and refactor, and it moves to Neon without provider roles. Money-critical guarantees still live in PostgreSQL: unique keys, partial unique indexes, CHECK constraints and advisory locks taken inside Go transactions, so an application bug cannot count a deposit twice.

## Consequences

The API connects with one database role that can write every table, so a leaked connection setting exposes more than function-only access would. A non-owner role with limited grants is needed before the Neon move. Rules written in Go must keep their matching database constraint.
