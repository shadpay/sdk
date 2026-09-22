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
    public async Task Refund_SendsTheReferenceAndParsesTheRefund()
    {
        var (client, handler) = Make(HttpStatusCode.Created, new
        {
            data = new { id = "r1", payment_id = "p1", merchant_refund_ref = "RFD-1", amount_rial = 500000, status = "SUCCEEDED", created_at = "x" },
        });

        var r = await client.RefundAsync("p1", "RFD-1", 500000);
        Assert.Equal("SUCCEEDED", r.Status);
        Assert.Equal(HttpMethod.Post, handler.LastRequest!.Method);
        Assert.EndsWith("/v1/payments/p1/refunds", handler.LastRequest.RequestUri!.AbsolutePath);
        using var sent = System.Text.Json.JsonDocument.Parse(handler.LastBody!);
        Assert.Equal("RFD-1", sent.RootElement.GetProperty("merchant_refund_ref").GetString());
        Assert.Equal(500000, sent.RootElement.GetProperty("amount_rial").GetInt64());
    }

    [Fact]
    public async Task Refund_MapsRefundExceedsRefundable()
    {
        var (client, _) = Make(HttpStatusCode.Conflict, new { error = new { code = "REFUND_EXCEEDS_REFUNDABLE", message = "too much" } });

        var ex = await Assert.ThrowsAsync<ApiException>(() => client.RefundAsync("p1", "R", 1));
        Assert.Equal(ErrorCodes.RefundExceedsRefundable, ex.Code);
        Assert.Equal(409, ex.Status);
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

    // Retrying is safe on every operation this client exposes, so the client does it rather than
    // leaving every integrator to write the loop against a contract they have to infer.
    [Fact]
    public async Task TransientFailureIsRetriedAndAConflictIsNot()
    {
        var calls = 0;
        var handler = new ScriptedHandler(_ =>
        {
            calls++;
            return calls < 3
                ? new HttpResponseMessage(HttpStatusCode.ServiceUnavailable)
                {
                    Content = new StringContent("{\"error\":{\"code\":\"INTERNAL_ERROR\",\"message\":\"later\"}}"),
                }
                : new HttpResponseMessage(HttpStatusCode.OK)
                {
                    Content = new StringContent("{\"data\":{\"id\":\"p1\",\"state\":\"VERIFIED\"}}"),
                };
        });

        var client = new ShadPayClient("https://x", "t", new HttpClient(handler)) { Retries = 3 };
        var payment = await client.VerifyAsync("p1");

        Assert.Equal("VERIFIED", payment.State);
        Assert.Equal(3, calls);

        calls = 0;
        var conflicting = new ScriptedHandler(_ =>
        {
            calls++;
            return new HttpResponseMessage(HttpStatusCode.Conflict)
            {
                Content = new StringContent("{\"error\":{\"code\":\"INVALID_STATE\",\"message\":\"no\"}}"),
            };
        });
        var strict = new ShadPayClient("https://x", "t", new HttpClient(conflicting)) { Retries = 3 };

        await Assert.ThrowsAsync<ApiException>(() => strict.VerifyAsync("p1"));
        Assert.Equal(1, calls);
    }

    // ScriptedHandler answers each request from a function, so a test can vary the response per
    // call — which is the whole point when what is under test is what happens on the second one.
    private sealed class ScriptedHandler : HttpMessageHandler
    {
        private readonly Func<HttpRequestMessage, HttpResponseMessage> _respond;

        public ScriptedHandler(Func<HttpRequestMessage, HttpResponseMessage> respond) => _respond = respond;

        protected override Task<HttpResponseMessage> SendAsync(HttpRequestMessage request, CancellationToken ct)
            => Task.FromResult(_respond(request));
    }
}
