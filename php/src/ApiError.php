<?php

declare(strict_types=1);

namespace ShadPay;

/**
 * A non-2xx response mapped to the standard error envelope.
 */
final class ApiError extends \RuntimeException
{
    /** @param array<int,array{field:string,message:string}> $details */
    public function __construct(
        public readonly string $code,
        string $message,
        public readonly int $status,
        public readonly array $details = []
    ) {
        parent::__construct(sprintf('shadpay: %s (%s, http %d)', $message, $code, $status));
    }
}
