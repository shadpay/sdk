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
`createPayment` · `getPayment` · `verify` · `reverse` · `refund` · `listRefunds` · `listPayments` · `listSettlements` ·
`balance`.

## Notes
- **Auth:** token sent as `X-Token`; your server must be on the merchant IP allowlist.
- **Idempotency:** reuse `merchantRef` to safely retry create.
- **Refunds:** `refund` returns only what the payer's Shad wallets paid; a card's share is
  refunded at the PSP. Reuse `merchantRefundRef` to retry safely. A `PENDING` refund completes
  on its own — read it again with `listRefunds` rather than refunding again.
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

## Naming the payer

If you know the paying user's Shad identifier, pass it when you create the payment. It is
optional. It puts the payment into the user's ShadPay wallet history whether they pay from a wallet
or by card, and gives a card payment their wallet to fall back on if the bank cannot return money
to the card. If the user signs in at the checkout, their own sign-in takes its place.

```ts
await client.createPayment({ merchantRef: "order-1001", amountRial: 500_000,
  callbackURL: "https://shop.example/pay/return", shadIdentifier: user.shadIdentifier });
```
