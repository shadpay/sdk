using System.Net;
using System.Text;
using System.Text.Json;
using Xunit;

namespace ShadPay.Tests;

// RecordingHandler answers everything with an empty envelope and remembers what was asked for.
internal sealed class RecordingHandler : HttpMessageHandler
{
    public List<string> Seen { get; } = new();

    protected override Task<HttpResponseMessage> SendAsync(HttpRequestMessage request, CancellationToken ct)
    {
        // The id is put back as the template so the two sides are comparable.
        var path = request.RequestUri!.AbsolutePath.Replace("PID", "{id}");
        Seen.Add($"{request.Method.Method} {path}");
        var body = JsonSerializer.Serialize(new
        {
            data = new { },
            meta = new { pagination = new { has_more = false } },
        });
        return Task.FromResult(new HttpResponseMessage(HttpStatusCode.OK)
        {
            Content = new StringContent(body, Encoding.UTF8, "application/json"),
        });
    }
}

/// <summary>
/// Every route the merchant API exposes is called by this client, and no others.
///
/// The contract is generated in the backend repository from its swaggo spec and copied to
/// contract/merchant-v1.json here. Five clients can agree with each other and still be wrong;
/// what they have to agree with is the backend. A route the API gains that this client never
/// calls fails here, rather than surfacing as a merchant who cannot reach half the surface.
/// </summary>
public class ContractTests
{
    private sealed record Contract(string[] routes, string[] error_codes);

    private static Contract Load()
    {
        // Walk up from the test binary to the repository, whose layout is <root>/dotnet/...
        var dir = new DirectoryInfo(AppContext.BaseDirectory);
        while (dir is not null && !File.Exists(Path.Combine(dir.FullName, "contract", "merchant-v1.json")))
        {
            dir = dir.Parent;
        }
        Assert.NotNull(dir);
        var json = File.ReadAllText(Path.Combine(dir!.FullName, "contract", "merchant-v1.json"));
        var contract = JsonSerializer.Deserialize<Contract>(json);
        Assert.NotNull(contract);
        Assert.NotEmpty(contract!.routes);
        return contract;
    }

    [Fact]
    public async Task CallsEveryContractRouteAndNoOthers()
    {
        var handler = new RecordingHandler();
        var client = new ShadPayClient("https://api.test", "tok", new HttpClient(handler));

        await client.CreatePaymentAsync("ref", 1, "https://m/cb");
        await client.GetPaymentAsync("PID");
        await client.VerifyAsync("PID");
        await client.ReverseAsync("PID");
        await client.RefundAsync("PID", "R1", 1);
        await client.ListRefundsAsync("PID");
        await client.ListPaymentsAsync();
        await client.ListSettlementsAsync();
        await client.ListLedgerAsync();
        await client.BalanceAsync();

        var seen = handler.Seen.Distinct().OrderBy(r => r, StringComparer.Ordinal).ToArray();
        var expected = Load().routes.OrderBy(r => r, StringComparer.Ordinal).ToArray();
        Assert.Equal(expected, seen);
    }

    [Fact]
    public void HasANameForEveryErrorCode()
    {
        // By constant, not by literal: a code the contract gains that this library has not
        // defined cannot be listed here without defining it.
        var known = new HashSet<string>
        {
            ErrorCodes.Validation,
            ErrorCodes.Unauthenticated,
            ErrorCodes.IpNotAllowed,
            ErrorCodes.Forbidden,
            ErrorCodes.NotFound,
            ErrorCodes.InvalidState,
            ErrorCodes.DuplicateRef,
            ErrorCodes.PaymentNotPayable,
            ErrorCodes.PaymentNotRefundable,
            ErrorCodes.RefundExceedsRefundable,
            ErrorCodes.ReverseNotSupported,
            ErrorCodes.RateLimited,
            ErrorCodes.PspError,
            ErrorCodes.Internal,
        };
        var missing = Load().error_codes.Where(c => !known.Contains(c)).ToArray();
        Assert.Empty(missing);
    }
}
