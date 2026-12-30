//go:build integration

package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"strings"
	"testing"
	"time"

	"github.com/yeremi777/fund-storage/docs"
	"github.com/yeremi777/fund-storage/internal/audit"
	"github.com/yeremi777/fund-storage/internal/auth"
	"github.com/yeremi777/fund-storage/internal/database/dbtest"
	"github.com/yeremi777/fund-storage/internal/deposits"
	"github.com/yeremi777/fund-storage/internal/httpx"
	"github.com/yeremi777/fund-storage/internal/ledger"
	"github.com/yeremi777/fund-storage/internal/outflows"
	"github.com/yeremi777/fund-storage/internal/rates"
	"github.com/yeremi777/fund-storage/internal/settings"
	"github.com/yeremi777/fund-storage/internal/status"
)

func TestMemberHTTPFlow(t *testing.T) {
	pool, _ := dbtest.Migrated(t)
	admin, err := auth.NewAdmin("admin", "correct horse password")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := auth.NewRepository(pool).SeedAdmin(context.Background(), admin); err != nil {
		t.Fatal(err)
	}
	var adminID string
	if err := pool.QueryRow(context.Background(), "SELECT id FROM users WHERE role = 'admin'").Scan(&adminID); err != nil {
		t.Fatal(err)
	}
	today := time.Now().In(time.FixedZone("WIB", 7*3600)).Format(time.DateOnly)
	month := today[:7]
	if _, err := pool.Exec(context.Background(), "INSERT INTO dues_rates (from_period, amount, actor_id) VALUES ($1::date, 200000, $2)", month+"-01", adminID); err != nil {
		t.Fatal(err)
	}
	authHandler := auth.NewHandler(auth.NewRepository(pool), []byte(strings.Repeat("j", 32)))
	server := httptest.NewServer(httpx.Handler(pool, docs.Spec(), func(mux httpx.Mux) {
		authHandler.Register(mux)
		deposits.NewHandler(deposits.NewRepository(pool), authHandler.Require, authHandler.RequireAdmin).Register(mux)
		outflows.NewHandler(outflows.NewRepository(pool), authHandler.Require, authHandler.RequireAdmin).Register(mux)
		rates.NewHandler(rates.NewRepository(pool), authHandler.Require, authHandler.RequireAdmin).Register(mux)
		settings.NewHandler(settings.NewRepository(pool), authHandler.Require, authHandler.RequireAdmin).Register(mux)
		status.NewHandler(status.NewRepository(pool), authHandler.Require).Register(mux)
		audit.NewHandler(audit.NewRepository(pool), authHandler.RequireAdmin).Register(mux)
		ledger.NewHandler(ledger.NewRepository(pool), authHandler.Require).Register(mux)
	}))
	defer server.Close()
	client := &http.Client{Timeout: 10 * time.Second}
	type session struct{ Token, Hash string }
	send := func(method, path string, body []byte, contentType string, s session, key string, want int) []byte {
		t.Helper()
		req, err := http.NewRequest(method, server.URL+path, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		if s.Token != "" {
			req.Header.Set("Authorization", "Bearer "+s.Token)
			req.Header.Set("x-session-hash", s.Hash)
		}
		if key != "" {
			req.Header.Set("Idempotency-Key", key)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		result, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != want {
			t.Fatalf("%s %s = %d %s, want %d", method, path, resp.StatusCode, result, want)
		}
		return result
	}
	decode := func(raw []byte) map[string]any {
		t.Helper()
		var value map[string]any
		if err := json.Unmarshal(raw, &value); err != nil {
			t.Fatal(err)
		}
		return value
	}
	login := func(username, password string) session {
		t.Helper()
		raw, _ := json.Marshal(map[string]string{"username": username, "password": password})
		v := decode(send("POST", "/api/v1/auth/login", raw, "application/json", session{}, "", 200))
		return session{Token: v["access_token"].(string), Hash: v["session_hash"].(string)}
	}
	form := func(fields map[string]string) ([]byte, string) {
		t.Helper()
		var buf bytes.Buffer
		w := multipart.NewWriter(&buf)
		for k, v := range fields {
			if err := w.WriteField(k, v); err != nil {
				t.Fatal(err)
			}
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes(), w.FormDataContentType()
	}
	receipt := []byte("%PDF-1.4\n1 0 obj\n<< /Type /Catalog >>\nendobj\ntrailer\n<< /Root 1 0 R >>\n%%EOF\n")
	proofForm := func(fields map[string]string) ([]byte, string) {
		var buf bytes.Buffer
		w := multipart.NewWriter(&buf)
		for k, v := range fields {
			if err := w.WriteField(k, v); err != nil {
				t.Fatal(err)
			}
		}
		header := textproto.MIMEHeader{"Content-Disposition": {`form-data; name="proof"; filename="receipt.pdf"`}, "Content-Type": {"application/pdf"}}
		part, err := w.CreatePart(header)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = part.Write(receipt); err != nil {
			t.Fatal(err)
		}
		if err = w.Close(); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes(), w.FormDataContentType()
	}
	adminSession := login("admin", "correct horse password")
	registered := decode(send("POST", "/api/v1/auth/register", []byte(`{"username":"alice","password":"member password 123","name":"Alice"}`), "application/json", session{}, "", 201))
	memberID := registered["user"].(map[string]any)["id"].(string)
	send("POST", "/api/v1/admin/registrations/"+memberID+"/approve", []byte(`{"joined_period":"`+month+`"}`), "application/json", adminSession, "", 200)
	memberSession := login("alice", "member password 123")
	directory := send("GET", "/api/v1/members", nil, "", memberSession, "", 200)
	if !bytes.Contains(directory, []byte(memberID)) {
		t.Fatalf("directory %s", directory)
	}
	statementPath := "/api/v1/members/" + memberID + "/statement"
	if v := decode(send("GET", statementPath, nil, "", memberSession, "", 200)); v["outstanding_total"] != float64(200000) {
		t.Fatalf("opening statement %+v", v)
	}
	depositBody, depositType := form(map[string]string{"amount": "500000", "method": "cash", "payment_date": today})
	key := "00000000-0000-4000-8000-000000000001"
	d := decode(send("POST", "/api/v1/deposits", depositBody, depositType, memberSession, key, 201))
	depositID := d["id"].(string)
	if retry := decode(send("POST", "/api/v1/deposits", depositBody, depositType, memberSession, key, 200)); retry["id"] != depositID {
		t.Fatalf("retry %+v", retry)
	}
	approvalBody, approvalType := form(map[string]string{"payment_date": today, "verification_note": "Received and checked."})
	send("POST", "/api/v1/admin/deposits/"+depositID+"/approve", approvalBody, approvalType, adminSession, "", 200)
	if v := decode(send("GET", statementPath, nil, "", memberSession, "", 200)); v["credit"] != float64(300000) {
		t.Fatalf("funded statement %+v", v)
	}
	expenseBody, expenseType := form(map[string]string{"verification_note": "Paid and checked.", "amount": "20000", "category": "food", "recipient": "Shop", "description": "Supplies", "expense_date": today})
	expense := decode(send("POST", "/api/v1/admin/expenses", expenseBody, expenseType, adminSession, "00000000-0000-4000-8000-000000000002", 201))
	refundBody, refundType := proofForm(map[string]string{"member_id": memberID, "amount": "50000", "refund_date": today})
	refund := decode(send("POST", "/api/v1/admin/refunds", refundBody, refundType, adminSession, "00000000-0000-4000-8000-000000000003", 201))
	refundProof := "/api/v1/refunds/" + refund["id"].(string) + "/proof"
	for _, caller := range []session{adminSession, memberSession} {
		if got := send("GET", refundProof, nil, "", caller, "", 200); !bytes.Equal(got, receipt) {
			t.Fatal("refund proof differs")
		}
	}

	if v := decode(send("GET", statementPath, nil, "", memberSession, "", 200)); v["credit"] != float64(250000) {
		t.Fatalf("refunded statement %+v", v)
	}
	if v := decode(send("GET", "/api/v1/ledger", nil, "", memberSession, "", 200)); v["closing_balance"] != float64(430000) {
		t.Fatalf("ledger %+v", v)
	}
	send("GET", "/api/v1/reports?format=pdf", nil, "", memberSession, "", 200)
	send("GET", "/api/v1/reports?format=xlsx", nil, "", memberSession, "", 200)
	request := decode(send("POST", "/api/v1/withdrawals", []byte(`{"requested_amount":400000}`), "application/json", memberSession, "00000000-0000-4000-8000-000000000004", 201))
	withdrawalID := request["id"].(string)
	send("POST", "/api/v1/withdrawals", []byte(`{"requested_amount":20000}`), "application/json", memberSession, "00000000-0000-4000-8000-000000000005", 409)
	payoutBody, payoutType := form(map[string]string{"approved_amount": "300000", "payout_date": today, "verification_note": "Member confirmed receipt."})
	send("POST", "/api/v1/admin/withdrawals/"+withdrawalID+"/approve", payoutBody, payoutType, adminSession, "", 200)
	send("POST", "/api/v1/admin/withdrawals/"+withdrawalID+"/approve", payoutBody, payoutType, adminSession, "", 409)
	if v := decode(send("GET", statementPath, nil, "", memberSession, "", 200)); v["credit"] != float64(0) || v["personal_balance"] != float64(150000) || v["total_withdrawals"] != float64(300000) {
		t.Fatalf("withdrawal statement %+v", v)
	}
	if v := decode(send("GET", "/api/v1/ledger", nil, "", memberSession, "", 200)); v["closing_balance"] != float64(130000) {
		t.Fatalf("withdrawal ledger %+v", v)
	}
	send("GET", "/api/v1/withdrawals/"+withdrawalID+"/evidence", nil, "", memberSession, "", 200)
	bob := decode(send("POST", "/api/v1/auth/register", []byte(`{"username":"bob","password":"member password 123","name":"Bob"}`), "application/json", session{}, "", 201))
	bobID := bob["user"].(map[string]any)["id"].(string)
	send("POST", "/api/v1/admin/registrations/"+bobID+"/approve", []byte(`{"joined_period":"`+month+`"}`), "application/json", adminSession, "", 200)
	bobSession := login("bob", "member password 123")
	send("GET", "/api/v1/withdrawals/"+withdrawalID+"/evidence", nil, "", bobSession, "", 404)
	send("GET", "/api/v1/refunds/"+refund["id"].(string)+"/evidence", nil, "", bobSession, "", 404)
	send("GET", refundProof, nil, "", bobSession, "", 404)
	send("GET", "/api/v1/deposits/"+depositID+"/evidence", nil, "", bobSession, "", 404)
	if e := decode(send("GET", "/api/v1/expenses/"+expense["id"].(string)+"/evidence", nil, "", bobSession, "", 200)); e["verification_note"] != "Paid and checked." {
		t.Fatalf("expense evidence %+v", e)
	}
	pdf := send("GET", "/api/v1/reports?format=pdf&kind=withdrawal", nil, "", bobSession, "", 200)
	if !bytes.Contains(pdf, []byte("Withdrawal")) || !bytes.Contains(pdf, []byte("300,000")) || bytes.Contains(pdf, []byte("400,000")) || bytes.Contains(pdf, []byte("Member confirmed receipt.")) {
		t.Fatal("invalid withdrawal PDF")
	}
	xlsx := send("GET", "/api/v1/reports?format=xlsx&kind=withdrawal", nil, "", bobSession, "", 200)
	archive, err := zip.NewReader(bytes.NewReader(xlsx), int64(len(xlsx)))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range archive.File {
		if f.Name != "xl/worksheets/sheet1.xml" {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(rc)
		rc.Close()
		if err != nil || !bytes.Contains(data, []byte("300000")) || bytes.Contains(data, []byte("400000")) || bytes.Contains(data, []byte("Member confirmed receipt.")) {
			t.Fatalf("invalid withdrawal sheet %s, %v", data, err)
		}
	}
	// Seven months of dues remain settled after a partial withdrawal.
	firstMonth := time.Now().In(time.FixedZone("WIB", 7*3600))
	firstMonth = time.Date(firstMonth.Year(), firstMonth.Month(), 1, 0, 0, 0, 0, firstMonth.Location()).AddDate(0, -6, 0)
	send("PUT", "/api/v1/admin/dues-rates/"+firstMonth.Format("2006-01"), []byte(`{"amount":200000}`), "application/json", adminSession, "", 200)
	send("PUT", "/api/v1/admin/members/"+bobID+"/joined-period", []byte(`{"joined_period":"`+firstMonth.Format("2006-01")+`"}`), "application/json", adminSession, "", 200)
	remainingExpense, remainingType := form(map[string]string{"amount": "130000", "category": "food", "recipient": "Shop", "description": "Group supplies", "expense_date": today, "verification_note": "Paid and checked."})
	send("POST", "/api/v1/admin/expenses", remainingExpense, remainingType, adminSession, "00000000-0000-4000-8000-000000000010", 201)
	for i := 0; i < 7; i++ {
		amount := "200000"
		if i == 6 {
			amount = "300000"
		}
		date := firstMonth.AddDate(0, i, 0).Format(time.DateOnly)
		body, typ := form(map[string]string{"amount": amount, "method": "bank_transfer", "payment_date": date})
		deposit := decode(send("POST", "/api/v1/deposits", body, typ, bobSession, fmt.Sprintf("00000000-0000-4000-8000-%012d", 20+i), 201))
		approval, typ := form(map[string]string{"payment_date": date, "verification_note": "Transfer checked."})
		send("POST", "/api/v1/admin/deposits/"+deposit["id"].(string)+"/approve", approval, typ, adminSession, "", 200)
	}
	expenseBody, expenseType = form(map[string]string{"amount": "1200000", "category": "other", "recipient": "Group", "description": "Group activity", "expense_date": today, "verification_note": "Paid and checked."})
	send("POST", "/api/v1/admin/expenses", expenseBody, expenseType, adminSession, "00000000-0000-4000-8000-000000000030", 201)
	demoRequest := decode(send("POST", "/api/v1/withdrawals", []byte(`{"requested_amount":1000000}`), "application/json", bobSession, "00000000-0000-4000-8000-000000000031", 201))
	demoID := demoRequest["id"].(string)
	missingBody, missingType := form(map[string]string{"approved_amount": "300000", "payout_date": today})
	send("POST", "/api/v1/admin/withdrawals/"+demoID+"/approve", missingBody, missingType, adminSession, "", 422)
	demoBody, demoType := proofForm(map[string]string{"approved_amount": "300000", "payout_date": today})
	send("POST", "/api/v1/admin/withdrawals/"+demoID+"/approve", demoBody, demoType, adminSession, "", 200)
	demoProof := "/api/v1/withdrawals/" + demoID + "/proof"
	for _, caller := range []session{bobSession, adminSession} {
		if got := send("GET", demoProof, nil, "", caller, "", 200); !bytes.Equal(got, receipt) {
			t.Fatal("withdrawal proof differs")
		}
	}
	send("GET", demoProof, nil, "", memberSession, "", 404)
	demoStatement := decode(send("GET", "/api/v1/members/"+bobID+"/statement", nil, "", bobSession, "", 200))
	if demoStatement["personal_balance"] != float64(1200000) || demoStatement["credit"] != float64(0) || demoStatement["outstanding_total"] != float64(0) || len(demoStatement["months"].([]any)) != 7 {
		t.Fatalf("seven-month demo %+v", demoStatement)
	}
	if v := decode(send("GET", "/api/v1/ledger", nil, "", memberSession, "", 200)); v["closing_balance"] != float64(0) {
		t.Fatalf("demo ledger %+v", v)
	}
	send("GET", "/api/v1/withdrawals/"+demoID+"/evidence", nil, "", memberSession, "", 404)
	send("PUT", "/api/v1/admin/members/"+memberID+"/status", []byte(`{"status":"inactive"}`), "application/json", adminSession, "", 200)
	send("GET", statementPath, nil, "", memberSession, "", 401)
	if v := decode(send("GET", statementPath, nil, "", adminSession, "", 200)); v["credit"] != float64(0) {
		t.Fatalf("inactive statement %+v", v)
	}
}
