//go:build integration

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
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
	approvalBody, approvalType := form(map[string]string{"payment_date": today})
	send("POST", "/api/v1/admin/deposits/"+depositID+"/approve", approvalBody, approvalType, adminSession, "", 200)
	if v := decode(send("GET", statementPath, nil, "", memberSession, "", 200)); v["credit"] != float64(300000) {
		t.Fatalf("funded statement %+v", v)
	}
	expenseBody, expenseType := form(map[string]string{"amount": "20000", "category": "food", "recipient": "Shop", "description": "Supplies", "expense_date": today})
	send("POST", "/api/v1/admin/expenses", expenseBody, expenseType, adminSession, "00000000-0000-4000-8000-000000000002", 201)
	send("POST", "/api/v1/admin/refunds", []byte(`{"member_id":"`+memberID+`","amount":50000,"refund_date":"`+today+`"}`), "application/json", adminSession, "00000000-0000-4000-8000-000000000003", 201)
	if v := decode(send("GET", statementPath, nil, "", memberSession, "", 200)); v["credit"] != float64(250000) {
		t.Fatalf("refunded statement %+v", v)
	}
	if v := decode(send("GET", "/api/v1/ledger", nil, "", memberSession, "", 200)); v["closing_balance"] != float64(430000) {
		t.Fatalf("ledger %+v", v)
	}
	send("GET", "/api/v1/reports?format=pdf", nil, "", memberSession, "", 200)
	send("GET", "/api/v1/reports?format=xlsx", nil, "", memberSession, "", 200)
	send("PUT", "/api/v1/admin/members/"+memberID+"/status", []byte(`{"status":"inactive"}`), "application/json", adminSession, "", 200)
	send("GET", statementPath, nil, "", memberSession, "", 401)
	if v := decode(send("GET", statementPath, nil, "", adminSession, "", 200)); v["credit"] != float64(250000) {
		t.Fatalf("inactive statement %+v", v)
	}
}
