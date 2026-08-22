<?php

declare(strict_types=1);

namespace ShadPay;

/**
 * A non-2xx response mapped to the standard error envelope.
 */
final class ApiError extends \RuntimeException
{
    /**
     * The standard error code, e.g. PAYMENT_NOT_PAYABLE.
     *
     * It is assigned rather than declared. \Exception already has a $code property, and PHP 8.5
     * refuses to redeclare it as readonly — the SDK fatals on load there, which is a client that
     * simply does not run on a current PHP. Assigning to the inherited property keeps
     * `$e->code` reading as the string it always did, on every supported version.
     *
     * @var string
     */
    public $code;

    /**
     * @param array<int,array{field:string,message:string}> $details
     * @param int $retryAfterSeconds What the server asked for on a 429, in seconds. Zero when it
     *        sent nothing — the client then falls back to its own backoff.
     */
    public function __construct(
        string $code,
        string $message,
        public readonly int $status,
        public readonly array $details = [],
        public readonly int $retryAfterSeconds = 0
    ) {
        parent::__construct(sprintf('shadpay: %s (%s, http %d)', $message, $code, $status));
        $this->code = $code;
    }
}
