# ShadPay Merchant SDKs

Official merchant client libraries for the **ShadPay Payment Platform** (`/v1` Merchant API).

ShadPay provides a unified, high-reliability payment gateway and digital wallet orchestration layer for Shad merchants across Iranian PSPs and Shad Wallets. Every SDK in this repository is built and verified against the machine-generated API contract ([`contract/merchant-v1.json`](contract/merchant-v1.json)) to guarantee identical routing, idempotency, retry semantics, and error mapping across all supported runtimes.

---

## Supported Languages & Packages

| Language / Runtime | Package / Module | Directory | Requirements |
|---|---|---|---|
| **Go** | `github.com/shadpay/sdk/go` | [`go/`](go/) | Go 1.22+ (zero external dependencies) |
| **Node.js / TypeScript** | `@shadpay/sdk` | [`node/`](node/) | Node.js 18+ (native `fetch`, ESM + `.d.ts`) |
| **Python** | `shadpay` | [`python/`](python/) | Python 3.9+ (zero external dependencies) |
| **PHP** | `shadpay/sdk` | [`php/`](php/) | PHP 8.1+ (`ext-curl`, `ext-json`) |
| **.NET (C#)** | `ShadPay.Sdk` | [`dotnet/`](dotnet/) | .NET 9.0+ |

---

## Production Endpoints

| Surface | URL | Purpose |
|---|---|---|
| **Merchant API Base URL** | `https://pay.shad.ir/backend` | Base URL passed to all SDK constructors |
| **Interactive OpenAPI / Swagger** | `https://pay.shad.ir/backend/swagger/merchant/index.html` | Live API schema & endpoint reference |
| **Payer Checkout** | `https://pay.shad.ir` | Hosted checkout where payers complete transactions |
| **Merchant Reporting Portal** | `https://pay.shad.ir/backoffice/merchant/login` | Real-time balance, ledger statement & settlement tracking |

---

## Core Architectural Guarantees

1. **Integer Rial Everywhere (`int64` / `number` / `int`):**
   All monetary amounts sent to or returned by ShadPay are strictly **integer Rial**. Never pass floating-point numbers or Toman values (e.g., 50,000 Toman = `500000` Rial).
2. **Dual Authentication (`X-Token` + IP Allowlist):**
   Every API call authenticates with your merchant token via the `X-Token` header and must originate from an IP address or CIDR block registered on your merchant IP allowlist.
3. **End-to-End Idempotency:**
   - `CreatePayment` is idempotent on `merchant_ref` (your unique order ID). Retrying a creation request with the same `merchant_ref` returns the existing payment without double-charging.
   - `Verify` and `Reverse` are serialized with database row locks (`SELECT ... FOR UPDATE`) and state-machine guards. Calling `Verify` on an already-verified payment safely returns the stored result without re-querying the upstream PSP.
   - `Refund` is idempotent on `merchant_refund_ref`.
4. **Deferred Verification & Non-Authoritative Browser Redirects:**
   When a customer returns to your `callback_url`, the browser redirect parameters (`?payment_id=...&merchant_ref=...&sig=...`) are **informational only**. You must always call `Verify` server-to-server within the decision window to confirm and capture the funds, or `Reverse` to immediately return the funds to the payer.
5. **Automatic Resilient Retries:**
   Because every operation exposed by the Merchant API is idempotent by design, all SDKs automatically retry transient network failures and HTTP `429`, `502`, `503`, and `504` responses using jittered exponential backoff (and honoring the server's `Retry-After` header).

---

## Payment Lifecycle Flow

```text
[Merchant Server] ── 1. CreatePayment(merchant_ref, amount_rial, callback_url) ──▶ [ShadPay Core]
                                                                                          │
[Payer Browser]   ◀── 2. HTTP 302/303 Redirect to payment.redirect_url ───────────────────┘
       │
       ├── Completes payment via Shad Wallet / Gift Credit / Bank Card (PSP)
       ▼
[Merchant Server] ◀── 3. Signed Redirect: GET callback_url?payment_id=&merchant_ref=&sig=
       │                 (Payment is now PAID_UNVERIFIED; decision window is open)
       │
       ├── 4a. Verify(payment_id)  ──▶ State becomes VERIFIED (funds captured into merchant ledger)
       └── 4b. Reverse(payment_id) ──▶ State becomes REVERSED (funds returned to payer immediately)
```

---

## Standard API Surface Across All SDKs

Every SDK exposes the exact same 10 operations over the `/v1` Merchant API:

| Operation | HTTP Endpoint | Description |
|---|---|---|
| **Create Payment** | `POST /v1/payments` | Creates a new payment (idempotent on `merchant_ref`) and returns `id` and `redirect_url`. |
| **Get Payment** | `GET /v1/payments/{id}` | Retrieves the current state and details of a payment. |
| **Verify Payment** | `POST /v1/payments/{id}/verify` | Confirms a `PAID_UNVERIFIED` payment and captures funds into your settleable balance. |
| **Reverse Payment** | `POST /v1/payments/{id}/reverse` | Reverses a `PAID_UNVERIFIED` payment prior to verification, returning funds to the payer. |
| **Refund Payment** | `POST /v1/payments/{id}/refunds` | Refunds part or all of the Shad Wallet share of a `VERIFIED` payment (idempotent on `merchant_refund_ref`). |
| **List Refunds** | `GET /v1/payments/{id}/refunds` | Lists all refunds associated with a payment, oldest first. |
| **List Payments** | `GET /v1/payments` | Keyset-paginated (`cursor`, `limit`) list of merchant payments, newest first. |
| **Get Balance** | `GET /v1/balance` | Returns current `settleable_rial` and `settled_rial` balances. |
| **List Ledger** | `GET /v1/ledger` | Keyset-paginated merchant ledger statement (`capture`, `fee`, `reversal`, `adjustment`). |
| **List Settlements** | `GET /v1/settlements` | Keyset-paginated settlement payout records and bank transfer references. |

---

## Standard Error Codes

Non-2xx responses are automatically mapped to a typed `APIError` / `ApiError` / `ApiException` carrying the HTTP status code, a machine-readable `Code`, human-readable `Message`, optional field-level `Details`, and `RetryAfter`:

| Error Code | HTTP | Description |
|---|---|---|
| `VALIDATION_ERROR` | `400` | Invalid request payload or query parameters (inspect field `details`). |
| `UNAUTHENTICATED` | `401` | Missing, invalid, rotated, or revoked `X-Token`. |
| `IP_NOT_ALLOWED` | `403` | Request originated from an IP address not in the merchant's allowlist. |
| `FORBIDDEN` | `403` | Merchant account is suspended or not permitted to perform this action. |
| `NOT_FOUND` | `404` | The requested payment ID does not exist or belongs to another merchant. |
| `DUPLICATE_REF` | `409` | `merchant_ref` was already used with different payment parameters. |
| `INVALID_STATE` | `409` | Operation is not valid for the payment's current state (e.g., `reverse` on a `VERIFIED` payment). |
| `PAYMENT_NOT_PAYABLE` | `409` | Payment has not been paid (`CREATED`), expired (`EXPIRED`), or failed (`FAILED`). |
| `PAYMENT_NOT_REFUNDABLE` | `409` | Payment is not verified or was not funded by a Shad wallet. |
| `REFUND_EXCEEDS_REFUNDABLE` | `409` | Requested refund amount exceeds the remaining refundable wallet balance on the payment. |
| `REVERSE_NOT_SUPPORTED` | `409` | The underlying PSP does not support explicit pre-verify reversal (leaving it unverified auto-reverses at window expiry). |
| `RATE_LIMITED` | `429` | Rate limit exceeded (automatically retried by the SDK using `Retry-After`). |
| `PSP_ERROR` | `502` | Upstream bank/PSP communication error (automatically retried by the SDK). |
| `INTERNAL_ERROR` | `500` | Internal server error (safe to retry using the same idempotency key). |

---

## Contract Verification

Every SDK in this repository runs a contract test suite against [`contract/merchant-v1.json`](contract/merchant-v1.json) to ensure 100% route and error-code parity with the ShadPay backend:

```bash
# Go
cd go && go test -v ./...

# Node.js / TypeScript
cd node && npm test

# Python
cd python && python3 -m unittest discover -s tests

# PHP
cd php && composer test

# .NET
cd dotnet && dotnet test
```
