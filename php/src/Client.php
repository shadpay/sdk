<?php

declare(strict_types=1);

namespace ShadPay;

/**
 * ShadPay merchant API client (the /v1 surface).
 *
 * Thin wrapper over the standard response envelope and error codes. All amounts are integer
 * Rial — never floats; convert to Toman for display in your own code. Responses are returned as
 * associative arrays keyed exactly as the API returns them (e.g. 'amount_rial', 'redirect_url').
 */
final class Client
{
    // Stable error codes returned by the API (see docs/api-design.md).
    public const CODE_VALIDATION = 'VALIDATION_ERROR';
    public const CODE_UNAUTHENTICATED = 'UNAUTHENTICATED';
    public const CODE_IP_NOT_ALLOWED = 'IP_NOT_ALLOWED';
    public const CODE_FORBIDDEN = 'FORBIDDEN';
    public const CODE_NOT_FOUND = 'NOT_FOUND';
    public const CODE_INVALID_STATE = 'INVALID_STATE';
    public const CODE_DUPLICATE_REF = 'DUPLICATE_REF';
    public const CODE_PAYMENT_NOT_PAYABLE = 'PAYMENT_NOT_PAYABLE';
    /**
     * Nothing on this payment can be refunded through ShadPay: it is not verified, or no Shad
     * wallet paid any of it. A card's share is refunded at the PSP.
     */
    public const CODE_PAYMENT_NOT_REFUNDABLE = 'PAYMENT_NOT_REFUNDABLE';
    /** The refund asks for more than the payer's wallets paid and have not already been given back. */
    public const CODE_REFUND_EXCEEDS_REFUNDABLE = 'REFUND_EXCEEDS_REFUNDABLE';
    /**
     * The payment's PSP has no reverse before verify. ShadPay hides which PSP carried a
     * payment, so a merchant cannot predict this — which is why it has to be reachable here.
     */
    public const CODE_REVERSE_NOT_SUPPORTED = 'REVERSE_NOT_SUPPORTED';

    /**
     * Sent as the User-Agent. Without it every SDK request is indistinguishable from curl
     * server-side, so nobody can tell which clients merchants run or warn a version with a bug.
     */
    public const VERSION = '0.1.0';

    /**
     * Extra attempts a transient failure gets. Zero disables retrying.
     *
     * Retrying is safe on every operation this client exposes, and that is a property of the
     * API rather than a hope: create is idempotent on merchant_ref, verify and reverse are
     * idempotent by state machine and row lock, and reads are reads.
     */
    public const DEFAULT_RETRIES = 2;
    public const CODE_RATE_LIMITED = 'RATE_LIMITED';
    public const CODE_PSP_ERROR = 'PSP_ERROR';
    public const CODE_INTERNAL = 'INTERNAL_ERROR';

    private string $baseUrl;

    /** @var callable(string,string,array<string,string>,?string):array{0:int,1:string,2?:array<string,string>} */
    private $transport;

    /**
     * @param callable(string,string,array<string,string>,?string):array{0:int,1:string,2?:array<string,string>}|null $transport
     *        Optional transport override (method, url, headers, body) => [status, body] or
     *        [status, body, responseHeaders]; defaults to cURL. The third element is optional so
     *        a transport written against the earlier shape keeps working — it only loses the
     *        server's Retry-After, and the client falls back to its own backoff.
     */
    public function __construct(
        string $baseUrl,
        private string $token,
        private int $timeout = 30,
        ?callable $transport = null,
        private int $retries = self::DEFAULT_RETRIES
    ) {
        $this->baseUrl = rtrim($baseUrl, '/');
        $this->transport = $transport ?? [$this, 'curlTransport'];
    }

    /**
     * Create a payment (idempotent on merchant_ref) and return the created payment plus
     * 'redirect_url'.
     *
     * $shadIdentifier is the paying user's Shad identifier, when you know it. It puts the payment
     * into the user's wallet history however they pay, and gives a card payment their wallet to
     * fall back on.
     *
     * @return array<string,mixed>
     */
    public function createPayment(string $merchantRef, int $amountRial, string $callbackUrl, ?string $shadIdentifier = null): array
    {
        $body = [
            'merchant_ref' => $merchantRef,
            'amount_rial' => $amountRial,
            'callback_url' => $callbackUrl,
        ];
        if ($shadIdentifier !== null && $shadIdentifier !== '') {
            $body['shad_identifier'] = $shadIdentifier;
        }
        return $this->request('POST', '/v1/payments', $body)['data'];
    }

    /** @return array<string,mixed> */
    public function getPayment(string $id): array
    {
        return $this->request('GET', '/v1/payments/' . rawurlencode($id))['data'];
    }

    /**
     * Confirm a paid payment against the PSP and capture it. Idempotent.
     *
     * @return array<string,mixed>
     */
    public function verify(string $id): array
    {
        return $this->request('POST', '/v1/payments/' . rawurlencode($id) . '/verify')['data'];
    }

    /**
     * Return the money to the payer before settlement. Idempotent.
     *
     * @return array<string,mixed>
     */
    public function reverse(string $id): array
    {
        return $this->request('POST', '/v1/payments/' . rawurlencode($id) . '/reverse')['data'];
    }

    /**
     * Return part or all of what the payer's Shad wallets paid for a verified payment, each wallet
     * its own share. A card's share is not refunded here; it is returned at the PSP. Idempotent on
     * $merchantRefundRef. A refund whose status is PENDING completes on its own: read it again with
     * listRefunds rather than refunding again.
     *
     * @return array<string,mixed>
     */
    public function refund(string $paymentId, string $merchantRefundRef, int $amountRial, string $reason = ''): array
    {
        $body = ['merchant_refund_ref' => $merchantRefundRef, 'amount_rial' => $amountRial];
        if ($reason !== '') {
            $body['reason'] = $reason;
        }
        return $this->request('POST', '/v1/payments/' . rawurlencode($paymentId) . '/refunds', $body)['data'];
    }

    /**
     * A payment's refunds, oldest first.
     *
     * @return array<int,array<string,mixed>>
     */
    public function listRefunds(string $paymentId): array
    {
        return $this->listPage('/v1/payments/' . rawurlencode($paymentId) . '/refunds', null, 0)['items'];
    }

    /** @return array{items:array<int,array<string,mixed>>,next_cursor:?string,has_more:bool} */
    public function listPayments(?string $cursor = null, int $limit = 0): array
    {
        return $this->listPage('/v1/payments', $cursor, $limit);
    }

    /**
     * A page of the merchant's ledger entries, newest first. This is the statement behind the
     * balance: what each figure is made of.
     *
     * @return array{items:array<int,array<string,mixed>>,next_cursor:?string,has_more:bool}
     */
    public function listLedger(?string $cursor = null, int $limit = 0): array
    {
        return $this->listPage('/v1/ledger', $cursor, $limit);
    }

    /** @return array{items:array<int,array<string,mixed>>,next_cursor:?string,has_more:bool} */
    public function listSettlements(?string $cursor = null, int $limit = 0): array
    {
        return $this->listPage('/v1/settlements', $cursor, $limit);
    }

    /** @return array<string,mixed> */
    public function balance(): array
    {
        return $this->request('GET', '/v1/balance')['data'];
    }

    /** @return array{items:array<int,array<string,mixed>>,next_cursor:?string,has_more:bool} */
    private function listPage(string $path, ?string $cursor, int $limit): array
    {
        $params = [];
        if ($cursor !== null && $cursor !== '') {
            $params['cursor'] = $cursor;
        }
        if ($limit > 0) {
            $params['limit'] = (string) $limit;
        }
        if ($params !== []) {
            $path .= '?' . http_build_query($params);
        }
        $env = $this->request('GET', $path);
        $pg = $env['meta']['pagination'] ?? [];

        return [
            'items' => $env['data'] ?? [],
            'next_cursor' => $pg['next_cursor'] ?? null,
            'has_more' => (bool) ($pg['has_more'] ?? false),
        ];
    }

    /**
     * @param array<string,mixed>|null $body
     * @return array<string,mixed>
     */
    private function request(string $method, string $path, ?array $body = null): array
    {
        $attempt = 0;
        while (true) {
            try {
                return $this->attempt($method, $path, $body);
            } catch (ApiError $e) {
                if ($attempt >= $this->retries || !self::retryableStatus($e->status)) {
                    throw $e;
                }
                $wait = self::waitMicros($attempt, $e);
            }
            // Jittered exponential backoff, or whatever Retry-After asked for. A fixed-delay loop
            // from every integrator at once is how a struggling service is kept struggling, and
            // ignoring the delay the server named is the same mistake with extra steps.
            usleep($wait);
            $attempt++;
        }
    }

    /**
     * Only 429, 502, 503 and 504. Every other 4xx means the same thing however many times it is
     * sent, and retrying it wastes the caller's time and ours.
     */
    private static function retryableStatus(int $status): bool
    {
        return in_array($status, [429, 502, 503, 504], true);
    }

    /**
     * How long to wait before the next attempt: what the server asked for, if it asked, and
     * otherwise 250ms, 500ms, 1s… capped at 4s, with jitter.
     *
     * The server's figure is capped too. Retry-After is a hint from a service under load, not an
     * instruction to hold a merchant's request open for an unbounded time.
     */
    private static function waitMicros(int $attempt, ApiError $e): int
    {
        if ($e->retryAfterSeconds > 0) {
            return (int) min($e->retryAfterSeconds * 1_000_000, self::MAX_RETRY_AFTER_MICROS);
        }
        $base = (int) min(250_000 * (2 ** $attempt), 4_000_000);
        return $base + random_int(0, intdiv($base, 2));
    }

    /** The longest a server-named delay is honoured for: 30 seconds. */
    private const MAX_RETRY_AFTER_MICROS = 30_000_000;

    /** @param array<string,mixed>|null $body @return array<string,mixed> */
    private function attempt(string $method, string $path, ?array $body = null): array
    {
        $headers = [
            'X-Token: ' . $this->token,
            'Accept: application/json',
            'User-Agent: shadpay-php/' . self::VERSION,
        ];
        $payload = null;
        if ($body !== null) {
            $payload = json_encode($body, JSON_UNESCAPED_SLASHES);
            $headers[] = 'Content-Type: application/json';
        }

        $response = ($this->transport)($method, $this->baseUrl . $path, $headers, $payload);
        [$status, $raw] = [$response[0], $response[1]];
        /** @var array<string,string> $responseHeaders */
        $responseHeaders = $response[2] ?? [];

        $env = $raw !== '' ? json_decode($raw, true) : [];
        if (!is_array($env)) {
            $env = [];
        }
        if ($status < 200 || $status >= 300 || isset($env['error'])) {
            $err = $env['error'] ?? ['code' => self::CODE_INTERNAL, 'message' => 'request failed'];
            throw new ApiError(
                (string) ($err['code'] ?? self::CODE_INTERNAL),
                (string) ($err['message'] ?? 'request failed'),
                $status,
                $err['details'] ?? [],
                self::retryAfterSeconds($responseHeaders)
            );
        }

        return $env;
    }

    /**
     * Reads the server's Retry-After, in the seconds form this API sends. Header names are
     * compared case-insensitively because nothing guarantees the case they arrive in.
     *
     * @param array<string,string> $headers
     */
    private static function retryAfterSeconds(array $headers): int
    {
        foreach ($headers as $name => $value) {
            if (strcasecmp((string) $name, 'Retry-After') === 0 && ctype_digit(trim((string) $value))) {
                return (int) trim((string) $value);
            }
        }
        return 0;
    }

    /**
     * @param array<int,string> $headers
     * @return array{0:int,1:string,2:array<string,string>}
     */
    private function curlTransport(string $method, string $url, array $headers, ?string $body): array
    {
        $ch = curl_init($url);
        curl_setopt_array($ch, [
            CURLOPT_CUSTOMREQUEST => $method,
            CURLOPT_HTTPHEADER => $headers,
            CURLOPT_RETURNTRANSFER => true,
            CURLOPT_TIMEOUT => $this->timeout,
            CURLOPT_CONNECTTIMEOUT => 10,
        ]);
        $responseHeaders = [];
        curl_setopt($ch, CURLOPT_HEADERFUNCTION, function ($_ch, string $line) use (&$responseHeaders): int {
            $parts = explode(':', $line, 2);
            if (count($parts) === 2) {
                $responseHeaders[trim($parts[0])] = trim($parts[1]);
            }
            return strlen($line);
        });
        if ($body !== null) {
            curl_setopt($ch, CURLOPT_POSTFIELDS, $body);
        }
        $raw = curl_exec($ch);
        if ($raw === false) {
            $msg = curl_error($ch);
            curl_close($ch);
            throw new ApiError(self::CODE_INTERNAL, 'transport error: ' . $msg, 0);
        }
        $status = (int) curl_getinfo($ch, CURLINFO_RESPONSE_CODE);
        curl_close($ch);

        return [$status, (string) $raw, $responseHeaders];
    }
}
