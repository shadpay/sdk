# ShadPay Node SDK

Thin TypeScript/JavaScript client for the ShadPay merchant API (`/v1`). Node 18+ (uses the
global `fetch`). All amounts are **integer Rial**.

```bash
npm install @shadpay/sdk
```

## Usage

```ts
import { ShadPayClient, ApiError } from "@shadpay/sdk";

const client = new ShadPayClient("https://api.shadpay.ir", process.env.SHADPAY_TOKEN!);

// Create a payment (idempotent on merchantRef) and redirect the payer.
const res = await client.createPayment({
  merchantRef: "order-1001",
  amountRial: 500_000, // 50,000 Toman
  callbackURL: "https://shop.example/pay/return",
});
// redirect the browser to res.redirect_url

// After the payer returns, verify server-to-server for the real outcome.
try {
  const p = await client.verify(res.id);
  console.log(p.state); // "VERIFIED" | "FAILED" | ...
} catch (e) {
  if (e instanceof ApiError) console.error(e.code, e.message);
}
```

## Methods
`createPayment` · `getPayment` · `verify` · `reverse` · `listPayments` · `listSettlements` ·
`balance`.

## Notes
- **Auth:** token sent as `X-Token`; your server must be on the merchant IP allowlist.
- **Idempotency:** reuse `merchantRef` to safely retry create.
- **Errors:** non-2xx responses throw `ApiError` with a stable `code` (e.g.
  `PAYMENT_NOT_PAYABLE`).
- **The redirect result is non-authoritative** — always `verify` to learn the outcome.

## Develop
```bash
npm install
npm run typecheck
npm test        # vitest
npm run build   # emits dist/
```
