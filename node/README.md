# ShadPay Node.js & TypeScript SDK

[![npm version](https://img.shields.io/npm/v/@shadpay/sdk.svg)](https://www.npmjs.com/package/@shadpay/sdk)
[![Node.js Version](https://img.shields.io/badge/node-%3E%3D18.0.0-339933?logo=node.js)](https://nodejs.org/)

Official Node.js and TypeScript client library for the **ShadPay Merchant API** (`/v1`).

Built for production e-commerce and enterprise services, `@shadpay/sdk` has **zero runtime dependencies** (using Node 18+'s native `fetch`), ships with strict TypeScript type definitions (`.d.ts`), enforces **integer Rial** monetary values, and includes automatic jittered exponential backoff for transient network and gateway errors.

---

## Installation

```bash
npm install @shadpay/sdk
```

---

## Quick Start

```ts
import { ShadPayClient, ApiError } from "@shadpay/sdk";

const shadpay = new ShadPayClient(
  process.env.SHADPAY_BASE_URL ?? "https://pay.shad.ir/backend",
  process.env.SHADPAY_TOKEN!,
  {
    timeoutMs: 30_000, // Per-request timeout (default: 30s)
    retries: 2,        // Automatic backoff retries on 429/502/503/504 & network errors (default: 2)
  }
);

// 1. Create a payment (idempotent on merchantRef)
const payment = await shadpay.createPayment({
  merchantRef: "ORD-100245",                         // Unique order ID (idempotency key)
  amountRial: 500_000,                               // 500,000 Rial (= 50,000 Toman)
  callbackURL: "https://shop.example.ir/pay/return", // Must be an absolute HTTPS URL
  shadIdentifier: "09123456789",                     // Optional: payer's Shad identifier
});

// Save payment.id in your database, then redirect the customer's browser to:
// payment.redirect_url
```

---

## Verifying Payments (Callback Handler)

When the customer returns to your `callbackURL`, ShadPay appends `?payment_id=<UUID>&merchant_ref=<REF>&sig=<HMAC>`.

> **Security Rule:** Never trust browser query parameters alone. Always call `verify(paymentId)` server-to-server to confirm and capture the funds. `verify` is completely idempotent and protected by a database row lock.

```ts
try {
  const verified = await shadpay.verify(paymentId);

  if (verified.state === "VERIFIED") {
    // Funds are captured into your settleable balance! Fulfill the order.
    console.log("Settled amount (Rial):", verified.settled_amount_rial);
  } else {
    // Payment ended in FAILED, EXPIRED, or REVERSED
    console.log("Payment state:", verified.state);
  }
} catch (err) {
  if (err instanceof ApiError) {
    console.error(`ShadPay Error [${err.code}] (HTTP ${err.status}): ${err.message}`);
  }
}
```

---

## Reversals, Refunds & Financial Reporting

### Reverse Before Verification
If the user paid (`PAID_UNVERIFIED`), but your backend cannot fulfill the order, call `reverse` instead of `verify` to immediately return the money to the payer:

```ts
const reversed = await shadpay.reverse(paymentId);
console.log(reversed.state); // "REVERSED"
```

### Refund a Verified Payment (Wallet Share)
Returns part or all of the share paid by the customer's Shad Wallets on a `VERIFIED` payment (idempotent on `merchantRefundRef`):

```ts
const refund = await shadpay.refund(paymentId, {
  merchantRefundRef: "RFD-100245-1",
  amountRial: 250_000,
  reason: "Customer cancelled item",
});
console.log(refund.status); // "PENDING" | "SUCCEEDED" | "FAILED"

// List all refunds for a payment:
const refunds = await shadpay.listRefunds(paymentId);
```

### Balance, Ledger Statement & Settlements

```ts
// Single payment lookup
const p = await shadpay.getPayment(paymentId);

// Current merchant balance (settleable_rial & settled_rial)
const balance = await shadpay.balance();

// Keyset-paginated lists (cursor, limit)
const paymentsPage = await shadpay.listPayments(undefined, 50);
const ledgerPage = await shadpay.listLedger(undefined, 50);
const settlementsPage = await shadpay.listSettlements(undefined, 50);

if (paymentsPage.hasMore) {
  const nextPage = await shadpay.listPayments(paymentsPage.nextCursor, 50);
}
```

---

## API Reference

| Method | Signature | HTTP Route |
|---|---|---|
| `createPayment` | `(input: CreateInput) => Promise<CreateResult>` | `POST /v1/payments` |
| `getPayment` | `(id: string) => Promise<Payment>` | `GET /v1/payments/{id}` |
| `verify` | `(id: string) => Promise<Payment>` | `POST /v1/payments/{id}/verify` |
| `reverse` | `(id: string) => Promise<Payment>` | `POST /v1/payments/{id}/reverse` |
| `refund` | `(paymentId: string, input: RefundInput) => Promise<Refund>` | `POST /v1/payments/{id}/refunds` |
| `listRefunds` | `(paymentId: string) => Promise<Refund[]>` | `GET /v1/payments/{id}/refunds` |
| `listPayments` | `(cursor?: string, limit?: number) => Promise<Page<Payment>>` | `GET /v1/payments` |
| `balance` | `() => Promise<Balance>` | `GET /v1/balance` |
| `listLedger` | `(cursor?: string, limit?: number) => Promise<Page<LedgerEntry>>` | `GET /v1/ledger` |
| `listSettlements` | `(cursor?: string, limit?: number) => Promise<Page<Settlement>>` | `GET /v1/settlements` |

---

## Development

```bash
npm install
npm run typecheck
npm test
npm run build
```
