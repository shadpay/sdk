# ShadPay Python SDK

Thin, dependency-free client for the ShadPay merchant API (`/v1`). Python 3.9+. All amounts are
**integer Rial**.

```bash
pip install shadpay
```

## Usage

```python
from shadpay import Client, ApiError

client = Client("https://pay.shad.ir/backend", "YOUR_MERCHANT_TOKEN")

# Create a payment (idempotent on merchant_ref) and redirect the payer.
res = client.create_payment(
    merchant_ref="order-1001",
    amount_rial=500_000,   # 500,000 Rial
    callback_url="https://shop.example/pay/return",
)
# redirect the browser to res.redirect_url

# After the payer returns, verify server-to-server for the real outcome.
try:
    p = client.verify(res.id)
    print(p.state)  # "VERIFIED" | "FAILED" | ...
except ApiError as e:
    print(e.code, e.message)
```

## Methods
`create_payment` · `get_payment` · `verify` · `reverse` · `refund` · `list_refunds` · `list_payments` · `list_ledger` · `list_settlements`
· `balance`.

## Notes
- **Auth:** token sent as `X-Token`; your server must be on the merchant IP allowlist.
- **Idempotency:** reuse `merchant_ref` to safely retry create.
- **Refunds:** `refund(payment_id, merchant_refund_ref, amount_rial, reason="")` returns only what
  the payer's Shad wallets paid; a card's share is refunded at the PSP. Reuse `merchant_refund_ref`
  to retry safely. A `PENDING` refund completes on its own — read it with `list_refunds`.
- **Errors:** non-2xx responses raise `ApiError` with a stable `.code` (e.g.
  `PAYMENT_NOT_PAYABLE`).
- **The redirect result is non-authoritative** — always `verify` to learn the outcome.

## Develop
```bash
python -m unittest discover -s tests
```

## Naming the payer

If you know the paying user's Shad identifier, pass it when you create the payment. It is
optional. It puts the payment into the user's ShadPay wallet history whether they pay from a wallet
or by card, and gives a card payment their wallet to fall back on if the bank cannot return money
to the card. If the user signs in at the checkout, their own sign-in takes its place.

```python
client.create_payment("order-1001", 500_000, "https://shop.example/pay/return",
                      shad_identifier=user.shad_identifier)
```
