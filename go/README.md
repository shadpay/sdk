# ShadPay Go SDK

[![Go Reference](https://pkg.go.dev/badge/github.com/shadpay/sdk/go.svg)](https://pkg.go.dev/github.com/shadpay/sdk/go)
[![Go Version](https://img.shields.io/badge/go-%3E%3D1.22-00ADD8?logo=go)](https://go.dev/)

Official Go client library for the **ShadPay Merchant API** (`/v1`).

Designed for production financial systems, this package has **zero external dependencies** (relying solely on the Go standard library), enforces strict **integer Rial (`int64`)** monetary types, provides context-aware requests, and implements automatic jittered exponential backoff for transient network and upstream gateway failures.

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
go get github.com/shadpay/sdk/go@v1.2.0
```

Import the package in your Go code:

```go
import shadpay "github.com/shadpay/sdk/go"
```

---

## Quick Start

```go
package main

import (
	"context"
	"fmt"
	"log"
	"os"

	shadpay "github.com/shadpay/sdk/go"
)

func main() {
	client := shadpay.New(
		"https://pay.shad.ir/backend",
		os.Getenv("SHADPAY_TOKEN"),
	)

	ctx := context.Background()

	// 1. Create a payment (idempotent on MerchantRef)
	payment, err := client.CreatePayment(ctx, shadpay.CreateInput{
		MerchantRef: "ORD-100245",                         // Your unique order ID (idempotency key)
		AmountRial:  500_000,                              // 500,000 Rial (= 50,000 Toman)
		CallbackURL: "https://shop.example.ir/pay/return", // Must be an absolute HTTPS URL
	})
	if err != nil {
		log.Fatalf("create payment failed: %v", err)
	}

	// Persist payment.ID alongside your order, then redirect the customer's browser:
	fmt.Printf("Payment ID: %s\nRedirect Payer To: %s\n", payment.ID, payment.RedirectURL)
}
```

---

## Client Configuration

`shadpay.New` initializes a thread-safe `*shadpay.Client` that should be created once and shared across your application's HTTP handlers.

By default, the client enforces a **30-second per-request timeout** and performs up to **2 automatic retries** with jittered exponential backoff (honoring the server's `Retry-After` header) on transport errors and HTTP `429`, `502`, `503`, and `504` responses.

```go
customHTTPClient := &http.Client{
	Timeout: 15 * time.Second,
}

client := shadpay.New(
	"https://pay.shad.ir/backend",
	os.Getenv("SHADPAY_TOKEN"),
	shadpay.WithTimeout(20*time.Second),      // Custom per-request timeout
	shadpay.WithRetries(3),                   // Number of retry attempts on transient failures (0 disables retries)
	shadpay.WithHTTPClient(customHTTPClient), // Or provide a custom *http.Client
)
```

---

## Payment Operations

### 1. Create a Payment

If you know the paying user's Shad identifier (`ShadIdentifier`), pass it when creating the payment. It is optional, records the transaction in the user's ShadPay wallet history regardless of payment method, and provides a fallback wallet destination if an upstream bank cannot return funds to a card.

```go
res, err := client.CreatePayment(ctx, shadpay.CreateInput{
	MerchantRef:    "ORD-100245",
	AmountRial:     2_500_000, // 2,500,000 Rial
	CallbackURL:    "https://shop.example.ir/payments/callback",
	ShadIdentifier: "09123456789", // Optional
})
```

### 2. Verify a Payment (Callback Handler)

When the payer completes or cancels payment, ShadPay redirects their browser to your `CallbackURL` with query parameters `?payment_id=<UUID>&merchant_ref=<REF>&sig=<HMAC>`.

> **Important Security Invariant:** Browser redirect parameters are never authoritative. Always call `Verify` server-to-server to confirm and capture the transaction. `Verify` is completely idempotent and serialized via database row locks.

```go
func handlePaymentCallback(w http.ResponseWriter, r *http.Request) {
	paymentID := r.URL.Query().Get("payment_id")
	merchantRef := r.URL.Query().Get("merchant_ref")

	// 1. Look up the order in your database and ensure paymentID matches what you stored at creation.
	// 2. Call Verify server-to-server:
	p, err := client.Verify(r.Context(), paymentID)
	if err != nil {
		if apiErr, ok := shadpay.AsAPIError(err); ok {
			log.Printf("verify rejected for %s: code=%s status=%d msg=%s",
				merchantRef, apiErr.Code, apiErr.Status, apiErr.Message)
		}
		http.Redirect(w, r, "/checkout/failed", http.StatusSeeOther)
		return
	}

	if p.State == "VERIFIED" {
		// Payment is captured and added to your settleable balance! Fulfill the order.
		http.Redirect(w, r, "/checkout/success", http.StatusSeeOther)
		return
	}

	http.Redirect(w, r, "/checkout/failed", http.StatusSeeOther)
}
```

### 3. Reverse a Payment (Before Verification)

If a payer returns from the gateway (`PAID_UNVERIFIED`), but your system cannot fulfill the order (for example, inventory ran out while the user was paying), call `Reverse` instead of `Verify` to immediately release the funds back to the payer:

```go
p, err := client.Reverse(ctx, paymentID)
if err != nil {
	if apiErr, ok := shadpay.AsAPIError(err); ok && apiErr.Code == shadpay.CodeReverseNotSupported {
		// This PSP does not support explicit pre-verify reversal; leaving the payment
		// unverified will cause the watchdog/PSP to automatically return the funds when the decision window expires.
	}
}
```

### 4. Refund a Verified Payment (Wallet Share)

For a `VERIFIED` payment funded partially or fully by the payer's Shad Wallets, `Refund` returns the specified amount back to the payer's wallets (idempotent on `MerchantRefundRef`). Card-funded portions are settled/refunded via the PSP banking rail.

```go
refund, err := client.Refund(ctx, paymentID, shadpay.RefundInput{
	MerchantRefundRef: "RFD-100245-1", // Unique idempotency key for this refund
	AmountRial:        500_000,
	Reason:            "Customer cancelled item #2",
})
if err != nil {
	// Handle error
}
fmt.Println("Refund status:", refund.Status) // "PENDING" | "SUCCEEDED" | "FAILED"

// List all refunds for a payment:
refunds, err := client.ListRefunds(ctx, paymentID)
```

### 5. Query a Single Payment

```go
p, err := client.GetPayment(ctx, paymentID)
if err == nil {
	fmt.Printf("State: %s, Amount: %d Rial\n", p.State, p.AmountRial)
}
```

---

## Financial & Reporting Operations

### 1. Get Merchant Balance

```go
bal, err := client.Balance(ctx)
if err != nil {
	log.Fatal(err)
}
fmt.Printf("Settleable: %d Rial | Settled: %d Rial\n", bal.SettleableRial, bal.SettledRial)
```

### 2. Iterate Paginated Payments, Ledger & Settlements

All list endpoints use cursor-based keyset pagination (`cursor` and `limit`, up to 100 items per page):

```go
cursor := ""
for {
	page, err := client.ListLedger(ctx, cursor, 50)
	if err != nil {
		log.Fatal(err)
	}
	for _, entry := range page.Items {
		// entry.EntryType: "capture" (+), "fee" (-), "reversal" (-), "adjustment" (+/-)
		fmt.Printf("[%s] %s: %d Rial (Payment: %s)\n",
			entry.CreatedAt, entry.EntryType, entry.AmountRial, entry.PaymentID)
	}
	if !page.HasMore {
		break
	}
	cursor = page.NextCursor
}
```

Similarly, use `client.ListPayments(ctx, cursor, limit)` and `client.ListSettlements(ctx, cursor, limit)` to paginate transactions and settlement payouts.

---

## Error Handling

All non-2xx responses return a `*shadpay.APIError`. Use `shadpay.AsAPIError(err)` (or `errors.As`) to inspect the machine-readable error code and HTTP status:

```go
p, err := client.Verify(ctx, paymentID)
if err != nil {
	if apiErr, ok := shadpay.AsAPIError(err); ok {
		switch apiErr.Code {
		case shadpay.CodePaymentNotPayable:
			// Payment was not paid, expired, or failed
		case shadpay.CodeInvalidState:
			// Payment was already reversed or expired
		case shadpay.CodeIPNotAllowed, shadpay.CodeUnauthenticated:
			// Configuration / credential issue — alert ops!
		case shadpay.CodeValidation:
			for _, fieldErr := range apiErr.Details {
				log.Printf("invalid field %s: %s", fieldErr.Field, fieldErr.Message)
			}
		}
	}
}
```

### Error Code Constants

| Constant | Wire Value | HTTP | Meaning |
|---|---|---|---|
| `shadpay.CodeValidation` | `VALIDATION_ERROR` | `400` | Invalid input field (see `apiErr.Details`) |
| `shadpay.CodeUnauthenticated` | `UNAUTHENTICATED` | `401` | Missing, invalid, or revoked `X-Token` |
| `shadpay.CodeIPNotAllowed` | `IP_NOT_ALLOWED` | `403` | Source IP is not in the merchant's IP allowlist |
| `shadpay.CodeForbidden` | `FORBIDDEN` | `403` | Merchant account is suspended or unauthorized |
| `shadpay.CodeNotFound` | `NOT_FOUND` | `404` | Payment ID not found for this merchant |
| `shadpay.CodeDuplicateRef` | `DUPLICATE_REF` | `409` | `MerchantRef` already exists with different parameters |
| `shadpay.CodeInvalidState` | `INVALID_STATE` | `409` | Action not allowed from current payment state |
| `shadpay.CodePaymentNotPayable` | `PAYMENT_NOT_PAYABLE` | `409` | Payment is unpaid, expired, or failed |
| `shadpay.CodePaymentNotRefundable` | `PAYMENT_NOT_REFUNDABLE` | `409` | Payment is not verified or has no wallet share |
| `shadpay.CodeRefundExceedsRefundable` | `REFUND_EXCEEDS_REFUNDABLE` | `409` | Refund exceeds remaining refundable wallet amount |
| `shadpay.CodeReverseNotSupported` | `REVERSE_NOT_SUPPORTED` | `409` | PSP does not support explicit pre-verify reversal |
| `shadpay.CodeRateLimited` | `RATE_LIMITED` | `429` | Too many requests (auto-retried via `Retry-After`) |
| `shadpay.CodePSPError` | `PSP_ERROR` | `502` | Upstream PSP error (auto-retried) |
| `shadpay.CodeInternal` | `INTERNAL_ERROR` | `500` | Unexpected server error |

---

## Production Best Practices

1. **Always Persist `payment.ID` Before Redirecting:** Store the UUID returned by `CreatePayment` alongside your order record before redirecting the customer's browser.
2. **Never Use Floats or Toman at the API Boundary:** Convert Toman to Rial (`amountToman * 10`) as an `int64` before calling `CreatePayment` or `Refund`.
3. **Verify Promptly Within the Decision Window:** Call `Verify` immediately inside your callback handler. Any `PAID_UNVERIFIED` transaction left unverified past the decision window is automatically reversed back to the payer by ShadPay's watchdog so no customer funds are ever stranded.
4. **Reuse One `*shadpay.Client` Instance:** `shadpay.Client` is safe for concurrent use by multiple goroutines and reuses underlying TCP/TLS connections.
