# ShadPay .NET SDK

Thin .NET client for the ShadPay merchant API (`/v1`). Targets `net9.0`. All amounts are
**integer Rial** (`long`).

```bash
dotnet add package ShadPay.Sdk
```

## Usage

```csharp
using ShadPay;

var client = new ShadPayClient("https://pay.shad.ir/backend", Environment.GetEnvironmentVariable("SHADPAY_TOKEN")!);

// Create a payment (idempotent on merchantRef) and redirect the payer.
var res = await client.CreatePaymentAsync("order-1001", 500_000, "https://shop.example/pay/return");
// redirect the browser to res.RedirectUrl

// After the payer returns, verify server-to-server for the real outcome.
try
{
    var p = await client.VerifyAsync(res.Id);
    Console.WriteLine(p.State); // "VERIFIED" | "FAILED" | ...
}
catch (ApiException e)
{
    Console.Error.WriteLine($"{e.Code}: {e.Message}");
}
```

## Methods
`CreatePaymentAsync` · `GetPaymentAsync` · `VerifyAsync` · `ReverseAsync` · `RefundAsync` · `ListRefundsAsync` ·
`ListPaymentsAsync` · `ListSettlementsAsync` · `BalanceAsync`.

## Notes
- **Auth:** token sent as `X-Token`; your server must be on the merchant IP allowlist.
- **Idempotency:** reuse `merchantRef` to safely retry create.
- **Refunds:** `RefundAsync(paymentId, merchantRefundRef, amountRial, reason)` returns only what
  the payer's Shad wallets paid; a card's share is refunded at the PSP. Reuse `merchantRefundRef`
  to retry safely. A `PENDING` refund completes on its own — read it with `ListRefundsAsync`.
- **Errors:** non-2xx responses throw `ApiException` with a stable `.Code` (e.g.
  `ErrorCodes.PaymentNotPayable`).
- **The redirect result is non-authoritative** — always `VerifyAsync` to learn the outcome.
- Inject an `HttpClient` (custom handler) via the constructor to tune transport or test.

## Develop
```bash
dotnet test ShadPay.Tests/ShadPay.Tests.csproj
```

## Naming the payer

If you know the paying user's Shad identifier, pass it when you create the payment. It is
optional. It puts the payment into the user's ShadPay wallet history whether they pay from a wallet
or by card, and gives a card payment their wallet to fall back on if the bank cannot return money
to the card. If the user signs in at the checkout, their own sign-in takes its place.

```csharp
await client.CreatePaymentAsync("order-1001", 500_000, "https://shop.example/pay/return", user.ShadIdentifier);
```
