# M-Pesa Go + Vue Checkout API

A Safaricom Daraja STK Push application with a Go backend and Vue 3 + JavaScript frontend supporting STK Push initiation, status queries, STK callbacks, timeout callbacks, and signed webhooks.

## PIN safety
**Never collect, transmit, log, or store a customer's M-Pesa PIN.** This app sends an STK Push request to Safaricom Daraja. The customer authorizes on the secure M-Pesa handset prompt. The backend stores payment metadata and status only.

## Requirements
Go 1.23+, Node.js 20+, npm; Make is optional.

## Run
```bash
cp .env.example .env
# Fill in your Safaricom Daraja sandbox credentials and public HTTPS callback URL in .env
./scripts/dev.sh
# or: make dev
```
Open http://localhost:5174. API: http://localhost:8080. By default, `DARAJA_ENV=sandbox` targets `https://sandbox.safaricom.co.ke`.

## API routes
| Method | Endpoint | Purpose |
|---|---|---|
| GET | `/health` | Health and Daraja configuration check |
| GET | `/api/v1/payments` | List in-memory payments |
| POST | `/api/v1/payments/stk-push` | Initiate Safaricom Daraja STK Push |
| GET | `/api/v1/payments/{id}` | Fetch payment |
| POST | `/api/v1/payments/{id}/query` | Query STK Push status from Daraja |
| POST | `/api/v1/callbacks/mpesa/stk` | Daraja STK result callback |
| POST | `/api/v1/callbacks/mpesa/timeout` | Timeout callback |
| POST | `/api/v1/webhooks/test` | Send a signed webhook to an HTTPS URL |

### Example request
```bash
curl -X POST http://localhost:8080/api/v1/payments/stk-push \
 -H 'Content-Type: application/json' \
 -d '{"phone":"0712345678","amount":50,"accountReference":"ORDER-001","description":"Order payment"}'
```
Phone accepted as `07XXXXXXXX`, `01XXXXXXXX`, or `254XXXXXXXXX` (optional `+` or spaces).

## Daraja sandbox
1. Create an app at [Safaricom Daraja](https://developer.safaricom.co.ke/).
2. Add your sandbox `DARAJA_CONSUMER_KEY`, `DARAJA_CONSUMER_SECRET`, `DARAJA_SHORTCODE` (`174379` by default), and `DARAJA_PASSKEY` to `.env`.
3. Keep `DARAJA_ENV=sandbox`.
4. Expose `/api/v1/callbacks/mpesa/stk` on a public HTTPS tunnel (e.g. ngrok or Cloudflare Tunnel) and set that URL in `DARAJA_CALLBACK_URL`.
5. Configure `DARAJA_TIMEOUT_URL` as needed in Daraja.

Sandbox base: `https://sandbox.safaricom.co.ke`
Production base: `https://api.safaricom.co.ke`
OAuth: `GET /oauth/v1/generate?grant_type=client_credentials`
STK Push: `POST /mpesa/stkpush/v1/processrequest`
STK Query: `POST /mpesa/stkpushquery/v1/query`

## Sample STK callback JSON
```json
{
  "Body": {"stkCallback": {
    "MerchantRequestID":"29115-34620561-1",
    "CheckoutRequestID":"ws_CO_191220191020363925",
    "ResultCode":0,
    "ResultDesc":"The service request is processed successfully.",
    "CallbackMetadata":{"Item":[
      {"Name":"Amount","Value":50},
      {"Name":"MpesaReceiptNumber","Value":"NLJ7RT61SV"},
      {"Name":"PhoneNumber","Value":254712345678}
    ]}
  }}
}
```

## Webhook test
`POST /api/v1/webhooks/test` with `{"url":"https://your-domain.example/hook","event":"payment.completed"}` sends a signed event and `X-Webhook-Signature: sha256=<hex HMAC-SHA256>`. Signature key is `WEBHOOK_SECRET`. The endpoint requires HTTPS; production needs URL allowlisting/SSRF defenses, retries, delivery records, and idempotency.

## Build
```bash
make build       # bin/mpesa-api
go test ./...
make frontend    # web/dist
```

## Before production
- Replace in-memory store with PostgreSQL and migrations.
- Add idempotency keys, durable callback event processing, callback authenticity controls, retries, and audit logs.
- Add authentication/authorization, rate limiting, request validation, monitoring, and webhook delivery queues.
- Test with Daraja sandbox and complete Safaricom approval before production.
