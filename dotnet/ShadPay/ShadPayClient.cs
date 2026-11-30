using System.Net;
using System.Net.Http.Json;
using System.Text;
using System.Text.Json;
using System.Text.Json.Serialization;

namespace ShadPay;

/// <summary>Stable error codes returned by the API (see docs/api-design.md).</summary>
public static class ErrorCodes
{
    public const string Validation = "VALIDATION_ERROR";
    public const string Unauthenticated = "UNAUTHENTICATED";
    public const string IpNotAllowed = "IP_NOT_ALLOWED";
    public const string Forbidden = "FORBIDDEN";
    public const string NotFound = "NOT_FOUND";
    public const string InvalidState = "INVALID_STATE";
    public const string DuplicateRef = "DUPLICATE_REF";
    public const string PaymentNotPayable = "PAYMENT_NOT_PAYABLE";

    /// <summary>
    /// Nothing on this payment can be refunded through ShadPay: it is not verified, or no Shad
    /// wallet paid any of it. A card's share is refunded at the PSP.
    /// </summary>
    public const string PaymentNotRefundable = "PAYMENT_NOT_REFUNDABLE";

    /// <summary>The refund asks for more than the payer's wallets paid and have not already been given back.</summary>
    public const string RefundExceedsRefundable = "REFUND_EXCEEDS_REFUNDABLE";

    /// <summary>
    /// The payment's PSP has no reverse before verify. ShadPay hides which PSP carried a
    /// payment, so a merchant cannot predict this — which is why it has to be reachable here.
    /// </summary>
    public const string ReverseNotSupported = "REVERSE_NOT_SUPPORTED";
    public const string RateLimited = "RATE_LIMITED";
    public const string PspError = "PSP_ERROR";
    public const string Internal = "INTERNAL_ERROR";
}

/// <summary>One field-level validation error.</summary>
public sealed record FieldError(
    [property: JsonPropertyName("field")] string Field,
    [property: JsonPropertyName("message")] string Message);

/// <summary>A non-2xx response mapped to the standard error envelope.</summary>
public sealed class ApiException : Exception
{
    public string Code { get; }
    public int Status { get; }
    public IReadOnlyList<FieldError> Details { get; }

    /// <summary>What the server asked for on a 429. Null when it sent nothing.</summary>
    public TimeSpan? RetryAfter { get; init; }

    public ApiException(string code, string message, int status, IReadOnlyList<FieldError>? details = null)
        : base($"shadpay: {message} ({code}, http {status})")
    {
        Code = code;
        Status = status;
        Details = details ?? Array.Empty<FieldError>();
    }
}

/// <summary>A transaction in the merchant's own view. Amounts are integer Rial.</summary>
public sealed record Payment(
    [property: JsonPropertyName("id")] string Id,
    [property: JsonPropertyName("merchant_ref")] string MerchantRef,
    [property: JsonPropertyName("amount_rial")] long AmountRial,
    [property: JsonPropertyName("state")] string State,
    [property: JsonPropertyName("created_at")] string CreatedAt,
    [property: JsonPropertyName("settled_amount_rial")] long? SettledAmountRial = null);

/// <summary>A created (or idempotently-returned existing) payment plus the payer redirect URL.</summary>
public sealed record CreateResult(
    [property: JsonPropertyName("id")] string Id,
    [property: JsonPropertyName("merchant_ref")] string MerchantRef,
    [property: JsonPropertyName("amount_rial")] long AmountRial,
    [property: JsonPropertyName("state")] string State,
    [property: JsonPropertyName("created_at")] string CreatedAt,
    [property: JsonPropertyName("redirect_url")] string RedirectUrl,
    [property: JsonPropertyName("settled_amount_rial")] long? SettledAmountRial = null);

/// <summary>
/// Money returned to the Shad wallets that paid for a payment. Status is PENDING while it is on
/// its way back and SUCCEEDED once every wallet has it; a pending refund completes on its own, so
/// read it again rather than refunding again.
/// </summary>
public sealed record Refund(
    [property: JsonPropertyName("id")] string Id,
    [property: JsonPropertyName("payment_id")] string PaymentId,
    [property: JsonPropertyName("merchant_refund_ref")] string MerchantRefundRef,
    [property: JsonPropertyName("amount_rial")] long AmountRial,
    [property: JsonPropertyName("status")] string Status,
    [property: JsonPropertyName("created_at")] string CreatedAt,
    [property: JsonPropertyName("reason")] string? Reason = null,
    [property: JsonPropertyName("completed_at")] string? CompletedAt = null);

public sealed record Balance(
    [property: JsonPropertyName("settleable_rial")] long SettleableRial,
    [property: JsonPropertyName("settled_rial")] long SettledRial,
    [property: JsonPropertyName("updated_at")] string? UpdatedAt = null);

public sealed record Settlement(
    [property: JsonPropertyName("id")] string Id,
    [property: JsonPropertyName("period_start")] string PeriodStart,
    [property: JsonPropertyName("period_end")] string PeriodEnd,
    [property: JsonPropertyName("gross_rial")] long GrossRial,
    [property: JsonPropertyName("fee_rial")] long FeeRial,
    [property: JsonPropertyName("net_rial")] long NetRial,
    [property: JsonPropertyName("status")] string Status,
    [property: JsonPropertyName("created_at")] string CreatedAt,
    [property: JsonPropertyName("reference")] string? Reference = null,
    [property: JsonPropertyName("settled_at")] string? SettledAt = null);

/// <summary>
/// One signed line in the merchant's ledger. Amounts are integer Rial: a capture is positive,
/// a fee and a reversal are negative, and a fee given back with a refund is positive.
/// </summary>
public sealed record LedgerEntry(
    [property: JsonPropertyName("id")] string Id,
    [property: JsonPropertyName("entry_type")] string EntryType,
    [property: JsonPropertyName("amount_rial")] long AmountRial,
    [property: JsonPropertyName("created_at")] string CreatedAt,
    [property: JsonPropertyName("payment_id")] string? PaymentId = null,
    [property: JsonPropertyName("settlement_id")] string? SettlementId = null);

/// <summary>A keyset-paginated slice. Pass NextCursor to the next call while HasMore is true.</summary>
public sealed record Page<T>(IReadOnlyList<T> Items, string? NextCursor, bool HasMore);

/// <summary>Client for one ShadPay environment authenticated with one merchant token.</summary>
public sealed class ShadPayClient
{
    private static readonly JsonSerializerOptions Json = new() { PropertyNameCaseInsensitive = true };

    private readonly HttpClient _http;
    private readonly string _baseUrl;
    private readonly string _token;

    /// <summary>This client's version, sent as the User-Agent.</summary>
    public const string Version = "1.2.0";

    /// <summary>
    /// Extra attempts a transient failure gets. Zero disables retrying.
    ///
    /// Retrying is safe on every operation this client exposes, and that is a property of the
    /// API rather than a hope: create is idempotent on merchantRef, verify and reverse are
    /// idempotent by state machine and row lock, and reads are reads.
    /// </summary>
    public int Retries { get; init; } = 2;

    /// <summary>Create a ShadPay API client.</summary>
    /// <param name="baseUrl">API root, e.g. "https://pay.shad.ir/backend".</param>
    /// <param name="token">Merchant static API token (sent as X-Token).</param>
    /// <param name="httpClient">Optional HttpClient (inject a handler to test or tune transport).</param>
    public ShadPayClient(string baseUrl, string token, HttpClient? httpClient = null)
    {
        _baseUrl = baseUrl.TrimEnd('/');
        _token = token;
        _http = httpClient ?? new HttpClient { Timeout = TimeSpan.FromSeconds(30) };
    }

    /// <summary>Create a payment (idempotent on merchantRef) and get the payer redirect URL.</summary>
    public Task<CreateResult> CreatePaymentAsync(string merchantRef, long amountRial, string callbackUrl, CancellationToken ct = default)
        => CreatePaymentAsync(merchantRef, amountRial, callbackUrl, null, ct);

    /// <summary>
    /// Create a payment naming the paying user. <paramref name="shadIdentifier"/> is their Shad
    /// identifier, when you know it: it puts the payment into the user's wallet history however
    /// they pay, and gives a card payment their wallet to fall back on.
    /// </summary>
    public Task<CreateResult> CreatePaymentAsync(string merchantRef, long amountRial, string callbackUrl, string? shadIdentifier, CancellationToken ct = default)
    {
        var body = new Dictionary<string, object>
        {
            ["merchant_ref"] = merchantRef,
            ["amount_rial"] = amountRial,
            ["callback_url"] = callbackUrl,
        };
        if (!string.IsNullOrEmpty(shadIdentifier))
        {
            body["shad_identifier"] = shadIdentifier;
        }
        return RequestAsync<CreateResult>(HttpMethod.Post, "/v1/payments", body, ct);
    }

    public Task<Payment> GetPaymentAsync(string id, CancellationToken ct = default)
        => RequestAsync<Payment>(HttpMethod.Get, $"/v1/payments/{Uri.EscapeDataString(id)}", null, ct);

    /// <summary>Confirm a paid payment against the PSP and capture it. Idempotent.</summary>
    public Task<Payment> VerifyAsync(string id, CancellationToken ct = default)
        => RequestAsync<Payment>(HttpMethod.Post, $"/v1/payments/{Uri.EscapeDataString(id)}/verify", null, ct);

    /// <summary>Return the money to the payer before settlement. Idempotent.</summary>
    public Task<Payment> ReverseAsync(string id, CancellationToken ct = default)
        => RequestAsync<Payment>(HttpMethod.Post, $"/v1/payments/{Uri.EscapeDataString(id)}/reverse", null, ct);

    /// <summary>
    /// Return part or all of what the payer's Shad wallets paid for a verified payment, each
    /// wallet its own share. A card's share is not refunded here; it is returned at the PSP.
    /// Idempotent on <paramref name="merchantRefundRef"/>.
    /// </summary>
    public Task<Refund> RefundAsync(string paymentId, string merchantRefundRef, long amountRial, string? reason = null, CancellationToken ct = default)
    {
        var body = new Dictionary<string, object>
        {
            ["merchant_refund_ref"] = merchantRefundRef,
            ["amount_rial"] = amountRial,
        };
        if (!string.IsNullOrEmpty(reason)) body["reason"] = reason;
        return RequestAsync<Refund>(HttpMethod.Post, $"/v1/payments/{Uri.EscapeDataString(paymentId)}/refunds", body, ct);
    }

    /// <summary>A payment's refunds, oldest first.</summary>
    public async Task<IReadOnlyList<Refund>> ListRefundsAsync(string paymentId, CancellationToken ct = default)
        => (await ListAsync<Refund>($"/v1/payments/{Uri.EscapeDataString(paymentId)}/refunds", null, 0, ct).ConfigureAwait(false)).Items;

    public Task<Page<Payment>> ListPaymentsAsync(string? cursor = null, int limit = 0, CancellationToken ct = default)
        => ListAsync<Payment>("/v1/payments", cursor, limit, ct);

    /// <summary>
    /// A page of the merchant's ledger entries, newest first. This is the statement behind the
    /// balance: what each figure is made of.
    /// </summary>
    public Task<Page<LedgerEntry>> ListLedgerAsync(string? cursor = null, int limit = 0, CancellationToken ct = default)
        => ListAsync<LedgerEntry>("/v1/ledger", cursor, limit, ct);

    public Task<Page<Settlement>> ListSettlementsAsync(string? cursor = null, int limit = 0, CancellationToken ct = default)
        => ListAsync<Settlement>("/v1/settlements", cursor, limit, ct);

    public Task<Balance> BalanceAsync(CancellationToken ct = default)
        => RequestAsync<Balance>(HttpMethod.Get, "/v1/balance", null, ct);

    private async Task<Page<T>> ListAsync<T>(string path, string? cursor, int limit, CancellationToken ct)
    {
        var query = new List<string>();
        if (!string.IsNullOrEmpty(cursor)) query.Add("cursor=" + Uri.EscapeDataString(cursor));
        if (limit > 0) query.Add("limit=" + limit);
        if (query.Count > 0) path += "?" + string.Join("&", query);

        var env = await SendAsync(HttpMethod.Get, path, null, ct).ConfigureAwait(false);
        var items = env.Data.HasValue && env.Data.Value.ValueKind == JsonValueKind.Array
            ? env.Data.Value.Deserialize<List<T>>(Json) ?? new List<T>()
            : new List<T>();
        return new Page<T>(items, env.Meta?.Pagination?.NextCursor, env.Meta?.Pagination?.HasMore ?? false);
    }

    private async Task<T> RequestAsync<T>(HttpMethod method, string path, object? body, CancellationToken ct)
    {
        var env = await SendAsync(method, path, body, ct).ConfigureAwait(false);
        return env.Data!.Value.Deserialize<T>(Json)!;
    }

    private async Task<Envelope> SendAsync(HttpMethod method, string path, object? body, CancellationToken ct)
    {
        for (var attempt = 0; ; attempt++)
        {
            try
            {
                return await AttemptAsync(method, path, body, ct).ConfigureAwait(false);
            }
            catch (ApiException e) when (attempt < Retries && IsRetryable(e.Status))
            {
                await Task.Delay(Backoff(attempt, e), ct).ConfigureAwait(false);
            }
            catch (HttpRequestException) when (attempt < Retries)
            {
                // The request may not have arrived at all; every operation here is idempotent.
                await Task.Delay(Backoff(attempt, null), ct).ConfigureAwait(false);
            }
        }
    }

    /// <summary>
    /// Only 429, 502, 503 and 504. Every other 4xx means the same thing however many times it is
    /// sent, and retrying it wastes the caller's time and ours.
    /// </summary>
    private static bool IsRetryable(int status) => status is 429 or 502 or 503 or 504;

    /// <summary>250ms, 500ms, 1s… capped, with jitter, or whatever Retry-After asked for.</summary>
    private static TimeSpan Backoff(int attempt, ApiException? e)
    {
        if (e?.RetryAfter is { } wait && wait > TimeSpan.Zero) return wait;
        var baseMs = Math.Min(250 * Math.Pow(2, attempt), 4000);
        return TimeSpan.FromMilliseconds(baseMs + Random.Shared.Next((int)(baseMs / 2) + 1));
    }

    private async Task<Envelope> AttemptAsync(HttpMethod method, string path, object? body, CancellationToken ct)
    {
        using var req = new HttpRequestMessage(method, _baseUrl + path);
        req.Headers.TryAddWithoutValidation("X-Token", _token);
        req.Headers.TryAddWithoutValidation("Accept", "application/json");
        // Without this every SDK request is indistinguishable from curl server-side, so nobody
        // can tell which clients merchants run or warn a version with a known bug.
        req.Headers.TryAddWithoutValidation("User-Agent", "shadpay-dotnet/" + Version);
        if (body is not null)
        {
            req.Content = new StringContent(JsonSerializer.Serialize(body), Encoding.UTF8, "application/json");
        }

        using var resp = await _http.SendAsync(req, ct).ConfigureAwait(false);
        var raw = await resp.Content.ReadAsStringAsync(ct).ConfigureAwait(false);

        Envelope env = default;
        if (!string.IsNullOrEmpty(raw))
        {
            try { env = JsonSerializer.Deserialize<Envelope>(raw, Json); }
            catch (JsonException) when (resp.IsSuccessStatusCode)
            {
                throw new ApiException(ErrorCodes.Internal, "invalid JSON response", (int)resp.StatusCode);
            }
        }

        if (!resp.IsSuccessStatusCode || env.Error is not null)
        {
            var err = env.Error;
            throw new ApiException(err?.Code ?? ErrorCodes.Internal, err?.Message ?? "request failed",
                (int)resp.StatusCode, err?.Details)
            {
                RetryAfter = resp.Headers.RetryAfter?.Delta,
            };
        }
        return env;
    }

    private struct Envelope
    {
        [JsonPropertyName("data")] public JsonElement? Data { get; set; }
        [JsonPropertyName("meta")] public MetaBlock? Meta { get; set; }
        [JsonPropertyName("error")] public ErrorBlock? Error { get; set; }
    }

    private sealed class MetaBlock
    {
        [JsonPropertyName("pagination")] public PaginationBlock? Pagination { get; set; }
    }

    private sealed class PaginationBlock
    {
        [JsonPropertyName("next_cursor")] public string? NextCursor { get; set; }
        [JsonPropertyName("has_more")] public bool HasMore { get; set; }
        [JsonPropertyName("limit")] public int Limit { get; set; }
    }

    private sealed class ErrorBlock
    {
        [JsonPropertyName("code")] public string Code { get; set; } = ErrorCodes.Internal;
        [JsonPropertyName("message")] public string Message { get; set; } = "";
        [JsonPropertyName("details")] public List<FieldError>? Details { get; set; }
    }
}
