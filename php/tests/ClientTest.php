<?php

declare(strict_types=1);

namespace ShadPay\Tests;

use PHPUnit\Framework\TestCase;
use ShadPay\ApiError;
use ShadPay\Client;

final class ClientTest extends TestCase
{
    /** Builds a client with a stub transport returning a fixed status+body, capturing the request. */
    private function clientReturning(int $status, array $body, array &$captured): Client
    {
        $transport = function (string $method, string $url, array $headers, ?string $payload) use ($status, $body, &$captured): array {
            $captured = ['method' => $method, 'url' => $url, 'headers' => $headers, 'body' => $payload];
            return [$status, json_encode($body)];
        };
        return new Client('https://api.test', 'tok-123', 30, $transport);
    }

    public function testCreatePayment(): void
    {
        $captured = [];
        $client = $this->clientReturning(201, ['data' => [
            'id' => 'p1', 'merchant_ref' => 'ref-1', 'amount_rial' => 50000,
            'state' => 'CREATED', 'created_at' => '2026-01-01T00:00:00Z',
            'redirect_url' => 'https://psp/pay/abc',
        ]], $captured);

        $res = $client->createPayment('ref-1', 50000, 'https://m/cb');

        $this->assertSame('p1', $res['id']);
        $this->assertSame('https://psp/pay/abc', $res['redirect_url']);
        $this->assertContains('X-Token: tok-123', $captured['headers']);
        $this->assertSame(50000, json_decode($captured['body'], true)['amount_rial']);
    }

    public function testVerify(): void
    {
        $captured = [];
        $client = $this->clientReturning(200, ['data' => [
            'id' => 'p1', 'state' => 'VERIFIED', 'settled_amount_rial' => 50000,
        ]], $captured);

        $p = $client->verify('p1');
        $this->assertSame('VERIFIED', $p['state']);
        $this->assertSame(50000, $p['settled_amount_rial']);
        $this->assertSame('POST', $captured['method']);
        $this->assertStringEndsWith('/v1/payments/p1/verify', $captured['url']);
    }

    public function testListPagination(): void
    {
        $captured = [];
        $client = $this->clientReturning(200, [
            'data' => [['id' => 'p1'], ['id' => 'p2']],
            'meta' => ['pagination' => ['next_cursor' => 'cur2', 'has_more' => true, 'limit' => 2]],
        ], $captured);

        $page = $client->listPayments(null, 2);
        $this->assertCount(2, $page['items']);
        $this->assertSame('cur2', $page['next_cursor']);
        $this->assertTrue($page['has_more']);
        $this->assertStringContainsString('limit=2', $captured['url']);
    }

    public function testRefund(): void
    {
        $captured = [];
        $client = $this->clientReturning(201, ['data' => [
            'id' => 'r1', 'payment_id' => 'p1', 'merchant_refund_ref' => 'RFD-1',
            'amount_rial' => 500000, 'status' => 'SUCCEEDED',
        ]], $captured);

        $r = $client->refund('p1', 'RFD-1', 500000);
        $this->assertSame('SUCCEEDED', $r['status']);
        $this->assertSame('POST', $captured['method']);
        $this->assertStringEndsWith('/v1/payments/p1/refunds', $captured['url']);
        $this->assertSame(['merchant_refund_ref' => 'RFD-1', 'amount_rial' => 500000], json_decode($captured['body'], true));
    }

    public function testRefundTooLargeMapsToApiError(): void
    {
        $captured = [];
        $client = $this->clientReturning(409, ['error' => ['code' => 'REFUND_EXCEEDS_REFUNDABLE', 'message' => 'too much']], $captured);

        try {
            $client->refund('p1', 'R', 1);
            $this->fail('expected ApiError');
        } catch (ApiError $e) {
            $this->assertSame(Client::CODE_REFUND_EXCEEDS_REFUNDABLE, $e->code);
            $this->assertSame(409, $e->status);
        }
    }

    public function testErrorMapsToApiError(): void
    {
        $captured = [];
        $client = $this->clientReturning(422, ['error' => ['code' => 'PAYMENT_NOT_PAYABLE', 'message' => 'payment is not payable']], $captured);

        try {
            $client->verify('p1');
            $this->fail('expected ApiError');
        } catch (ApiError $e) {
            $this->assertSame('PAYMENT_NOT_PAYABLE', $e->code);
            $this->assertSame(422, $e->status);
        }
    }

    /**
     * A 429 is retried after the delay the server named, not after this client's own guess.
     *
     * The delay itself is not waited out here — that would make the suite sleep — what is
     * asserted is that the header reached the error, which is what the retry loop reads.
     */
    public function testRetryAfterReachesTheError(): void
    {
        $calls = 0;
        $transport = function () use (&$calls): array {
            $calls++;
            return [429, json_encode(['error' => ['code' => 'RATE_LIMITED', 'message' => 'slow down']]), ['Retry-After' => '1']];
        };
        // No retries, so the first error is the one raised and the suite does not sleep.
        $client = new Client('https://api.test', 'tok', 30, $transport, 0);

        try {
            $client->balance();
            self::fail('expected an ApiError');
        } catch (ApiError $e) {
            self::assertSame(429, $e->status);
            self::assertSame(1, $e->retryAfterSeconds);
        }
        self::assertSame(1, $calls, 'a client with no retries must attempt once');
    }

    /** A transport written against the older two-element shape still works; it just has no hint. */
    public function testATransportWithoutHeadersStillWorks(): void
    {
        $transport = fn (): array => [200, json_encode(['data' => ['settleable_rial' => 5]])];
        $balance = (new Client('https://api.test', 'tok', 30, $transport))->balance();
        self::assertSame(5, $balance['settleable_rial']);
    }
}
