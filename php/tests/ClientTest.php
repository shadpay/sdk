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
}
