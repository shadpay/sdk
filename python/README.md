# ShadPay Python SDK

[![PyPI version](https://img.shields.io/pypi/v/shadpay.svg)](https://pypi.org/project/shadpay/)
[![Python Version](https://img.shields.io/badge/python-%3E%3D3.9-3776AB?logo=python)](https://www.python.org/)

Official Python client library for the **ShadPay Merchant API** (`/v1`).

Built for production e-commerce and enterprise backends, `shadpay` has **zero external runtime dependencies** (built on the standard library's `urllib` and `dataclasses`), enforces strict **integer Rial (`int`)** monetary amounts, and implements automatic jittered exponential backoff for transient network and gateway failures.

---

## Table of Contents

- [Installation](#installation)
- [Quick Start](#quick-start)
- [Client Configuration](#client-configuration)
- [Payment Operations](#payment-operations)
  - [1. Create a Payment](#1-create-a-payment)
  - [2. Verify a Payment (Callback Handler)](#2-verify-a-payment-callback-handler)
  - [3. Reverse a Payment (Before Verification)](#3-reverse-a-payment-before-verification)
  - [4. Refund a Verified Payment (Wallet Share)](#4-refund-a-verified-payment-wallet-share)
  - [5. Query a Single Payment](#5-query-a-single-payment)
- [Financial & Reporting Operations](#financial--reporting-operations)
  - [1. Get Merchant Balance](#1-get-merchant-balance)
  - [2. Iterate Paginated Payments, Ledger & Settlements](#2-iterate-paginated-payments-ledger--settlements)
- [Error Handling](#error-handling)
- [Development & Packaging](#development--packaging)
- [Production Best Practices](#production-best-practices)

---

## Installation

```bash
pip install shadpay
```

---

## Quick Start

```python
import os
from shadpay import Client, ApiError

client = Client(
    os.getenv("SHADPAY_BASE_URL", "https://pay.shad.ir/backend"),
    os.environ["SHADPAY_TOKEN"],
)

# 1. Create a payment (idempotent on merchant_ref)
payment = client.create_payment(
    merchant_ref="ORD-100245",                         # Your unique order ID (idempotency key)
    amount_rial=500_000,                               # 500,000 Rial (= 50,000 Toman)
    callback_url="https://shop.example.ir/pay/return", # Must be an absolute HTTPS URL
)

# Persist payment.id alongside your order, then redirect the customer's browser to:
# payment.redirect_url
print(f"Payment ID: {payment.id} -> Redirect: {payment.redirect_url}")
```

---

## Client Configuration

`Client` is lightweight, dependency-free, and safe to reuse across requests.

By default, it configures a **30-second per-request timeout** and performs up to **2 automatic retries** with jittered exponential backoff (honoring the server's `Retry-After` header) on transient network errors and HTTP `429`, `502`, `503`, and `504` responses.

```python
import os
from shadpay import Client

client = Client(
    base_url=os.getenv("SHADPAY_BASE_URL", "https://pay.shad.ir/backend"),
    token=os.environ["SHADPAY_TOKEN"],
    timeout=15.0, # Per-request timeout in seconds (default: 30.0)
    retries=3,    # Set to 0 to disable automatic retries (default: 2)
)
```

---

## Payment Operations

### 1. Create a Payment

If you know the paying user's Shad identifier (`shad_identifier`), pass it when creating the payment. It is optional, puts the payment into the user's ShadPay wallet history regardless of payment method, and gives a card payment a fallback wallet destination if an upstream bank cannot return funds to the card.

```python
res = client.create_payment(
    merchant_ref="ORD-100245",
    amount_rial=2_500_000,  # 2,500,000 Rial
    callback_url="https://shop.example.ir/payments/callback",
    shad_identifier="09123456789",  # Optional
)
```

### 2. Verify a Payment (Callback Handler)

When the payer completes or cancels payment, ShadPay redirects their browser to your `callback_url` with query parameters `?payment_id=<UUID>&merchant_ref=<REF>&sig=<HMAC>`.

> **Important Security Invariant:** Browser redirect parameters are never authoritative. Always call `verify` server-to-server to confirm and capture the funds. `verify` is completely idempotent and serialized via database row locks.

```python
from shadpay import ApiError


def handle_callback(payment_id: str, merchant_ref: str):
    # 1. Load your order by merchant_ref and confirm payment_id matches the stored ID.
    # 2. Call verify() server-to-server:
    try:
        payment = client.verify(payment_id)
        if payment.state == "VERIFIED":
            # Payment is captured into your settleable balance! Fulfill the order.
            return "/checkout/success"
        return f"/checkout/failed?state={payment.state}"
    except ApiError as e:
        print(f"Verify failed for {merchant_ref}: {e.code} (HTTP {e.status}) - {e.message}")
        return "/checkout/failed"
```

### 3. Reverse a Payment (Before Verification)

If a payer returns from the gateway (`PAID_UNVERIFIED`), but your backend cannot fulfill the order (e.g., inventory ran out during checkout), call `reverse` instead of `verify` to immediately return the funds to the payer:

```python
from shadpay import ApiError
from shadpay.client import CODE_REVERSE_NOT_SUPPORTED

try:
    reversed_payment = client.reverse(payment_id)
    print(reversed_payment.state)  # "REVERSED"
except ApiError as e:
    if e.code == CODE_REVERSE_NOT_SUPPORTED:
        # This PSP does not support explicit pre-verify reversal; leaving the payment
        # unverified causes the watchdog/PSP to auto-return the funds when the decision window expires.
        pass
    else:
        raise
```

### 4. Refund a Verified Payment (Wallet Share)

For a `VERIFIED` payment funded partially or fully by the payer's Shad Wallets, `refund` returns the specified amount back to the payer's wallets (idempotent on `merchant_refund_ref`). A `PENDING` refund completes on its own — read it again with `list_refunds` rather than calling `refund` again. Card-funded portions are settled and refunded via the PSP banking rail.

```python
refund = client.refund(
    payment_id=payment_id,
    merchant_refund_ref="RFD-100245-1",  # Unique idempotency key for this refund
    amount_rial=500_000,
    reason="Customer cancelled item #2",
)
print(f"Refund status: {refund.status}")  # "PENDING" | "SUCCEEDED" | "FAILED"

# List all refunds for a payment (oldest first):
refunds = client.list_refunds(payment_id)
```

### 5. Query a Single Payment

```python
p = client.get_payment(payment_id)
print(f"State: {p.state}, Amount: {p.amount_rial} Rial")
```

---

## Financial & Reporting Operations

### 1. Get Merchant Balance

```python
bal = client.balance()
print(f"Settleable: {bal.settleable_rial} Rial | Settled: {bal.settled_rial} Rial")
```

### 2. Iterate Paginated Payments, Ledger & Settlements

All list endpoints use cursor-based keyset pagination (`cursor` and `limit`, up to 100 items per page):

```python
cursor = None
while True:
    page = client.list_ledger(cursor=cursor, limit=50)
    for entry in page.items:
        # entry.entry_type: "capture" (+), "fee" (-), "reversal" (-), "adjustment" (+/-)
        print(f"[{entry.created_at}] {entry.entry_type}: {entry.amount_rial} Rial (Payment: {entry.payment_id})")
    if not page.has_more:
        break
    cursor = page.next_cursor
```

Similarly, use `client.list_payments(cursor=cursor, limit=50)` and `client.list_settlements(cursor=cursor, limit=50)` to paginate transactions and settlement payouts.

---

## Error Handling

All non-2xx responses raise `shadpay.ApiError` exposing `code`, `status`, `message`, `details` (for validation errors), and `retry_after`:

```python
from shadpay import ApiError
from shadpay.client import (
    CODE_INVALID_STATE,
    CODE_IP_NOT_ALLOWED,
    CODE_PAYMENT_NOT_PAYABLE,
    CODE_UNAUTHENTICATED,
    CODE_VALIDATION,
)

try:
    p = client.verify(payment_id)
except ApiError as e:
    if e.code == CODE_PAYMENT_NOT_PAYABLE:
        # Payment was not paid, expired, or failed
        pass
    elif e.code == CODE_INVALID_STATE:
        # Payment was already reversed or expired
        pass
    elif e.code in (CODE_IP_NOT_ALLOWED, CODE_UNAUTHENTICATED):
        # Configuration / credential issue — alert ops!
        pass
    elif e.code == CODE_VALIDATION:
        for d in e.details:
            print(f"Invalid field {d.get('field')}: {d.get('message')}")
```

### Error Code Constants (`shadpay.client`)

| Constant | Wire Value | HTTP | Meaning |
|---|---|---|---|
| `CODE_VALIDATION` | `VALIDATION_ERROR` | `400` | Invalid input field (inspect `e.details`) |
| `CODE_UNAUTHENTICATED` | `UNAUTHENTICATED` | `401` | Missing, invalid, or revoked `X-Token` |
| `CODE_IP_NOT_ALLOWED` | `IP_NOT_ALLOWED` | `403` | Source IP is not in the merchant's IP allowlist |
| `CODE_FORBIDDEN` | `FORBIDDEN` | `403` | Merchant account is suspended or unauthorized |
| `CODE_NOT_FOUND` | `NOT_FOUND` | `404` | Payment ID not found for this merchant |
| `CODE_DUPLICATE_REF` | `DUPLICATE_REF` | `409` | `merchant_ref` already exists with different parameters |
| `CODE_INVALID_STATE` | `INVALID_STATE` | `409` | Action not allowed from current payment state |
| `CODE_PAYMENT_NOT_PAYABLE` | `PAYMENT_NOT_PAYABLE` | `409` | Payment is unpaid, expired, or failed |
| `CODE_PAYMENT_NOT_REFUNDABLE` | `PAYMENT_NOT_REFUNDABLE` | `409` | Payment is not verified or has no wallet share |
| `CODE_REFUND_EXCEEDS_REFUNDABLE` | `REFUND_EXCEEDS_REFUNDABLE` | `409` | Refund exceeds remaining refundable wallet amount |
| `CODE_REVERSE_NOT_SUPPORTED` | `REVERSE_NOT_SUPPORTED` | `409` | PSP does not support explicit pre-verify reversal |
| `CODE_RATE_LIMITED` | `RATE_LIMITED` | `429` | Too many requests (auto-retried via `Retry-After`) |
| `CODE_PSP_ERROR` | `PSP_ERROR` | `502` | Upstream PSP error (auto-retried) |
| `CODE_INTERNAL` | `INTERNAL_ERROR` | `500` | Unexpected server error |

---

## Development & Packaging

```bash
python3 -m unittest discover -s tests
python3 -m build
```

---

## Production Best Practices

1. **Always Persist `payment.id` Before Redirecting:** Store the UUID returned by `create_payment` alongside your order record before redirecting the customer's browser.
2. **Never Use `float` or Toman at the API Boundary:** Convert Toman to integer Rial (`amount_toman * 10`) before calling `create_payment` or `refund`.
3. **Verify Promptly Within the Decision Window:** Call `verify` immediately inside your callback handler. Any `PAID_UNVERIFIED` transaction left unverified past the decision window is automatically reversed back to the payer by ShadPay's watchdog so no customer funds are ever stranded.
4. **Keep Credentials Server-Side & Allowlisted:** Send `X-Token` only from your backend servers whose outbound IP addresses or CIDR blocks are registered in your ShadPay merchant IP allowlist.
