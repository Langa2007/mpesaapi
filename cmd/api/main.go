package main

import (
	"bufio"
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Config struct {
	Port            string
	DarajaEnv       string
	DarajaBaseURL   string
	ConsumerKey     string
	ConsumerSecret  string
	ShortCode       string
	PartyB          string
	TransactionType string
	Passkey         string
	CallbackURL     string
	TimeoutURL      string
	WebhookSecret   string
	FrontendOrigin  string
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

func newStore() *Store {
	return &Store{byID: map[string]*Payment{}, byCheckout: map[string]string{}}
}

func (s *Store) save(p *Payment) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := *p
	s.byID[p.ID] = &c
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
	cfg         Config
	store       *Store
	client      *http.Client
	tokenMu     sync.Mutex
	cachedToken string
	tokenExpiry time.Time
}

func newServer(cfg Config) *Server {
	return &Server{
		cfg:    cfg,
		store:  newStore(),
		client: &http.Client{Timeout: 25 * time.Second},
	}
}

func (s *Server) routes() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /health", s.health)
	m.HandleFunc("GET /api/v1/payments", s.list)
	m.HandleFunc("POST /api/v1/payments/stk-push", s.push)
	m.HandleFunc("GET /api/v1/payments/{id}", s.get)
	m.HandleFunc("POST /api/v1/payments/{id}/query", s.query)
	m.HandleFunc("POST /api/v1/callbacks/mpesa/stk", s.callback)
	m.HandleFunc("POST /api/v1/callbacks/mpesa/timeout", s.timeout)
	m.HandleFunc("POST /api/v1/webhooks/test", s.webhook)
	return cors(s.cfg.FrontendOrigin, m)
}

func main() {
	loadDotEnv(".env")
	c := loadConfig()
	s := newServer(c)
	missing := c.missingConfig()
	if len(missing) > 0 {
		log.Printf("WARNING: Daraja sandbox configuration incomplete (%s). Update .env before initiating STK Push.", strings.Join(missing, ", "))
	}
	log.Printf("Go M-Pesa API listening on :%s env=%s base=%s", c.Port, c.DarajaEnv, s.darajaBase())
	log.Fatal(http.ListenAndServe(":"+c.Port, s.routes()))
}

func loadDotEnv(path string) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if len(v) >= 2 && ((v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'')) {
			v = v[1 : len(v)-1]
		}
		if k != "" && os.Getenv(k) == "" {
			_ = os.Setenv(k, v)
		}
	}
	if err := sc.Err(); err != nil {
		log.Printf("warning: reading %s: %v", path, err)
	}
}

func loadConfig() Config {
	g := func(k, d string) string {
		if x := strings.TrimSpace(os.Getenv(k)); x != "" {
			return x
		}
		return d
	}
	shortCode := g("DARAJA_SHORTCODE", "174379")
	env := strings.ToLower(g("DARAJA_ENV", "sandbox"))
	if env != "production" {
		env = "sandbox"
	}
	return Config{
		Port:            g("PORT", "8080"),
		DarajaEnv:       env,
		DarajaBaseURL:   strings.TrimRight(g("DARAJA_BASE_URL", ""), "/"),
		ConsumerKey:     g("DARAJA_CONSUMER_KEY", ""),
		ConsumerSecret:  g("DARAJA_CONSUMER_SECRET", ""),
		ShortCode:       shortCode,
		PartyB:          g("DARAJA_PARTY_B", shortCode),
		TransactionType: g("DARAJA_TRANSACTION_TYPE", "CustomerPayBillOnline"),
		Passkey:         g("DARAJA_PASSKEY", ""),
		CallbackURL:     g("DARAJA_CALLBACK_URL", ""),
		TimeoutURL:      g("DARAJA_TIMEOUT_URL", ""),
		WebhookSecret:   g("WEBHOOK_SECRET", "dev-only-change-me"),
		FrontendOrigin:  g("FRONTEND_ORIGIN", "http://localhost:5174,http://localhost:5173"),
	}
}

func isPlaceholder(val string, markers ...string) bool {
	if strings.TrimSpace(val) == "" {
		return true
	}
	upper := strings.ToUpper(val)
	for _, m := range markers {
		if strings.Contains(upper, m) {
			return true
		}
	}
	return false
}

func (c Config) missingConfig() []string {
	var missing []string
	if isPlaceholder(c.ConsumerKey, "YOUR_CONSUMER_KEY") {
		missing = append(missing, "DARAJA_CONSUMER_KEY")
	}
	if isPlaceholder(c.ConsumerSecret, "YOUR_CONSUMER_SECRET") {
		missing = append(missing, "DARAJA_CONSUMER_SECRET")
	}
	if isPlaceholder(c.Passkey, "YOUR_LIPA_NA_MPESA_PASSKEY") {
		missing = append(missing, "DARAJA_PASSKEY")
	}
	if isPlaceholder(c.CallbackURL, "YOUR_PUBLIC_HOST") || !strings.HasPrefix(c.CallbackURL, "https://") {
		missing = append(missing, "DARAJA_CALLBACK_URL (must be a public https:// URL)")
	}
	if strings.TrimSpace(c.ShortCode) == "" {
		missing = append(missing, "DARAJA_SHORTCODE")
	}
	return missing
}

func (s *Server) darajaBase() string {
	if s.cfg.DarajaBaseURL != "" {
		return s.cfg.DarajaBaseURL
	}
	if s.cfg.DarajaEnv == "production" {
		return "https://api.safaricom.co.ke"
	}
	return "https://sandbox.safaricom.co.ke"
}

func cors(origins string, n http.Handler) http.Handler {
	allowed := strings.Split(origins, ",")
	for i := range allowed {
		allowed[i] = strings.TrimSpace(allowed[i])
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqOrigin := r.Header.Get("Origin")
		allowOrigin := ""
		for _, o := range allowed {
			if o == "*" || (reqOrigin != "" && o == reqOrigin) {
				allowOrigin = o
				break
			}
		}
		if allowOrigin == "" && len(allowed) > 0 && allowed[0] != "" {
			allowOrigin = allowed[0]
		}
		if allowOrigin != "" {
			w.Header().Set("Access-Control-Allow-Origin", allowOrigin)
		}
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

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	missing := s.cfg.missingConfig()
	jsonOut(w, 200, map[string]any{
		"status":     "ok",
		"env":        s.cfg.DarajaEnv,
		"baseUrl":    s.darajaBase(),
		"configured": len(missing) == 0,
		"missing":    missing,
	})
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
	in.AccountReference = strings.TrimSpace(in.AccountReference)
	if in.AccountReference == "" {
		in.AccountReference = "ORD-" + strconv.FormatInt(time.Now().Unix()%10000000, 10)
	}
	if len(in.AccountReference) > 12 {
		jsonOut(w, 400, map[string]string{"error": "accountReference max 12 characters"})
		return
	}
	in.Description = strings.TrimSpace(in.Description)
	if in.Description == "" {
		in.Description = "Payment"
	}
	if len(in.Description) > 13 {
		jsonOut(w, 400, map[string]string{"error": "description max 13 characters"})
		return
	}

	if missing := s.cfg.missingConfig(); len(missing) > 0 {
		msg := fmt.Sprintf("Daraja %s configuration missing in .env: %s", s.cfg.DarajaEnv, strings.Join(missing, ", "))
		log.Printf("STK push blocked: %s", msg)
		jsonOut(w, 400, map[string]string{"error": "Daraja credentials not configured", "details": msg})
		return
	}

	now := time.Now().UTC()
	p := &Payment{
		ID:               randomID(),
		Phone:            phone,
		Amount:           in.Amount,
		AccountReference: in.AccountReference,
		Description:      in.Description,
		Status:           "pending",
		CreatedAt:        now,
		UpdatedAt:        now,
	}

	if e = s.darajaPush(p); e != nil {
		log.Printf("Daraja STK push failed for phone=%s amount=%d: %v", p.Phone, p.Amount, e)
		jsonOut(w, 502, map[string]string{"error": "Daraja STK push failed", "details": e.Error()})
		return
	}

	s.store.save(p)
	log.Printf("Daraja STK push accepted: id=%s checkout=%s merchant=%s phone=%s amount=%d", p.ID, p.CheckoutRequestID, p.MerchantRequestID, p.Phone, p.Amount)
	jsonOut(w, 201, map[string]any{
		"payment": p,
		"message": "STK Push sent via Safaricom " + s.cfg.DarajaEnv + ". Customer authorizes on their M-Pesa handset.",
	})
}

func (s *Server) query(w http.ResponseWriter, r *http.Request) {
	p := s.store.get(r.PathValue("id"))
	if p == nil {
		jsonOut(w, 404, map[string]string{"error": "payment not found"})
		return
	}
	if p.Status == "pending" && p.CheckoutRequestID != "" {
		if err := s.darajaQuery(p); err != nil {
			log.Printf("Daraja STK query failed for checkout=%s: %v", p.CheckoutRequestID, err)
			jsonOut(w, 502, map[string]string{"error": "Daraja status query failed", "details": err.Error()})
			return
		}
		p = s.store.get(p.ID)
	}
	jsonOut(w, 200, p)
}

func (s *Server) callback(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	_ = r.Body.Close()
	if err != nil {
		jsonOut(w, 400, map[string]string{"error": "unable to read callback payload"})
		return
	}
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
	if json.Unmarshal(raw, &v) != nil || v.Body.Callback.CheckoutRequestID == "" {
		jsonOut(w, 400, map[string]string{"error": "invalid callback payload"})
		return
	}
	c := v.Body.Callback
	log.Printf("Daraja STK callback received: checkout=%s resultCode=%d desc=%q", c.CheckoutRequestID, c.ResultCode, c.ResultDesc)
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
	_, _ = io.Copy(io.Discard, io.LimitReader(r.Body, 1<<20))
	_ = r.Body.Close()
	log.Printf("Daraja timeout callback received")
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
	if strings.TrimSpace(in.Event) == "" {
		in.Event = "payment.completed"
	}
	data := map[string]string{"status": "paid"}
	payments := s.store.list()
	if len(payments) > 0 {
		latest := payments[len(payments)-1]
		data["paymentId"] = latest.ID
		data["status"] = latest.Status
		if latest.Receipt != "" {
			data["receipt"] = latest.Receipt
		}
	}
	body, _ := json.Marshal(map[string]any{
		"event":     in.Event,
		"id":        "evt_" + randomID(),
		"createdAt": time.Now().UTC(),
		"data":      data,
	})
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

func nairobiTimestamp() string {
	loc, err := time.LoadLocation("Africa/Nairobi")
	if err != nil {
		loc = time.FixedZone("EAT", 3*3600)
	}
	return time.Now().In(loc).Format("20060102150405")
}

func parseDarajaError(status int, body []byte) string {
	var errResp struct {
		ErrorCode           string `json:"errorCode"`
		ErrorMessage        string `json:"errorMessage"`
		ResponseDescription string `json:"ResponseDescription"`
	}
	if json.Unmarshal(body, &errResp) == nil {
		if errResp.ErrorMessage != "" {
			if errResp.ErrorCode != "" {
				return fmt.Sprintf("Daraja HTTP %d (%s): %s", status, errResp.ErrorCode, errResp.ErrorMessage)
			}
			return fmt.Sprintf("Daraja HTTP %d: %s", status, errResp.ErrorMessage)
		}
		if errResp.ResponseDescription != "" {
			return fmt.Sprintf("Daraja HTTP %d: %s", status, errResp.ResponseDescription)
		}
	}
	trimmed := strings.TrimSpace(string(body))
	if trimmed == "" {
		return fmt.Sprintf("Daraja HTTP %d", status)
	}
	return fmt.Sprintf("Daraja HTTP %d: %s", status, trimmed)
}

func (s *Server) darajaPush(p *Payment) error {
	if missing := s.cfg.missingConfig(); len(missing) > 0 {
		return fmt.Errorf("missing or placeholder Daraja configuration: %s", strings.Join(missing, ", "))
	}
	base := s.darajaBase()
	token, e := s.token(base)
	if e != nil {
		return e
	}
	ts := nairobiTimestamp()
	pwd := base64.StdEncoding.EncodeToString([]byte(s.cfg.ShortCode + s.cfg.Passkey + ts))
	payload := map[string]any{
		"BusinessShortCode": s.cfg.ShortCode,
		"Password":          pwd,
		"Timestamp":         ts,
		"TransactionType":   s.cfg.TransactionType,
		"Amount":            p.Amount,
		"PartyA":            p.Phone,
		"PartyB":            s.cfg.PartyB,
		"PhoneNumber":       p.Phone,
		"CallBackURL":       s.cfg.CallbackURL,
		"AccountReference":  p.AccountReference,
		"TransactionDesc":   p.Description,
	}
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
		return errors.New(parseDarajaError(resp.StatusCode, b))
	}
	var out struct {
		MerchantRequestID   string `json:"MerchantRequestID"`
		CheckoutRequestID   string `json:"CheckoutRequestID"`
		ResponseCode        string `json:"ResponseCode"`
		ResponseDescription string `json:"ResponseDescription"`
		CustomerMessage     string `json:"CustomerMessage"`
	}
	if e = json.Unmarshal(b, &out); e != nil {
		return fmt.Errorf("invalid Daraja response: %w", e)
	}
	if out.ResponseCode != "0" {
		return fmt.Errorf("Daraja rejected: %s", out.ResponseDescription)
	}
	p.MerchantRequestID = out.MerchantRequestID
	p.CheckoutRequestID = out.CheckoutRequestID
	if out.CustomerMessage != "" {
		p.ResultDescription = out.CustomerMessage
	} else {
		p.ResultDescription = out.ResponseDescription
	}
	return nil
}

func (s *Server) darajaQuery(p *Payment) error {
	base := s.darajaBase()
	token, err := s.token(base)
	if err != nil {
		return err
	}
	ts := nairobiTimestamp()
	pwd := base64.StdEncoding.EncodeToString([]byte(s.cfg.ShortCode + s.cfg.Passkey + ts))
	payload := map[string]any{
		"BusinessShortCode": s.cfg.ShortCode,
		"Password":          pwd,
		"Timestamp":         ts,
		"CheckoutRequestID": p.CheckoutRequestID,
	}
	raw, _ := json.Marshal(payload)
	req, err := http.NewRequest("POST", base+"/mpesa/stkpushquery/v1/query", bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))

	var errResp struct {
		ErrorCode    string `json:"errorCode"`
		ErrorMessage string `json:"errorMessage"`
	}
	if resp.StatusCode >= 300 {
		if json.Unmarshal(b, &errResp) == nil && errResp.ErrorCode == "500.001.1001" {
			return nil
		}
		return errors.New(parseDarajaError(resp.StatusCode, b))
	}

	var out struct {
		ResultCode json.RawMessage `json:"ResultCode"`
		ResultDesc string          `json:"ResultDesc"`
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return fmt.Errorf("invalid Daraja query response: %w", err)
	}
	code := strings.Trim(strings.TrimSpace(string(out.ResultCode)), `"`)
	if code == "" {
		return nil
	}
	s.store.updateCheckout(p.CheckoutRequestID, func(pay *Payment) {
		if pay.Status != "pending" {
			return
		}
		if out.ResultDesc != "" {
			pay.ResultDescription = out.ResultDesc
		}
		if code == "0" {
			pay.Status = "paid"
		} else {
			pay.Status = "failed"
		}
	})
	return nil
}

func (s *Server) token(base string) (string, error) {
	s.tokenMu.Lock()
	defer s.tokenMu.Unlock()

	if s.cachedToken != "" && time.Now().Add(30*time.Second).Before(s.tokenExpiry) {
		return s.cachedToken, nil
	}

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
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 300 {
		return "", errors.New(parseDarajaError(resp.StatusCode, b))
	}
	var v struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   string `json:"expires_in"`
	}
	if e = json.Unmarshal(b, &v); e != nil {
		return "", fmt.Errorf("invalid OAuth response: %w", e)
	}
	if v.AccessToken == "" {
		return "", errors.New("Daraja OAuth returned empty access_token")
	}
	ttl := 3500 * time.Second
	if secs, err := strconv.Atoi(strings.TrimSpace(v.ExpiresIn)); err == nil && secs > 60 {
		ttl = time.Duration(secs) * time.Second
	}
	s.cachedToken = v.AccessToken
	s.tokenExpiry = time.Now().Add(ttl)
	return v.AccessToken, nil
}

func normalizePhone(v string) (string, error) {
	v = strings.NewReplacer(" ", "", "+", "", "-", "", "(", "", ")", "").Replace(v)
	if strings.HasPrefix(v, "0") {
		v = "254" + v[1:]
	}
	if len(v) == 9 && (v[0] == '7' || v[0] == '1') {
		v = "254" + v
	}
	if len(v) != 12 || (!strings.HasPrefix(v, "2547") && !strings.HasPrefix(v, "2541")) {
		return "", errors.New("phone must be 07XXXXXXXX, 01XXXXXXXX or 2547/2541XXXXXXXX")
	}
	for _, c := range v {
		if c < '0' || c > '9' {
			return "", errors.New("phone must contain digits only")
		}
	}
	return v, nil
}

func randomID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
