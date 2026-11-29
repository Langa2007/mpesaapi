package main

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math/rand"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Config struct {
	Port, Mode, DarajaEnv, ConsumerKey, ConsumerSecret, ShortCode, Passkey, CallbackURL, TimeoutURL, WebhookSecret, FrontendOrigin string
	MockAuto                                                                                                                       bool
}
type Payment struct {
	ID                string    `json:"id"`
	Phone             string    `json:"phone"`
	Amount            int       `json:"amount"`
	AccountReference  string    `json:"accountReference"`
	Description       string    `json:"description"`
	Status            string    `json:"status"`
	CheckoutRequestID string    `json:"checkoutRequestId,omitempty"`
	MerchantRequestID string    `json:"merchantRequestId,omitempty"`
	Receipt           string    `json:"receipt,omitempty"`
	ResultDescription string    `json:"resultDescription,omitempty"`
	CreatedAt         time.Time `json:"createdAt"`
	UpdatedAt         time.Time `json:"updatedAt"`
}
type Store struct {
	mu         sync.RWMutex
	byID       map[string]*Payment
	byCheckout map[string]string
}

func newStore() *Store { return &Store{byID: map[string]*Payment{}, byCheckout: map[string]string{}} }
func (s *Store) save(p *Payment) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.byID[p.ID] = p
	if p.CheckoutRequestID != "" {
		s.byCheckout[p.CheckoutRequestID] = p.ID
	}
}
func (s *Store) get(id string) *Payment {
	s.mu.RLock()
	defer s.mu.RUnlock()
	p := s.byID[id]
	if p == nil {
		return nil
	}
	c := *p
	return &c
}
func (s *Store) checkout(id string) *Payment {
	s.mu.RLock()
	defer s.mu.RUnlock()
	p := s.byID[s.byCheckout[id]]
	if p == nil {
		return nil
	}
	c := *p
	return &c
}
func (s *Store) list() []Payment {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Payment, 0, len(s.byID))
	for _, p := range s.byID {
		out = append(out, *p)
	}
	return out
}
func (s *Store) updateCheckout(id string, fn func(*Payment)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if key := s.byCheckout[id]; key != "" {
		if p := s.byID[key]; p != nil {
			fn(p)
			p.UpdatedAt = time.Now().UTC()
		}
	}
}

type Server struct {
	cfg    Config
	store  *Store
	client *http.Client
}

func main() {
	c := loadConfig()
	s := &Server{cfg: c, store: newStore(), client: &http.Client{Timeout: 20 * time.Second}}
	m := http.NewServeMux()
	m.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		jsonOut(w, 200, map[string]any{"status": "ok", "mode": c.Mode})
	})
	m.HandleFunc("GET /api/v1/payments", s.list)
	m.HandleFunc("POST /api/v1/payments/stk-push", s.push)
	m.HandleFunc("GET /api/v1/payments/{id}", s.get)
	m.HandleFunc("POST /api/v1/payments/{id}/mock-result", s.mockResult)
	m.HandleFunc("POST /api/v1/callbacks/mpesa/stk", s.callback)
	m.HandleFunc("POST /api/v1/callbacks/mpesa/timeout", s.timeout)
	m.HandleFunc("POST /api/v1/webhooks/test", s.webhook)
	log.Printf("Go M-Pesa API listening on :%s mode=%s", c.Port, c.Mode)
	log.Fatal(http.ListenAndServe(":"+c.Port, cors(c.FrontendOrigin, m)))
}
func loadConfig() Config {
	g := func(k, d string) string {
		if x := os.Getenv(k); x != "" {
			return x
		}
		return d
	}
	b, _ := strconv.ParseBool(g("MOCK_AUTO_COMPLETE", "true"))
	return Config{g("PORT", "8080"), strings.ToLower(g("PAYMENT_MODE", "mock")), g("DARAJA_ENV", "sandbox"), g("DARAJA_CONSUMER_KEY", ""), g("DARAJA_CONSUMER_SECRET", ""), g("DARAJA_SHORTCODE", "174379"), g("DARAJA_PASSKEY", ""), g("DARAJA_CALLBACK_URL", ""), g("DARAJA_TIMEOUT_URL", ""), g("WEBHOOK_SECRET", "dev-only-change-me"), g("FRONTEND_ORIGIN", "http://localhost:5173"), b}
}
func cors(origin string, n http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", origin)
		w.Header().Set("Vary", "Origin")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		if r.Method == "OPTIONS" {
			w.WriteHeader(204)
			return
		}
		n.ServeHTTP(w, r)
	})
}
func jsonOut(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
func decode(r *http.Request, v any) error {
	defer r.Body.Close()
	d := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	d.DisallowUnknownFields()
	return d.Decode(v)
}
func (s *Server) list(w http.ResponseWriter, r *http.Request) {
	jsonOut(w, 200, map[string]any{"payments": s.store.list()})
}
func (s *Server) get(w http.ResponseWriter, r *http.Request) {
	p := s.store.get(r.PathValue("id"))
	if p == nil {
		jsonOut(w, 404, map[string]string{"error": "payment not found"})
		return
	}
	jsonOut(w, 200, p)
}
func (s *Server) push(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Phone            string `json:"phone"`
		Amount           int    `json:"amount"`
		AccountReference string `json:"accountReference"`
		Description      string `json:"description"`
	}
	if e := decode(r, &in); e != nil {
		jsonOut(w, 400, map[string]string{"error": "invalid JSON"})
		return
	}
	phone, e := normalizePhone(in.Phone)
	if e != nil {
		jsonOut(w, 400, map[string]string{"error": e.Error()})
		return
	}
	if in.Amount < 1 || in.Amount > 250000 {
		jsonOut(w, 400, map[string]string{"error": "amount must be KES 1–250,000"})
		return
	}
	if in.AccountReference == "" {
		in.AccountReference = "ORDER-" + strconv.FormatInt(time.Now().Unix(), 10)
	}
	if len(in.AccountReference) > 12 {
		jsonOut(w, 400, map[string]string{"error": "accountReference max 12 characters"})
		return
	}
	if in.Description == "" {
		in.Description = "Payment"
	}
	if len(in.Description) > 13 {
		jsonOut(w, 400, map[string]string{"error": "description max 13 characters"})
		return
	}
	now := time.Now().UTC()
	p := &Payment{ID: randomID(), Phone: phone, Amount: in.Amount, AccountReference: in.AccountReference, Description: in.Description, Status: "pending", CreatedAt: now, UpdatedAt: now}
	if s.cfg.Mode == "daraja" {
		if e = s.darajaPush(p); e != nil {
			jsonOut(w, 502, map[string]string{"error": "Daraja request failed", "details": e.Error()})
			return
		}
	} else {
		p.CheckoutRequestID = "MOCK-" + p.ID
		p.MerchantRequestID = "MOCK-MERCHANT-" + p.ID
		p.ResultDescription = "Mock STK prompt created"
	}
	s.store.save(p)
	if s.cfg.Mode == "mock" && s.cfg.MockAuto {
		go func(id string) {
			time.Sleep(5 * time.Second)
			s.store.updateCheckout("MOCK-"+id, func(p *Payment) {
				if p.Status == "pending" {
					p.Status = "paid"
					p.Receipt = "MOCK" + strings.ToUpper(randomID()[:8])
					p.ResultDescription = "Mock payment completed"
				}
			})
		}(p.ID)
	}
	jsonOut(w, 201, map[string]any{"payment": p, "message": "STK Push initiated. Customer authorizes on their M-Pesa handset; never collect their PIN here."})
}
func (s *Server) mockResult(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Mode != "mock" {
		jsonOut(w, 403, map[string]string{"error": "mock results disabled"})
		return
	}
	var in struct {
		Result string `json:"result"`
	}
	if decode(r, &in) != nil {
		jsonOut(w, 400, map[string]string{"error": "invalid JSON"})
		return
	}
	p := s.store.get(r.PathValue("id"))
	if p == nil {
		jsonOut(w, 404, map[string]string{"error": "payment not found"})
		return
	}
	s.store.updateCheckout(p.CheckoutRequestID, func(p *Payment) {
		if in.Result == "success" {
			p.Status = "paid"
			p.Receipt = "MOCK" + strings.ToUpper(randomID()[:8])
			p.ResultDescription = "Mock payment successful"
		} else {
			p.Status = "failed"
			p.ResultDescription = "Mock payment cancelled or failed"
		}
	})
	jsonOut(w, 200, s.store.get(p.ID))
}
func (s *Server) callback(w http.ResponseWriter, r *http.Request) {
	var v struct {
		Body struct {
			Callback struct {
				MerchantRequestID string `json:"MerchantRequestID"`
				CheckoutRequestID string `json:"CheckoutRequestID"`
				ResultCode        int    `json:"ResultCode"`
				ResultDesc        string `json:"ResultDesc"`
				Metadata          struct {
					Items []struct {
						Name  string `json:"Name"`
						Value any    `json:"Value"`
					} `json:"Item"`
				} `json:"CallbackMetadata"`
			} `json:"stkCallback"`
		} `json:"Body"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&v) != nil {
		jsonOut(w, 400, map[string]string{"error": "invalid callback payload"})
		return
	}
	c := v.Body.Callback
	s.store.updateCheckout(c.CheckoutRequestID, func(p *Payment) {
		p.MerchantRequestID = c.MerchantRequestID
		p.ResultDescription = c.ResultDesc
		if c.ResultCode == 0 {
			p.Status = "paid"
		} else {
			p.Status = "failed"
		}
		for _, i := range c.Metadata.Items {
			if i.Name == "MpesaReceiptNumber" {
				p.Receipt = fmt.Sprint(i.Value)
			}
		}
	})
	jsonOut(w, 200, map[string]string{"ResultCode": "0", "ResultDesc": "Accepted"})
}
func (s *Server) timeout(w http.ResponseWriter, r *http.Request) {
	jsonOut(w, 200, map[string]string{"ResultCode": "0", "ResultDesc": "Timeout received"})
}
func (s *Server) webhook(w http.ResponseWriter, r *http.Request) {
	var in struct {
		URL   string `json:"url"`
		Event string `json:"event"`
	}
	if decode(r, &in) != nil || !strings.HasPrefix(in.URL, "https://") {
		jsonOut(w, 400, map[string]string{"error": "valid HTTPS URL required"})
		return
	}
	body, _ := json.Marshal(map[string]any{"event": in.Event, "id": "evt_dummy_001", "createdAt": time.Now().UTC(), "data": map[string]string{"status": "paid", "receipt": "MOCK123ABC"}})
	mac := hmac.New(sha256.New, []byte(s.cfg.WebhookSecret))
	mac.Write(body)
	req, _ := http.NewRequestWithContext(r.Context(), "POST", in.URL, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Webhook-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	resp, e := s.client.Do(req)
	if e != nil {
		jsonOut(w, 502, map[string]string{"error": "webhook delivery failed", "details": e.Error()})
		return
	}
	defer resp.Body.Close()
	jsonOut(w, 200, map[string]any{"sent": true, "statusCode": resp.StatusCode})
}
func (s *Server) darajaPush(p *Payment) error {
	if s.cfg.ConsumerKey == "" || s.cfg.ConsumerSecret == "" || s.cfg.Passkey == "" || s.cfg.CallbackURL == "" {
		return errors.New("Daraja credentials and public callback URL are required")
	}
	base := "https://sandbox.safaricom.co.ke"
	if s.cfg.DarajaEnv == "production" {
		base = "https://api.safaricom.co.ke"
	}
	token, e := s.token(base)
	if e != nil {
		return e
	}
	ts := time.Now().Format("20060102150405")
	pwd := base64.StdEncoding.EncodeToString([]byte(s.cfg.ShortCode + s.cfg.Passkey + ts))
	payload := map[string]any{"BusinessShortCode": s.cfg.ShortCode, "Password": pwd, "Timestamp": ts, "TransactionType": "CustomerPayBillOnline", "Amount": p.Amount, "PartyA": p.Phone, "PartyB": s.cfg.ShortCode, "PhoneNumber": p.Phone, "CallBackURL": s.cfg.CallbackURL, "AccountReference": p.AccountReference, "TransactionDesc": p.Description}
	raw, _ := json.Marshal(payload)
	req, e := http.NewRequest("POST", base+"/mpesa/stkpush/v1/processrequest", bytes.NewReader(raw))
	if e != nil {
		return e
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, e := s.client.Do(req)
	if e != nil {
		return e
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 300 {
		return fmt.Errorf("Daraja HTTP %d: %s", resp.StatusCode, b)
	}
	var out struct {
		MerchantRequestID   string `json:"MerchantRequestID"`
		CheckoutRequestID   string `json:"CheckoutRequestID"`
		ResponseCode        string `json:"ResponseCode"`
		ResponseDescription string `json:"ResponseDescription"`
	}
	if e = json.Unmarshal(b, &out); e != nil {
		return e
	}
	if out.ResponseCode != "0" {
		return fmt.Errorf("Daraja rejected: %s", out.ResponseDescription)
	}
	p.MerchantRequestID = out.MerchantRequestID
	p.CheckoutRequestID = out.CheckoutRequestID
	p.ResultDescription = out.ResponseDescription
	return nil
}
func (s *Server) token(base string) (string, error) {
	req, e := http.NewRequest("GET", base+"/oauth/v1/generate?grant_type=client_credentials", nil)
	if e != nil {
		return "", e
	}
	req.SetBasicAuth(s.cfg.ConsumerKey, s.cfg.ConsumerSecret)
	resp, e := s.client.Do(req)
	if e != nil {
		return "", e
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return "", fmt.Errorf("OAuth HTTP %d", resp.StatusCode)
	}
	var v struct {
		AccessToken string `json:"access_token"`
	}
	e = json.NewDecoder(resp.Body).Decode(&v)
	return v.AccessToken, e
}
func normalizePhone(v string) (string, error) {
	v = strings.NewReplacer(" ", "", "+", "", "-", "", "(", "", ")", "").Replace(v)
	if strings.HasPrefix(v, "0") {
		v = "254" + v[1:]
	}
	if len(v) == 9 && (v[0] == '7' || v[0] == '1') {
		v = "254" + v
	}
	if len(v) != 12 || !strings.HasPrefix(v, "254") {
		return "", errors.New("phone must be 07XXXXXXXX, 01XXXXXXXX or 254XXXXXXXXX")
	}
	for _, c := range v {
		if c < '0' || c > '9' {
			return "", errors.New("phone must contain digits only")
		}
	}
	return v, nil
}
func randomID() string {
	const chars = "0123456789abcdef"
	b := make([]byte, 16)
	r := rand.New(rand.NewSource(time.Now().UnixNano()))
	for i := range b {
		b[i] = chars[r.Intn(len(chars))]
	}
	return string(b)
}

func (s *Server) ackCallback(w http.ResponseWriter, r *http.Request) {
	_, _ = io.Copy(io.Discard, io.LimitReader(r.Body, 1<<20))
	_ = r.Body.Close()
	jsonOut(w, 200, map[string]string{"ResultCode": "0", "ResultDesc": "Dummy callback acknowledged"})
}
