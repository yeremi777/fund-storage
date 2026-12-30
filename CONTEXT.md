# Fund Storage

Fund Storage records a group's shared savings: who paid, who still owes and what was spent. It holds no money itself.

## Language

**User**:
A sign-in identity with a username, a password and a role of admin or member.
_Avoid_: account, credential

**Member**:
A User with the member role who owes monthly Dues from their joining month through their departure month and again from each return month.
_Avoid_: anggota, saver

**Admin**:
The single User with the admin role, who verifies Deposits, records Expenses and Refunds, approves Withdrawals, and manages Members; it is not a Member.
_Avoid_: pengelola, treasurer account

**Registration**:
A pending request by a person to become a Member, which the Admin approves or rejects.
_Avoid_: signup, application

**Dues**:
The fixed amount each Member owes for one month, set by the Admin and kept as a history of amounts.
_Avoid_: iuran, kewajiban, installment

**Deposit**:
An amount a Member hands over, counted toward the Balance and the Member's Dues only after the Admin verifies it.
_Avoid_: payment, setoran, transfer

**Credit**:
The portion of Personal Balance available for future Dues or a Refund after all Dues owed so far are settled.
_Avoid_: overpayment, saldo lebih

**Refund**:
Money the Admin returns to a Member out of that Member's Credit.
_Avoid_: pengembalian, reimbursement

**Expense**:
Money the Admin spends from the fund on the group's behalf.
_Avoid_: pengeluaran, withdrawal

**Personal Balance**:
A Member's verified Deposits less completed Refunds and completed Withdrawals.
_Avoid_: Credit, fund balance

**Withdrawal**:
Money the Admin returns from a Member's Personal Balance at the Member's request.
_Avoid_: Refund, Expense

**Balance**:
Verified Deposits minus Expenses, Refunds and completed Withdrawals, visible to every Member.
_Avoid_: saldo, total

**Reminder**:
A flag on a Member's month whose Dues are not fully covered, set for earlier months and from the configured reminder day for the current month.
_Avoid_: notification, alert

**Audit event**:
An append-only record of one confirmed administrative or sign-in action, with its actor, target and time.
_Avoid_: log entry, activity

**Destination account**:
The bank account whose details the Admin currently gives Members for sending money to the fund.
_Avoid_: Member account, User account

## Relationships

- Every **Member** and the **Admin** is exactly one **User**
- An approved **Registration** makes its **User** a **Member** from a chosen month; a rejected one ends
- A **Member** has any number of **Deposits**; each **Deposit** has exactly one **Member**
- Verified **Deposits** settle a **Member's** oldest unpaid **Dues** first; what remains is **Credit**
- A **Refund** belongs to exactly one **Member** and never exceeds that **Member's** **Credit**
- An **Expense** belongs to no **Member**
- A **Withdrawal** belongs to exactly one **Member** and reduces both **Personal Balance** and **Balance** when completed
- An **Expense** reduces **Balance** independently of each Member's **Personal Balance**
- The fund has zero or one current **Destination account**; its account holder is the recipient named on that bank account

## Example dialogue

> **Dev:** "A Member owes 200k for January and deposits 250k. What happens to the extra 50k?"
> **Treasurer:** "It is Credit. It pays part of February automatically, unless I refund it."
> **Dev:** "And if the Member pays 100k twice in January?"
> **Treasurer:** "Once I verify both, January is paid off and the reminder goes away."

## Flagged ambiguities

- "payment" and "deposit" both named a Member's contribution. Resolved: **Deposit** is the term; payment method and payment date are attributes of a **Deposit**.
- "user" named both the login identity and the saver. Resolved: a **User** is the sign-in identity; a **Member** is a **User** with the member role, and the **Admin** is a **User** that is not a **Member**.
- "account holder" was confused with a Member or an active bank-account record. Resolved: it is the recipient name on the **Destination account**; a **Deposit** identifies its **Member** without identifying a receiving bank account.
