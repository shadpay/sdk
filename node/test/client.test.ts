import { describe, expect, it } from "vitest";

import { ApiError, ShadPayClient } from "../src/index.js";

// stubFetch builds a fetch that returns a fixed status + JSON body and captures the request.
function stubFetch(status: number, body: unknown) {
  const calls: { url: string; init: RequestInit }[] = [];
  const impl = (async (url: string | URL | Request, init?: RequestInit) => {
    calls.push({ url: String(url), init: init ?? {} });
    return new Response(JSON.stringify(body), { status });
  }) as unknown as typeof fetch;
  return { impl, calls };
}

describe("ShadPayClient", () => {
  it("creates a payment with the token header and parses the redirect", async () => {
    const { impl, calls } = stubFetch(201, {
      data: {
        id: "p1",
        merchant_ref: "ref-1",
        amount_rial: 50000,
        state: "CREATED",
        created_at: "2026-01-01T00:00:00Z",
        redirect_url: "https://psp/pay/abc",
      },
    });
    const c = new ShadPayClient("https://api.test", "tok-123", { fetch: impl });
    const res = await c.createPayment({ merchantRef: "ref-1", amountRial: 50000, callbackURL: "https://m/cb" });

    expect(res.id).toBe("p1");
    expect(res.redirect_url).toBe("https://psp/pay/abc");
    const headers = calls[0].init.headers as Record<string, string>;
    expect(headers["X-Token"]).toBe("tok-123");
    expect(JSON.parse(calls[0].init.body as string)).toMatchObject({ merchant_ref: "ref-1", amount_rial: 50000 });
  });

  it("names the paying user only when given one", async () => {
    const { impl, calls } = stubFetch(201, { data: { id: "p1", redirect_url: "https://pay/p1" } });
    const c = new ShadPayClient("https://api.test", "t", { fetch: impl });
    await c.createPayment({ merchantRef: "r", amountRial: 1000, callbackURL: "https://m/cb", shadIdentifier: "09120000001" });
    await c.createPayment({ merchantRef: "r", amountRial: 1000, callbackURL: "https://m/cb" });

    expect(JSON.parse(calls[0].init.body as string).shad_identifier).toBe("09120000001");
    expect(JSON.parse(calls[1].init.body as string)).not.toHaveProperty("shad_identifier");
  });

  it("verifies and returns the payment", async () => {
    const { impl } = stubFetch(200, {
      data: { id: "p1", merchant_ref: "r", amount_rial: 50000, state: "VERIFIED", settled_amount_rial: 50000, created_at: "x" },
    });
    const p = await new ShadPayClient("https://api.test", "t", { fetch: impl }).verify("p1");
    expect(p.state).toBe("VERIFIED");
    expect(p.settled_amount_rial).toBe(50000);
  });

  it("paginates a list", async () => {
    const { impl, calls } = stubFetch(200, {
      data: [{ id: "p1" }, { id: "p2" }],
      meta: { pagination: { next_cursor: "cur2", has_more: true, limit: 2 } },
    });
    const page = await new ShadPayClient("https://api.test", "t", { fetch: impl }).listPayments(undefined, 2);
    expect(page.items).toHaveLength(2);
    expect(page.nextCursor).toBe("cur2");
    expect(page.hasMore).toBe(true);
    expect(calls[0].url).toContain("limit=2");
  });

  it("maps a non-2xx body to an ApiError", async () => {
    const { impl } = stubFetch(422, { error: { code: "PAYMENT_NOT_PAYABLE", message: "payment is not payable" } });
    await expect(new ShadPayClient("https://api.test", "t", { fetch: impl }).verify("p1")).rejects.toMatchObject({
      code: "PAYMENT_NOT_PAYABLE",
      status: 422,
    } satisfies Partial<ApiError>);
  });
});

it("retries a transient failure and gives up on a conflict", async () => {
  let calls = 0;
  const fetchImpl: typeof fetch = async () => {
    calls += 1;
    if (calls < 3) {
      return new Response(JSON.stringify({ error: { code: "INTERNAL_ERROR", message: "later" } }), {
        status: 503,
      });
    }
    return new Response(JSON.stringify({ data: { id: "p1", state: "VERIFIED" } }), { status: 200 });
  };

  const client = new ShadPayClient("https://x", "t", { fetch: fetchImpl, retries: 3 });
  const payment = await client.verify("p1");
  expect(payment.state).toBe("VERIFIED");
  expect(calls).toBe(3);

  // A 409 means the same thing however many times it is sent.
  calls = 0;
  const conflicting: typeof fetch = async () => {
    calls += 1;
    return new Response(JSON.stringify({ error: { code: "INVALID_STATE", message: "no" } }), {
      status: 409,
    });
  };
  const strict = new ShadPayClient("https://x", "t", { fetch: conflicting, retries: 3 });
  await expect(strict.verify("p1")).rejects.toThrow();
  expect(calls).toBe(1);
});

describe("refunds", () => {
  it("sends the reference and parses the refund", async () => {
    const { impl, calls } = stubFetch(201, {
      data: {
        id: "r1",
        payment_id: "p1",
        merchant_refund_ref: "RFD-1",
        amount_rial: 500000,
        status: "SUCCEEDED",
        created_at: "2026-01-01T00:00:00Z",
      },
    });
    const r = await new ShadPayClient("https://api.test", "t", { fetch: impl }).refund("p1", {
      merchantRefundRef: "RFD-1",
      amountRial: 500000,
    });
    expect(r.status).toBe("SUCCEEDED");
    expect(calls[0].init.method).toBe("POST");
    expect(calls[0].url).toContain("/v1/payments/p1/refunds");
    expect(JSON.parse(calls[0].init.body as string)).toEqual({ merchant_refund_ref: "RFD-1", amount_rial: 500000 });
  });

  it("maps a refund that is too large", async () => {
    const { impl } = stubFetch(409, { error: { code: "REFUND_EXCEEDS_REFUNDABLE", message: "too much" } });
    await expect(
      new ShadPayClient("https://api.test", "t", { fetch: impl }).refund("p1", { merchantRefundRef: "R", amountRial: 1 }),
    ).rejects.toMatchObject({ code: "REFUND_EXCEEDS_REFUNDABLE", status: 409 } satisfies Partial<ApiError>);
  });
});
