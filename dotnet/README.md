# ShadPay .NET SDK

[![NuGet](https://img.shields.io/nuget/v/ShadPay.Sdk.svg)](https://www.nuget.org/packages/ShadPay.Sdk)
[![.NET](https://img.shields.io/badge/.NET-%3E%3D9.0-512BD4?logo=dotnet)](https://dotnet.microsoft.com/)

Official .NET client library for the **ShadPay Merchant API** (`/v1`).

Built for production e-commerce and enterprise backends, `ShadPay.Sdk` has **zero external runtime dependencies** (built on `System.Net.Http` and `System.Text.Json`), enforces strict **integer Rial (`long`)** monetary amounts, supports `CancellationToken` across all async calls, and implements automatic jittered exponential backoff for transient network and gateway failures.

---

## Table of Contents

- [Installation](#installation)
- [Quick Start](#quick-start)
- [Client Configuration](#client-configuration)
- [Payment Operations](#payment-operations)
  - [Create a Payment](#1-create-a-payment)
  - [Verify a Payment (Callback Handler)](#2-verify-a-payment-callback-handler)
  - [Reverse a Payment (Before Verification)](#3-reverse-a-payment-before-verification)
  - [Refund a Verified Payment (Wallet Share)](#4-refund-a-verified-payment-wallet-share)
  - [Query a Single Payment](#5-query-a-single-payment)
- [Financial & Reporting Operations](#financial--reporting-operations)
  - [Get Merchant Balance](#1-get-merchant-balance)
  - [Iterate Paginated Payments, Ledger & Settlements](#2-iterate-paginated-payments-ledger--settlements)
- [Error Handling](#error-handling)
- [Production Best Practices](#production-best-practices)

---

## Installation

```bash
dotnet add package ShadPay.Sdk
```

---

## Quick Start

```csharp
using ShadPay;

var client = new ShadPayClient(
    Environment.GetEnvironmentVariable("SHADPAY_BASE_URL") ?? "https://pay.shad.ir/backend",
    Environment.GetEnvironmentVariable("SHADPAY_TOKEN")!
);

// 1. Create a payment (idempotent on merchantRef)
var payment = await client.CreatePaymentAsync(
    merchantRef: "ORD-100245",                         // Your unique order ID (idempotency key)
    amountRial: 500_000,                               // 500,000 Rial (= 50,000 Toman)
    callbackUrl: "https://shop.example.ir/pay/return"  // Must be an absolute HTTPS URL
);

// Persist payment.Id alongside your order, then redirect the customer's browser to:
// payment.RedirectUrl
Console.WriteLine($"Payment ID: {payment.Id} -> Redirect: {payment.RedirectUrl}");
```

---

## Client Configuration

`ShadPayClient` is thread-safe and designed to be registered as a singleton (or backed by `IHttpClientFactory`) across your application.

By default, it configures a **30-second per-request timeout** and performs up to **2 automatic retries** with jittered exponential backoff (honoring the server's `Retry-After` header) on `HttpRequestException` and HTTP `429`, `502`, `503`, and `504` responses.

```csharp
var httpClient = new HttpClient
{
    Timeout = TimeSpan.FromSeconds(15),
};

var client = new ShadPayClient(
    baseUrl: "https://pay.shad.ir/backend",
    token: Environment.GetEnvironmentVariable("SHADPAY_TOKEN")!,
    httpClient: httpClient
)
{
    Retries = 3, // Set to 0 to disable automatic retries
};
```

Every async method accepts an optional `CancellationToken ct = default`.

---

## Payment Operations

### 1. Create a Payment

If you know the paying user's Shad identifier (`shadIdentifier`), pass it when creating the payment. It is optional, puts the payment into the user's ShadPay wallet history regardless of payment method, and gives a card payment a fallback wallet destination if an upstream bank cannot return funds to the card.

```csharp
var res = await client.CreatePaymentAsync(
    merchantRef: "ORD-100245",
    amountRial: 2_500_000, // 2,500,000 Rial
    callbackUrl: "https://shop.example.ir/payments/callback",
    shadIdentifier: "09123456789", // Optional
    ct: cancellationToken
);
```

### 2. Verify a Payment (Callback Handler)

When the payer completes or cancels payment, ShadPay redirects their browser to your `callbackUrl` with query parameters `?payment_id=<UUID>&merchant_ref=<REF>&sig=<HMAC>`.

> **Important Security Invariant:** Browser redirect parameters are never authoritative. Always call `VerifyAsync` server-to-server to confirm and capture the funds. `VerifyAsync` is completely idempotent and serialized via database row locks.

```csharp
app.MapGet("/payments/callback", async (
    string payment_id,
    string merchant_ref,
    ShadPayClient shadpay,
    CancellationToken ct) =>
{
    // 1. Load your order by merchant_ref and confirm payment_id matches the stored ID.
    // 2. Call VerifyAsync server-to-server:
    try
    {
        var payment = await shadpay.VerifyAsync(payment_id, ct);
        if (payment.State == "VERIFIED")
        {
            // Payment is captured into your settleable balance! Fulfill the order.
            return Results.Redirect("/checkout/success");
        }
        return Results.Redirect($"/checkout/failed?state={payment.State}");
    }
    catch (ApiException ex)
    {
        Console.Error.WriteLine($"Verify failed for {merchant_ref}: {ex.Code} (HTTP {ex.Status}) - {ex.Message}");
        return Results.Redirect("/checkout/failed");
    }
});
```

### 3. Reverse a Payment (Before Verification)

If a payer returns from the gateway (`PAID_UNVERIFIED`), but your backend cannot fulfill the order (e.g., inventory ran out during checkout), call `ReverseAsync` instead of `VerifyAsync` to immediately return the funds to the payer:

```csharp
try
{
    var reversed = await client.ReverseAsync(paymentId, ct);
    Console.WriteLine(reversed.State); // "REVERSED"
}
catch (ApiException ex) when (ex.Code == ErrorCodes.ReverseNotSupported)
{
    // This PSP does not support explicit pre-verify reversal; leaving the payment
    // unverified causes the watchdog/PSP to auto-return the funds when the decision window expires.
}
```

### 4. Refund a Verified Payment (Wallet Share)

For a `VERIFIED` payment funded partially or fully by the payer's Shad Wallets, `RefundAsync` returns the specified amount back to the payer's wallets (idempotent on `merchantRefundRef`). Card-funded portions are settled/refunded via the PSP banking rail.

```csharp
var refund = await client.RefundAsync(
    paymentId: paymentId,
    merchantRefundRef: "RFD-100245-1", // Unique idempotency key for this refund
    amountRial: 500_000,
    reason: "Customer cancelled item #2",
    ct: ct
);
Console.WriteLine($"Refund status: {refund.Status}"); // "PENDING" | "SUCCEEDED" | "FAILED"

// List all refunds for a payment:
IReadOnlyList<Refund> refunds = await client.ListRefundsAsync(paymentId, ct);
```

### 5. Query a Single Payment

```csharp
Payment p = await client.GetPaymentAsync(paymentId, ct);
Console.WriteLine($"State: {p.State}, Amount: {p.AmountRial} Rial");
```

---

## Financial & Reporting Operations

### 1. Get Merchant Balance

```csharp
Balance bal = await client.BalanceAsync(ct);
Console.WriteLine($"Settleable: {bal.SettleableRial} Rial | Settled: {bal.SettledRial} Rial");
```

### 2. Iterate Paginated Payments, Ledger & Settlements

All list endpoints use cursor-based keyset pagination (`cursor` and `limit`, up to 100 items per page):

```csharp
string? cursor = null;
do
{
    var page = await client.ListLedgerAsync(cursor, limit: 50, ct);
    foreach (var entry in page.Items)
    {
        // entry.EntryType: "capture" (+), "fee" (-), "reversal" (-), "adjustment" (+/-)
        Console.WriteLine($"[{entry.CreatedAt}] {entry.EntryType}: {entry.AmountRial} Rial (Payment: {entry.PaymentId})");
    }
    cursor = page.HasMore ? page.NextCursor : null;
} while (cursor is not null);
```

Similarly, use `client.ListPaymentsAsync(cursor, limit, ct)` and `client.ListSettlementsAsync(cursor, limit, ct)` to paginate transactions and settlement payouts.

---

## Error Handling

All non-2xx responses throw `ShadPay.ApiException` exposing `Code`, `Status`, `Message`, `Details` (for validation errors), and `RetryAfter`:

```csharp
try
{
    var p = await client.VerifyAsync(paymentId, ct);
}
catch (ApiException ex)
{
    switch (ex.Code)
    {
        case ErrorCodes.PaymentNotPayable:
            // Payment was not paid, expired, or failed
            break;
        case ErrorCodes.InvalidState:
            // Payment was already reversed or expired
            break;
        case ErrorCodes.IpNotAllowed:
        case ErrorCodes.Unauthenticated:
            // Configuration / credential issue — alert ops!
            break;
        case ErrorCodes.Validation:
            foreach (var d in ex.Details)
                Console.Error.WriteLine($"Invalid field {d.Field}: {d.Message}");
            break;
    }
}
```

### Error Code Constants (`ShadPay.ErrorCodes`)

| Constant | Wire Value | HTTP | Meaning |
|---|---|---|---|
| `ErrorCodes.Validation` | `VALIDATION_ERROR` | `400` | Invalid input field (inspect `ex.Details`) |
| `ErrorCodes.Unauthenticated` | `UNAUTHENTICATED` | `401` | Missing, invalid, or revoked `X-Token` |
| `ErrorCodes.IpNotAllowed` | `IP_NOT_ALLOWED` | `403` | Source IP is not in the merchant's IP allowlist |
| `ErrorCodes.Forbidden` | `FORBIDDEN` | `403` | Merchant account is suspended or unauthorized |
| `ErrorCodes.NotFound` | `NOT_FOUND` | `404` | Payment ID not found for this merchant |
| `ErrorCodes.DuplicateRef` | `DUPLICATE_REF` | `409` | `merchantRef` already exists with different parameters |
| `ErrorCodes.InvalidState` | `INVALID_STATE` | `409` | Action not allowed from current payment state |
| `ErrorCodes.PaymentNotPayable` | `PAYMENT_NOT_PAYABLE` | `409` | Payment is unpaid, expired, or failed |
| `ErrorCodes.PaymentNotRefundable` | `PAYMENT_NOT_REFUNDABLE` | `409` | Payment is not verified or has no wallet share |
| `ErrorCodes.RefundExceedsRefundable` | `REFUND_EXCEEDS_REFUNDABLE` | `409` | Refund exceeds remaining refundable wallet amount |
| `ErrorCodes.ReverseNotSupported` | `REVERSE_NOT_SUPPORTED` | `409` | PSP does not support explicit pre-verify reversal |
| `ErrorCodes.RateLimited` | `RATE_LIMITED` | `429` | Too many requests (auto-retried via `Retry-After`) |
| `ErrorCodes.PspError` | `PSP_ERROR` | `502` | Upstream PSP error (auto-retried) |
| `ErrorCodes.Internal` | `INTERNAL_ERROR` | `500` | Unexpected server error |

---

## Development & Packaging

```bash
dotnet test ShadPay.Tests/ShadPay.Tests.csproj
dotnet pack ShadPay/ShadPay.csproj -c Release -o ./artifacts
```

---

## Production Best Practices

1. **Always Persist `payment.Id` Before Redirecting:** Store the UUID returned by `CreatePaymentAsync` alongside your order record before redirecting the customer's browser.
2. **Never Use `decimal`/`double` or Toman at the API Boundary:** Convert Toman to Rial (`amountToman * 10L`) as a `long` before calling `CreatePaymentAsync` or `RefundAsync`.
3. **Verify Promptly Within the Decision Window:** Call `VerifyAsync` immediately inside your callback handler. Any `PAID_UNVERIFIED` transaction left unverified past the decision window is automatically reversed back to the payer by ShadPay's watchdog so no customer funds are ever stranded.
4. **Reuse `ShadPayClient`:** Register a single `ShadPayClient` instance (or manage its `HttpClient` via `IHttpClientFactory`) so sockets and TLS sessions are pooled safely across concurrent requests.
