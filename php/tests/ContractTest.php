<?php

declare(strict_types=1);

namespace ShadPay\Tests;

use PHPUnit\Framework\TestCase;
use ShadPay\Client;

/**
 * Every route the merchant API exposes is called by this client, and no others.
 *
 * The contract is generated in the backend repository from its swaggo spec and copied to
 * contract/merchant-v1.json here. Five clients can agree with each other and still be wrong;
 * what they have to agree with is the backend. A route the API gains that this client never
 * calls fails here, rather than surfacing as a merchant who cannot reach half the surface.
 */
final class ContractTest extends TestCase
{
    /** @return array{routes: list<string>, error_codes: list<string>} */
    private function contract(): array
    {
        $raw = file_get_contents(__DIR__ . '/../../contract/merchant-v1.json');
        self::assertNotFalse($raw, 'the contract file is missing');
        /** @var array{routes: list<string>, error_codes: list<string>} $parsed */
        $parsed = json_decode($raw, true);
        self::assertNotEmpty($parsed['routes'], 'the contract lists no routes; this would pass vacuously');
        return $parsed;
    }

    public function testCallsEveryContractRouteAndNoOthers(): void
    {
        $seen = [];
        $transport = function (string $method, string $url, array $headers, ?string $payload) use (&$seen): array {
            // The id is put back as the template so the two sides are comparable.
            $path = str_replace('PID', '{id}', parse_url($url, PHP_URL_PATH));
            $seen[] = $method . ' ' . $path;
            return [200, json_encode(['data' => [], 'meta' => ['pagination' => ['has_more' => false]]])];
        };
        $client = new Client('https://api.test', 'tok', 30, $transport);

        $client->createPayment('ref', 1, 'https://m/cb');
        $client->getPayment('PID');
        $client->verify('PID');
        $client->reverse('PID');
        $client->refund('PID', 'R1', 1);
        $client->listRefunds('PID');
        $client->listPayments();
        $client->listSettlements();
        $client->listLedger();
        $client->balance();

        $seen = array_values(array_unique($seen));
        sort($seen);
        $expected = $this->contract()['routes'];
        sort($expected);
        self::assertSame($expected, $seen);
    }

    public function testHasANameForEveryErrorCode(): void
    {
        // By constant, not by literal: a code the contract gains that this class has not defined
        // cannot be listed here without defining it.
        $known = [
            Client::CODE_VALIDATION,
            Client::CODE_UNAUTHENTICATED,
            Client::CODE_IP_NOT_ALLOWED,
            Client::CODE_FORBIDDEN,
            Client::CODE_NOT_FOUND,
            Client::CODE_INVALID_STATE,
            Client::CODE_DUPLICATE_REF,
            Client::CODE_PAYMENT_NOT_PAYABLE,
            Client::CODE_PAYMENT_NOT_REFUNDABLE,
            Client::CODE_REFUND_EXCEEDS_REFUNDABLE,
            Client::CODE_REVERSE_NOT_SUPPORTED,
            Client::CODE_RATE_LIMITED,
            Client::CODE_PSP_ERROR,
            Client::CODE_INTERNAL,
        ];
        $missing = array_values(array_diff($this->contract()['error_codes'], $known));
        self::assertSame([], $missing, 'codes the API can return that this client cannot name');
    }
}
