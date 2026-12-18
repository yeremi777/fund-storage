package database

// A transaction that writes fund money takes this lock first, and any Member row lock after it.
const FundLock = "SELECT pg_advisory_xact_lock(hashtextextended('fund', 0))"
