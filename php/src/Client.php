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
    public const CODE_RATE_LIMITED = 'RATE_LIMITED';
    public const CODE_PSP_ERROR = 'PSP_ERROR';
    public const CODE_INTERNAL = 'INTERNAL_ERROR';

    private string $baseUrl;

    /** @var callable(string,string,array<string,string>,?string):array{0:int,1:string} */
    private $transport;

    /**
     * @param callable(string,string,array<string,string>,?string):array{0:int,1:string}|null $transport
     *        Optional transport override (method, url, headers, body) => [status, body]; defaults to cURL.
     */
    public function __construct(
        string $baseUrl,
        private string $token,
        private int $timeout = 30,
        ?callable $transport = null
    ) {
        $this->baseUrl = rtrim($baseUrl, '/');
        $this->transport = $transport ?? [$this, 'curlTransport'];
    }

    /**
     * Create a payment (idempotent on merchant_ref) and return the created payment plus
     * 'redirect_url'.
     *
     * @return array<string,mixed>
     */
    public function createPayment(string $merchantRef, int $amountRial, string $callbackUrl): array
    {
        return $this->request('POST', '/v1/payments', [
            'merchant_ref' => $merchantRef,
            'amount_rial' => $amountRial,
            'callback_url' => $callbackUrl,
        ])['data'];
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
        $headers = ['X-Token: ' . $this->token, 'Accept: application/json'];
        $payload = null;
        if ($body !== null) {
            $payload = json_encode($body, JSON_UNESCAPED_SLASHES);
            $headers[] = 'Content-Type: application/json';
        }

        [$status, $raw] = ($this->transport)($method, $this->baseUrl . $path, $headers, $payload);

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
                $err['details'] ?? []
            );
        }

        return $env;
    }

    /**
     * @param array<int,string> $headers
     * @return array{0:int,1:string}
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
