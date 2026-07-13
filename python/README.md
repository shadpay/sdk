# ShadPay Python SDK

Thin, dependency-free client for the ShadPay merchant API (`/v1`). Python 3.9+. All amounts are
**integer Rial**.

```bash
pip install shadpay
```

## Usage

```python
from shadpay import Client, ApiError

client = Client("https://api.shadpay.ir", "YOUR_MERCHANT_TOKEN")

# Create a payment (idempotent on merchant_ref) and redirect the payer.
res = client.create_payment(
    merchant_ref="order-1001",
    amount_rial=500_000,   # 50,000 Toman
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
`create_payment` · `get_payment` · `verify` · `reverse` · `list_payments` · `list_settlements`
· `balance`.

## Notes
- **Auth:** token sent as `X-Token`; your server must be on the merchant IP allowlist.
- **Idempotency:** reuse `merchant_ref` to safely retry create.
- **Errors:** non-2xx responses raise `ApiError` with a stable `.code` (e.g.
  `PAYMENT_NOT_PAYABLE`).
- **The redirect result is non-authoritative** — always `verify` to learn the outcome.

## Develop
```bash
python -m unittest discover -s tests
```
