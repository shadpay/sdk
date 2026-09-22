import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";

import { describe, expect, it } from "vitest";

import { ShadPayClient } from "../src/index.js";

// The contract this client is written against, generated in the backend repository from its
// swaggo spec and copied to contract/merchant-v1.json here.
//
// Five clients can agree with each other and still be wrong. What this asserts is the one thing
// that matters: what this client puts on the wire is exactly what the merchant API exposes, and
// every code the envelope can carry has a name here. A route the API gains and this client never
// calls fails the build, rather than surfacing as a merchant who cannot reach half the surface.
const contract = JSON.parse(
  readFileSync(fileURLToPath(new URL("../../contract/merchant-v1.json", import.meta.url)), "utf8"),
) as { routes: string[]; error_codes: string[] };

// The union is a type, so it cannot be read at runtime. Listing it here is what makes a code the
// contract gains but this client does not declare fail: the annotation stops compiling.
const KNOWN_CODES: Record<string, true> = {
  VALIDATION_ERROR: true,
  UNAUTHENTICATED: true,
  IP_NOT_ALLOWED: true,
  FORBIDDEN: true,
  NOT_FOUND: true,
  INVALID_STATE: true,
  DUPLICATE_REF: true,
  PAYMENT_NOT_PAYABLE: true,
  PAYMENT_NOT_REFUNDABLE: true,
  REFUND_EXCEEDS_REFUNDABLE: true,
  REVERSE_NOT_SUPPORTED: true,
  RATE_LIMITED: true,
  PSP_ERROR: true,
  INTERNAL_ERROR: true,
};

// recorder answers everything with an empty envelope and remembers what was asked for.
function recorder() {
  const seen: string[] = [];
  const impl = (async (url: string | URL | Request, init?: RequestInit) => {
    const path = new URL(String(url)).pathname.replace("PID", "{id}");
    seen.push(`${init?.method ?? "GET"} ${path}`);
    return new Response(JSON.stringify({ data: {}, meta: { pagination: { has_more: false } } }), {
      status: 200,
    });
  }) as unknown as typeof fetch;
  return { impl, seen };
}

describe("the merchant API contract", () => {
  it("calls every route the API exposes, and no others", async () => {
    expect(contract.routes.length).toBeGreaterThan(0);
    const { impl, seen } = recorder();
    const c = new ShadPayClient("https://api.test", "tok", { fetch: impl });

    await c.createPayment({ merchantRef: "ref", amountRial: 1, callbackURL: "https://m/cb" });
    await c.getPayment("PID");
    await c.verify("PID");
    await c.reverse("PID");
    await c.refund("PID", { merchantRefundRef: "R1", amountRial: 1 });
    await c.listRefunds("PID");
    await c.listPayments();
    await c.listSettlements();
    await c.listLedger();
    await c.balance();

    expect([...new Set(seen)].sort()).toEqual([...contract.routes].sort());
  });

  it("has a name for every error code the API can return", () => {
    const missing = contract.error_codes.filter((code) => !KNOWN_CODES[code]);
    expect(missing, "codes the API can return that this client does not declare").toEqual([]);
  });
});
