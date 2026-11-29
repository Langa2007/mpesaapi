# M-Pesa Go + Vue Checkout API

A development scaffold for Safaricom Daraja STK Push: Go backend, Vue 3 + JavaScript frontend, mock payments, STK callbacks, timeout callback, and a sample signed webhook.

## PIN safety
**Never collect, transmit, log, or store a customer's M-Pesa PIN.** This app sends an STK Push request. The customer authorizes on the secure M-Pesa handset prompt. The backend stores payment metadata/status only.

## Requirements
Go 1.23+, Node.js 20+, npm; Make is optional.

## Run
```bash
cp .env.example .env
./scripts/dev.sh
```
Open http://localhost:5173. API: http://localhost:8080. Default `PAYMENT_MODE=mock`; dummy payments never move real money. The mock mode auto-completes after 5 seconds, and the UI offers simulated success/failure.

## API routes
| Method | Endpoint | Purpose |
|---|---|---|
| GET | `/health` | Health check |
| GET | `/api/v1/payments` | List in-memory payments |
| POST | `/api/v1/payments/stk-push` | Initiate STK Push |
| GET | `/api/v1/payments/{id}` | Fetch payment |
| POST | `/api/v1/payments/{id}/mock-result` | Mock result only |
| POST | `/api/v1/callbacks/mpesa/stk` | Daraja STK result callback |
| POST | `/api/v1/callbacks/mpesa/timeout` | Timeout callback |
| POST | `/api/v1/webhooks/test` | Send a dummy signed webhook to HTTPS URL |

### Example request
```bash
curl -X POST http://localhost:8080/api/v1/payments/stk-push \
 -H 'Content-Type: application/json' \
 -d '{"phone":"0712345678","amount":50,"accountReference":"ORDER-001","description":"Order payment"}'
```
Phone accepted as 07XXXXXXXX, 01XXXXXXXX or 254XXXXXXXXX (optional plus/spaces).

## Daraja sandbox
1. Create an app at [Safaricom Daraja](https://developer.safaricom.co.ke/).
2. Add sandbox consumer key/secret, shortcode and Lipa Na M-Pesa passkey to `.env`.
3. Set `PAYMENT_MODE=daraja`, `DARAJA_ENV=sandbox`.
4. Expose `/api/v1/callbacks/mpesa/stk` on a public HTTPS tunnel and put that URL in `DARAJA_CALLBACK_URL`.
5. Configure your public timeout callback URL as needed in Daraja.

Sandbox base: `https://sandbox.safaricom.co.ke`
Production base: `https://api.safaricom.co.ke`
OAuth: `GET /oauth/v1/generate?grant_type=client_credentials`
STK Push: `POST /mpesa/stkpush/v1/processrequest`

This implements OAuth + STK Push request creation and parses the standard STK callback. `DARAJA_TIMEOUT_URL` is a placeholder for your external configuration; production timeout handling/reconciliation should be completed and verified against your approved Daraja integration. Use real Daraja credentials only in a secret manager/environment, never commit them.

## Dummy callback JSON
```json
{
  "Body": {"stkCallback": {
    "MerchantRequestID":"mock-merchant-001",
    "CheckoutRequestID":"MOCK-checkout-id",
    "ResultCode":0,
    "ResultDesc":"The service request is processed successfully.",
    "CallbackMetadata":{"Item":[
      {"Name":"Amount","Value":50},
      {"Name":"MpesaReceiptNumber","Value":"MOCK123ABC"},
      {"Name":"PhoneNumber","Value":254712345678}
    ]}
  }}
}
```

## Webhook test
`POST /api/v1/webhooks/test` with `{"url":"https://your-domain.example/hook","event":"payment.completed"}` sends a dummy event and `X-Webhook-Signature: sha256=<hex HMAC-SHA256>`. Signature key is `WEBHOOK_SECRET`. The sample requires HTTPS; production needs URL allowlisting/SSRF defenses, retries, delivery records and idempotency.

## Build
```bash
make build       # bin/mpesa-api
go test ./...
make frontend    # web/dist
```

## Before production
- Replace in-memory store with PostgreSQL and migrations.
- Add idempotency keys, durable callback event processing, callback authenticity controls, token caching, status query/reconciliation, retries and audit logs.
- Add authentication/authorization, rate limiting, request validation, monitoring and webhook delivery queues.
- Test with Daraja sandbox and complete Safaricom approval before production.
