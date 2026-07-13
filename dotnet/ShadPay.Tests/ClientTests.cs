using System.Net;
using System.Text;
using System.Text.Json;
using ShadPay;
using Xunit;

namespace ShadPay.Tests;

// StubHandler returns a fixed status + body and captures the last request for assertions.
internal sealed class StubHandler : HttpMessageHandler
{
    private readonly HttpStatusCode _status;
    private readonly string _body;
    public HttpRequestMessage? LastRequest { get; private set; }
    public string? LastBody { get; private set; }

    public StubHandler(HttpStatusCode status, object body)
    {
        _status = status;
        _body = JsonSerializer.Serialize(body);
    }

    protected override async Task<HttpResponseMessage> SendAsync(HttpRequestMessage request, CancellationToken ct)
    {
        LastRequest = request;
        LastBody = request.Content is null ? null : await request.Content.ReadAsStringAsync(ct);
        return new HttpResponseMessage(_status) { Content = new StringContent(_body, Encoding.UTF8, "application/json") };
    }
}

public class ClientTests
{
    private static (ShadPayClient client, StubHandler handler) Make(HttpStatusCode status, object body)
    {
        var handler = new StubHandler(status, body);
        var client = new ShadPayClient("https://api.test", "tok-123", new HttpClient(handler));
        return (client, handler);
    }

    [Fact]
    public async Task CreatePayment_SendsTokenAndParsesRedirect()
    {
        var (client, handler) = Make(HttpStatusCode.Created, new
        {
            data = new
            {
                id = "p1",
                merchant_ref = "ref-1",
                amount_rial = 50000,
                state = "CREATED",
                created_at = "2026-01-01T00:00:00Z",
                redirect_url = "https://psp/pay/abc",
            },
        });

        var res = await client.CreatePaymentAsync("ref-1", 50000, "https://m/cb");

        Assert.Equal("p1", res.Id);
        Assert.Equal("https://psp/pay/abc", res.RedirectUrl);
        Assert.Equal("tok-123", handler.LastRequest!.Headers.GetValues("X-Token").Single());
        Assert.Contains("\"amount_rial\":50000", handler.LastBody);
    }

    [Fact]
    public async Task Verify_ReturnsPayment()
    {
        var (client, _) = Make(HttpStatusCode.OK, new
        {
            data = new { id = "p1", merchant_ref = "r", amount_rial = 50000, state = "VERIFIED", settled_amount_rial = 50000, created_at = "x" },
        });

        var p = await client.VerifyAsync("p1");
        Assert.Equal("VERIFIED", p.State);
        Assert.Equal(50000, p.SettledAmountRial);
    }

    [Fact]
    public async Task ListPayments_Paginates()
    {
        var (client, handler) = Make(HttpStatusCode.OK, new
        {
            data = new[] { new { id = "p1" }, new { id = "p2" } },
            meta = new { pagination = new { next_cursor = "cur2", has_more = true, limit = 2 } },
        });

        var page = await client.ListPaymentsAsync(limit: 2);
        Assert.Equal(2, page.Items.Count);
        Assert.Equal("cur2", page.NextCursor);
        Assert.True(page.HasMore);
        Assert.Contains("limit=2", handler.LastRequest!.RequestUri!.Query);
    }

    [Fact]
    public async Task Error_MapsToApiException()
    {
        var (client, _) = Make(HttpStatusCode.UnprocessableEntity, new
        {
            error = new { code = "PAYMENT_NOT_PAYABLE", message = "payment is not payable" },
        });

        var ex = await Assert.ThrowsAsync<ApiException>(() => client.VerifyAsync("p1"));
        Assert.Equal("PAYMENT_NOT_PAYABLE", ex.Code);
        Assert.Equal(422, ex.Status);
    }
}
