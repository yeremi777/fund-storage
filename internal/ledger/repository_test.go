package ledger

import "testing"

func TestRowBecomesAnEntry(t *testing.T) {
	member := alice
	name := "Alice"
	method := "e_wallet"
	category, recipient, description := "attraction_tickets", "Ancol Park", "Group entry"
	spent := day("2026-04-02")
	paid := at("2026-04-01T03:00:00Z")
	for name2, tc := range map[string]struct {
		row         row
		description string
		inflow      int64
		outflow     int64
		ledgerID    string
	}{
		"deposit": {row{kind: KindDeposit, seq: 3, memberID: &member, memberName: &name, amount: 500, method: &method}, "Deposit by e-wallet", 500, 0, "inflow-3"},
		"cash":    {row{kind: KindDeposit, seq: 4, memberID: &member, memberName: &name, amount: 500, method: ptr("cash")}, "Deposit in cash", 500, 0, "inflow-4"},
		"bank":    {row{kind: KindDeposit, seq: 5, memberID: &member, memberName: &name, amount: 500, method: ptr("bank_transfer")}, "Deposit by bank transfer", 500, 0, "inflow-5"},
		"expense": {row{kind: KindExpense, seq: 2, amount: 70, category: &category, recipient: &recipient, description: &description}, "Group entry (Attraction tickets, Ancol Park)", 0, 70, "outflow-2"},
		"refund":  {row{kind: KindRefund, seq: 9, memberID: &member, memberName: &name, amount: 60}, "Refund", 0, 60, "outflow-9"},
	} {
		t.Run(name2, func(t *testing.T) {
			tc.row.sourceID, tc.row.confirmedAt, tc.row.date = "source", paid, spent
			e := tc.row.entry()
			if e.Description != tc.description || e.Inflow != tc.inflow || e.Outflow != tc.outflow || e.LedgerID() != tc.ledgerID || e.SourceID != "source" || !e.Date.Equal(spent) {
				t.Fatalf("%+v", e)
			}
		})
	}
}
