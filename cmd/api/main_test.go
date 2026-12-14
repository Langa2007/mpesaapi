package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNormalizePhone(t *testing.T) {
	cases := []struct {
		in      string
		want    string
		wantErr bool
	}{
		{"0712345678", "254712345678", false},
		{"0112345678", "254112345678", false},
		{"+254 712 345 678", "254712345678", false},
		{"712345678", "254712345678", false},
		{"112345678", "254112345678", false},
		{"0812345678", "", true},
		{"12345", "", true},
		{"25471234567a", "", true},
	}
	for _, tc := range cases {
		got, err := normalizePhone(tc.in)
		if (err != nil) != tc.wantErr {
			t.Fatalf("normalizePhone(%q) err=%v wantErr=%v", tc.in, err, tc.wantErr)
		}
		if got != tc.want {
			t.Fatalf("normalizePhone(%q)=%q want %q", tc.in, got, tc.want)
		}
	}
}

func TestLoadDotEnv(t *testing.T) {
	dir := t.TempDir()
	envPath := filepath.Join(dir, ".env")
	content := "# comment\nDARAJA_ENV=sandbox\nDARAJA_SHORTCODE=\"174379\"\nEXISTING_VAR=from_file\n"
	if err := os.WriteFile(envPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("EXISTING_VAR", "from_env")
	t.Setenv("DARAJA_SHORTCODE", "")
	loadDotEnv(envPath)
	if got := os.Getenv("DARAJA_SHORTCODE"); got != "174379" {
		t.Fatalf("expected DARAJA_SHORTCODE=174379, got %q", got)
	}
	if got := os.Getenv("EXISTING_VAR"); got != "from_env" {
		t.Fatalf("expected existing env var preserved, got %q", got)
	}
}

func TestConfigMissingPlaceholders(t *testing.T) {
	cfg := Config{
		DarajaEnv:      "sandbox",
		ConsumerKey:    "YOUR_CONSUMER_KEY",
		ConsumerSecret: "secret",
		ShortCode:      "174379",
		Passkey:        "YOUR_LIPA_NA_MPESA_PASSKEY",
		CallbackURL:    "http://localhost:8080/cb",
	}
	missing := cfg.missingConfig()
	if len(missing) != 3 {
		t.Fatalf("expected 3 missing items, got %v", missing)
	}
}

func TestDarajaSandboxDefaults(t *testing.T) {
	t.Setenv("DARAJA_ENV", "")
	t.Setenv("DARAJA_BASE_URL", "")
	cfg := loadConfig()
	if cfg.DarajaEnv != "sandbox" {
		t.Fatalf("expected default env sandbox, got %q", cfg.DarajaEnv)
	}
	s := newServer(cfg)
	if s.darajaBase() != "https://sandbox.safaricom.co.ke" {
		t.Fatalf("unexpected default base: %q", s.darajaBase())
	}
}

func TestSTKPushQueryAndCallbackFlow(t *testing.T) {
	var queryAttempts int
	darajaStub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oauth/v1/generate":
			user, pass, ok := r.BasicAuth()
			if !ok || user != "test-key" || pass != "test-secret" {
				w.WriteHeader(401)
				_, _ = w.Write([]byte(`{"errorCode":"401.002.01","errorMessage":"Invalid credentials"}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]string{
				"access_token": "tok_abc123",
				"expires_in":   "3599",
			})
		case "/mpesa/stkpush/v1/processrequest":
			if r.Header.Get("Authorization") != "Bearer tok_abc123" {
				t.Fatalf("missing bearer token: %q", r.Header.Get("Authorization"))
			}
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			if body["BusinessShortCode"] != "174379" || body["PhoneNumber"] != "254712345678" {
				t.Fatalf("unexpected STK payload: %+v", body)
			}
			ts, _ := body["Timestamp"].(string)
			pwd, _ := body["Password"].(string)
			wantPwd := base64.StdEncoding.EncodeToString([]byte("174379test-passkey" + ts))
			if pwd != wantPwd {
				t.Fatalf("password mismatch: got %q want %q", pwd, wantPwd)
			}
			_ = json.NewEncoder(w).Encode(map[string]string{
				"MerchantRequestID":   "29115-34620561-1",
				"CheckoutRequestID":   "ws_CO_191220191020363925",
				"ResponseCode":        "0",
				"ResponseDescription": "Success. Request accepted for processing",
				"CustomerMessage":     "Success. Request accepted for processing",
			})
		case "/mpesa/stkpushquery/v1/query":
			queryAttempts++
			if queryAttempts == 1 {
				w.WriteHeader(500)
				_ = json.NewEncoder(w).Encode(map[string]string{
					"errorCode":    "500.001.1001",
					"errorMessage": "The transaction is being processed",
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]string{
				"ResponseCode": "0",
				"ResultCode":   "0",
				"ResultDesc":   "The service request is processed successfully.",
			})
		default:
			w.WriteHeader(404)
		}
	}))
	defer darajaStub.Close()

	cfg := Config{
		Port:            "8080",
		DarajaEnv:       "sandbox",
		DarajaBaseURL:   darajaStub.URL,
		ConsumerKey:     "test-key",
		ConsumerSecret:  "test-secret",
		ShortCode:       "174379",
		PartyB:          "174379",
		TransactionType: "CustomerPayBillOnline",
		Passkey:         "test-passkey",
		CallbackURL:     "https://example.com/api/v1/callbacks/mpesa/stk",
		FrontendOrigin:  "http://localhost:5174",
	}
	srv := newServer(cfg)
	h := srv.routes()

	// 1. Health check
	req := httptest.NewRequest("GET", "/health", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("health status=%d", rec.Code)
	}

	// 2. Initiate STK push
	pushBody := `{"phone":"0712345678","amount":100,"accountReference":"ORDER-1001","description":"Order payment"}`
	req = httptest.NewRequest("POST", "/api/v1/payments/stk-push", strings.NewReader(pushBody))
	req.Header.Set("Origin", "http://localhost:5174")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 201 {
		t.Fatalf("push status=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Access-Control-Allow-Origin") != "http://localhost:5174" {
		t.Fatalf("unexpected CORS origin: %q", rec.Header().Get("Access-Control-Allow-Origin"))
	}
	var pushResp struct {
		Payment Payment `json:"payment"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &pushResp); err != nil {
		t.Fatal(err)
	}
	if pushResp.Payment.CheckoutRequestID != "ws_CO_191220191020363925" || pushResp.Payment.Status != "pending" {
		t.Fatalf("unexpected payment: %+v", pushResp.Payment)
	}

	// 3. First query returns 500.001.1001 -> still pending
	req = httptest.NewRequest("POST", "/api/v1/payments/"+pushResp.Payment.ID+"/query", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("query 1 status=%d body=%s", rec.Code, rec.Body.String())
	}
	var q1 Payment
	_ = json.Unmarshal(rec.Body.Bytes(), &q1)
	if q1.Status != "pending" {
		t.Fatalf("expected pending after processing response, got %q", q1.Status)
	}

	// 4. Callback marks paid with receipt
	cbPayload := []byte(`{
		"Body": {"stkCallback": {
			"MerchantRequestID": "29115-34620561-1",
			"CheckoutRequestID": "ws_CO_191220191020363925",
			"ResultCode": 0,
			"ResultDesc": "The service request is processed successfully.",
			"CallbackMetadata": {"Item": [
				{"Name": "Amount", "Value": 100},
				{"Name": "MpesaReceiptNumber", "Value": "NLJ7RT61SV"}
			]}
		}}
	}`)
	req = httptest.NewRequest("POST", "/api/v1/callbacks/mpesa/stk", bytes.NewReader(cbPayload))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("callback status=%d body=%s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest("GET", "/api/v1/payments/"+pushResp.Payment.ID, nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var finalPay Payment
	_ = json.Unmarshal(rec.Body.Bytes(), &finalPay)
	if finalPay.Status != "paid" || finalPay.Receipt != "NLJ7RT61SV" {
		t.Fatalf("unexpected final payment: %+v", finalPay)
	}
}

func TestPushRejectsUnconfiguredCredentials(t *testing.T) {
	cfg := Config{
		Port:           "8080",
		DarajaEnv:      "sandbox",
		ConsumerKey:    "YOUR_CONSUMER_KEY",
		ConsumerSecret: "YOUR_CONSUMER_SECRET",
		ShortCode:      "174379",
		Passkey:        "YOUR_LIPA_NA_MPESA_PASSKEY",
		CallbackURL:    "https://YOUR_PUBLIC_HOST/api/v1/callbacks/mpesa/stk",
	}
	h := newServer(cfg).routes()
	req := httptest.NewRequest("POST", "/api/v1/payments/stk-push", strings.NewReader(`{"phone":"0712345678","amount":10}`))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 400 {
		t.Fatalf("expected 400 for unconfigured credentials, got %d body=%s", rec.Code, rec.Body.String())
	}
}
