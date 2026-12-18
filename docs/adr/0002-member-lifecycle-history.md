# Membership changes are an append-only history beside the current User row

A statement reopened after a joining-month correction or a departure must show what the fund knew at its cutoff. Editing only the `users` row would make every old statement use today's joining month, and freezing the joining month at approval would leave an input mistake on every later statement. The `users` row keeps the current status and joining month for authentication, and `member_changes` appends one row per approval, correction, transition and migration baseline, with the month it describes kept apart from the instant the Admin confirmed it.

## Consequences

A change writes the `users` row and its history row in one transaction under the Member row lock, so the two cannot drift. Statements replay the history instead of reading `users`. Members that existed before the table carry a baseline row that assumes continuous membership, so earlier cutoffs report lifecycle history as unavailable.
