# ShadPay Go SDK

Thin Go client for the ShadPay merchant API (`/v1`). All amounts are **integer Rial**.

```bash
go get gitlab.noyanet.ir/shad-core/shadpay/sdk/go
```

## Usage

```go
package main

import (
	"context"
	"fmt"

	shadpay "gitlab.noyanet.ir/shad-core/shadpay/sdk/go"
)

func main() {
	c := shadpay.New("https://api.shadpay.ir", "YOUR_MERCHANT_TOKEN")
	ctx := context.Background()

	// Create a payment (idempotent on merchant_ref) and redirect the payer.
	res, err := c.CreatePayment(ctx, shadpay.CreateInput{
		MerchantRef: "order-1001",
		AmountRial:  500_000, // 500,000 Rial
		CallbackURL: "https://shop.example/pay/return",
	})
	if err != nil {
		panic(err)
	}
	fmt.Println("redirect the payer to:", res.RedirectURL)

	// After the payer returns, verify server-to-server to get the real outcome.
	p, err := c.Verify(ctx, res.ID)
	if err != nil {
		if e, ok := shadpay.AsAPIError(err); ok {
			fmt.Println("verify failed:", e.Code, e.Message)
		}
		return
	}
	fmt.Println("state:", p.State) // VERIFIED / FAILED / ...
}
```

## Methods
- `CreatePayment(ctx, CreateInput) (*CreateResult, error)`
- `GetPayment(ctx, id) (*Payment, error)`
- `Verify(ctx, id) (*Payment, error)` — idempotent
- `Reverse(ctx, id) (*Payment, error)` — idempotent
- `Refund(ctx, paymentID, RefundInput) (*Refund, error)` — returns what the payer's Shad wallets paid (not a card's share); idempotent on `MerchantRefundRef`
- `ListRefunds(ctx, paymentID) ([]Refund, error)`
- `ListPayments(ctx, cursor, limit) (*Page[Payment], error)`
- `ListSettlements(ctx, cursor, limit) (*Page[Settlement], error)`
- `Balance(ctx) (*Balance, error)`

## Notes
- **Auth:** the token is sent as `X-Token`. Your server must also be on the merchant IP
  allowlist (enforced server-side).
- **Idempotency:** reuse `MerchantRef` to safely retry create — a repeat returns the existing
  payment.
- **Refunds:** `Refund` returns only what the payer's Shad wallets paid; a card's share is
  refunded at the PSP. Reuse `MerchantRefundRef` to retry safely. A `PENDING` refund completes on
  its own — read it with `ListRefunds` rather than refunding again.
- **Errors:** non-2xx responses become `*APIError` with a stable `Code` (e.g.
  `shadpay.CodePaymentNotPayable`). Use `AsAPIError` to unwrap.
- **Redirect result is non-authoritative** — always `Verify` to learn the real outcome.

## Naming the payer

If you know the paying user's Shad identifier, pass it when you create the payment. It is
optional. It puts the payment into the user's ShadPay wallet history whether they pay from a wallet
or by card, and gives a card payment their wallet to fall back on if the bank cannot return money
to the card. If the user signs in at the checkout, their own sign-in takes its place.

```go
res, err := c.CreatePayment(ctx, shadpay.CreateInput{MerchantRef: "order-1001", AmountRial: 500_000,
	CallbackURL: "https://shop.example/pay/return", ShadIdentifier: user.ShadIdentifier})
```
