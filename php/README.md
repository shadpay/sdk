# ShadPay PHP SDK

Thin PHP client for the ShadPay merchant API (`/v1`). PHP 8.1+, cURL. All amounts are
**integer Rial**. Responses are associative arrays keyed as the API returns them.

```bash
composer require shadpay/sdk
```

## Usage

```php
use ShadPay\Client;
use ShadPay\ApiError;

$client = new Client('https://pay.shad.ir/backend', getenv('SHADPAY_TOKEN'));

// Create a payment (idempotent on merchant_ref) and redirect the payer.
$res = $client->createPayment('order-1001', 500000, 'https://shop.example/pay/return');
header('Location: ' . $res['redirect_url']); // send the payer to the PSP

// After the payer returns, verify server-to-server for the real outcome.
try {
    $p = $client->verify($res['id']);
    echo $p['state']; // "VERIFIED" | "FAILED" | ...
} catch (ApiError $e) {
    error_log("$e->code: {$e->getMessage()}");
}
```

## Methods
`createPayment` · `getPayment` · `verify` · `reverse` · `refund` · `listRefunds` · `listPayments` · `listLedger` · `listSettlements` ·
`balance`.

## Notes
- **Auth:** token sent as `X-Token`; your server must be on the merchant IP allowlist.
- **Idempotency:** reuse the `merchant_ref` to safely retry create.
- **Refunds:** `refund($paymentId, $merchantRefundRef, $amountRial, $reason = '')` returns only
  what the payer's Shad wallets paid; a card's share is refunded at the PSP. Reuse
  `$merchantRefundRef` to retry safely. A `PENDING` refund completes on its own — read it with
  `listRefunds`.
- **Errors:** non-2xx responses throw `ShadPay\ApiError` with a stable `->code` (e.g.
  `Client::CODE_PAYMENT_NOT_PAYABLE`).
- **The redirect result is non-authoritative** — always `verify` to learn the outcome.

## Develop
```bash
composer install
composer test   # phpunit
```

## Naming the payer

If you know the paying user's Shad identifier, pass it when you create the payment. It is
optional. It puts the payment into the user's ShadPay wallet history whether they pay from a wallet
or by card, and gives a card payment their wallet to fall back on if the bank cannot return money
to the card. If the user signs in at the checkout, their own sign-in takes its place.

```php
$client->createPayment('order-1001', 500000, 'https://shop.example/pay/return', $user->shadIdentifier);
```
