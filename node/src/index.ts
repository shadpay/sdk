// ShadPay Node/TypeScript SDK — a thin client over the merchant API (/v1). All amounts are
// integer Rial; convert to Toman for display in your own code.

/** Stable error codes returned by the API (see docs/api-design.md). */
export type ErrorCode =
  | "VALIDATION_ERROR"
  | "UNAUTHENTICATED"
  | "IP_NOT_ALLOWED"
  | "FORBIDDEN"
  | "NOT_FOUND"
  | "INVALID_STATE"
  | "DUPLICATE_REF"
  | "PAYMENT_NOT_PAYABLE"
  // Nothing on this payment can be refunded through ShadPay: it is not verified, or no Shad
  // wallet paid any of it. A card's share is refunded at the PSP.
  | "PAYMENT_NOT_REFUNDABLE"
  // The refund asks for more than the payer's wallets paid and have not already been given back.
  | "REFUND_EXCEEDS_REFUNDABLE"
  // The payment's PSP has no reverse before verify. ShadPay hides which PSP carried a
  // payment, so a merchant cannot predict this — which is why it must be reachable here.
  | "REVERSE_NOT_SUPPORTED"
  | "RATE_LIMITED"
  | "PSP_ERROR"
  | "INTERNAL_ERROR"
  // Open on purpose: the server may add a code before this client does, and a consumer with an
  // exhaustive switch should not stop compiling when it does.
  | (string & {});

/** Sent as the User-Agent so a deployment can tell which client versions are in the field. */
export const VERSION = "0.1.0";
const USER_AGENT = `shadpay-node/${VERSION}`;

export type PaymentState =
  | "CREATED"
  | "PAID_UNVERIFIED"
  | "VERIFIED"
  | "REVERSED"
  | "EXPIRED"
  | "FAILED";

export interface FieldError {
  field: string;
  message: string;
}

/** A non-2xx response mapped to the standard error envelope. */
export class ApiError extends Error {
  constructor(
    public code: ErrorCode | string,
    message: string,
    public status: number,
    public details?: FieldError[],
    /** What the server asked for on a 429, in milliseconds. Zero when it sent nothing. */
    public retryAfterMs = 0,
  ) {
    super(message);
    this.name = "ApiError";
  }
}

const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms));

/**
 * Only 429, 502, 503, 504 and transport failures are retried. Every other 4xx means the same
 * thing however many times it is sent, and retrying it wastes the caller's time and ours.
 */
function isRetryable(err: unknown): boolean {
  if (!(err instanceof ApiError)) {
    // A transport failure: the request may not have arrived at all. Every operation this client
    // exposes is idempotent, which is what makes re-sending safe.
    return true;
  }
  return [429, 502, 503, 504].includes(err.status);
}

/** Reads the server's Retry-After header, in the seconds form the API sends. */
function retryAfterMs(res: Response): number {
  const secs = Number.parseInt(res.headers.get("Retry-After") ?? "", 10);
  return Number.isFinite(secs) && secs > 0 ? secs * 1000 : 0;
}

/** 250ms, 500ms, 1s… with jitter, or whatever Retry-After asked for. */
function backoffMs(attempt: number, err: unknown): number {
  if (err instanceof ApiError && err.retryAfterMs > 0) return err.retryAfterMs;
  const base = Math.min(250 * 2 ** attempt, 4000);
  return base + Math.floor(Math.random() * (base / 2 + 1));
}

export interface Payment {
  id: string;
  merchant_ref: string;
  amount_rial: number;
  state: PaymentState;
  settled_amount_rial?: number;
  created_at: string;
}

export interface CreateResult extends Payment {
  redirect_url: string;
}

/**
 * Money returned to the Shad wallets that paid for a payment. `PENDING` while it is on its way
 * back, `SUCCEEDED` once every wallet has it; a pending refund completes on its own, so read it
 * again rather than refunding again.
 */
export interface Refund {
  id: string;
  payment_id: string;
  merchant_refund_ref: string;
  amount_rial: number;
  status: "PENDING" | "SUCCEEDED" | "FAILED";
  reason?: string;
  created_at: string;
  completed_at?: string;
}

/** `merchantRefundRef` is the idempotency key: repeating it returns the existing refund. */
export interface RefundInput {
  merchantRefundRef: string;
  amountRial: number;
  reason?: string;
}

/** One signed line in the merchant's ledger. Amounts are integer Rial: a capture is positive, a
 * fee and a reversal are negative, and a fee given back with a refund is positive. */
export interface LedgerEntry {
  id: string;
  payment_id?: string;
  entry_type: string;
  amount_rial: number;
  settlement_id?: string;
  created_at: string;
}

export interface Balance {
  settleable_rial: number;
  settled_rial: number;
  updated_at?: string;
}

export interface Settlement {
  id: string;
  period_start: string;
  period_end: string;
  gross_rial: number;
  fee_rial: number;
  net_rial: number;
  status: "pending" | "settled" | "failed";
  reference?: string;
  settled_at?: string;
  created_at: string;
}

export interface Page<T> {
  items: T[];
  nextCursor?: string;
  hasMore: boolean;
}

export interface CreateInput {
  merchantRef: string;
  amountRial: number;
  callbackURL: string;
  /**
   * The paying user's Shad identifier, when you know it. Optional. It puts the payment into the
   * user's wallet history however they pay, and gives a card payment their wallet to fall back on.
   */
  shadIdentifier?: string;
}

export interface ClientOptions {
  /** Per-request timeout in milliseconds (default 30000). */
  timeoutMs?: number;
  /**
   * Extra attempts a transient failure gets (default 2). Zero disables retrying.
   *
   * Retrying is safe on every operation this client exposes, and that is a property of the API
   * rather than a hope: create is idempotent on merchant_ref, verify and reverse are idempotent
   * by state machine and row lock, and reads are reads.
   */
  retries?: number;
  /** Custom fetch implementation (defaults to global fetch). */
  fetch?: typeof fetch;
}

interface Envelope<T> {
  data?: T;
  meta?: { pagination?: { next_cursor?: string; has_more?: boolean; limit?: number } };
  error?: { code: string; message: string; details?: FieldError[] };
}

/** Client for one ShadPay environment authenticated with one merchant token. */
export class ShadPayClient {
  private readonly baseURL: string;
  private readonly token: string;
  private readonly timeoutMs: number;
  private readonly retries: number;
  private readonly fetchImpl: typeof fetch;

  constructor(baseURL: string, token: string, opts: ClientOptions = {}) {
    this.baseURL = baseURL.replace(/\/+$/, "");
    this.token = token;
    this.timeoutMs = opts.timeoutMs ?? 30000;
    this.retries = opts.retries ?? 2;
    this.fetchImpl = opts.fetch ?? fetch;
  }

  /** Create a payment (idempotent on merchantRef) and get the payer redirect URL. */
  createPayment(input: CreateInput): Promise<CreateResult> {
    return this.request<CreateResult>("POST", "/v1/payments", {
      merchant_ref: input.merchantRef,
      amount_rial: input.amountRial,
      callback_url: input.callbackURL,
      ...(input.shadIdentifier ? { shad_identifier: input.shadIdentifier } : {}),
    });
  }

  getPayment(id: string): Promise<Payment> {
    return this.request<Payment>("GET", `/v1/payments/${encodeURIComponent(id)}`);
  }

  /** Confirm a paid payment against the PSP and capture it. Idempotent. */
  verify(id: string): Promise<Payment> {
    return this.request<Payment>("POST", `/v1/payments/${encodeURIComponent(id)}/verify`);
  }

  /** Return the money to the payer before settlement. Idempotent. */
  reverse(id: string): Promise<Payment> {
    return this.request<Payment>("POST", `/v1/payments/${encodeURIComponent(id)}/reverse`);
  }

  /**
   * Return part or all of what the payer's Shad wallets paid for a verified payment, each wallet
   * its own share. A card's share is not refunded here; it is returned at the PSP. Idempotent on
   * `merchantRefundRef`.
   */
  refund(paymentId: string, input: RefundInput): Promise<Refund> {
    const body: Record<string, unknown> = {
      merchant_refund_ref: input.merchantRefundRef,
      amount_rial: input.amountRial,
    };
    if (input.reason) body.reason = input.reason;
    return this.request<Refund>("POST", `/v1/payments/${encodeURIComponent(paymentId)}/refunds`, body);
  }

  /** A payment's refunds, oldest first. */
  async listRefunds(paymentId: string): Promise<Refund[]> {
    const page = await this.list<Refund>(`/v1/payments/${encodeURIComponent(paymentId)}/refunds`);
    return page.items;
  }

  listPayments(cursor?: string, limit?: number): Promise<Page<Payment>> {
    return this.list<Payment>("/v1/payments", cursor, limit);
  }

  /**
   * A page of the merchant's ledger entries, newest first. This is the statement behind the
   * balance: what each figure is made of.
   */
  listLedger(cursor?: string, limit?: number): Promise<Page<LedgerEntry>> {
    return this.list<LedgerEntry>("/v1/ledger", cursor, limit);
  }

  listSettlements(cursor?: string, limit?: number): Promise<Page<Settlement>> {
    return this.list<Settlement>("/v1/settlements", cursor, limit);
  }

  balance(): Promise<Balance> {
    return this.request<Balance>("GET", "/v1/balance");
  }

  private async list<T>(path: string, cursor?: string, limit?: number): Promise<Page<T>> {
    const qs = new URLSearchParams();
    if (cursor) qs.set("cursor", cursor);
    if (limit && limit > 0) qs.set("limit", String(limit));
    const q = qs.toString();
    const env = await this.raw<T[]>("GET", q ? `${path}?${q}` : path);
    return {
      items: env.data ?? [],
      nextCursor: env.meta?.pagination?.next_cursor,
      hasMore: env.meta?.pagination?.has_more ?? false,
    };
  }

  private async request<T>(method: string, path: string, body?: unknown): Promise<T> {
    const env = await this.raw<T>(method, path, body);
    return env.data as T;
  }

  private async raw<T>(method: string, path: string, body?: unknown): Promise<Envelope<T>> {
    for (let attempt = 0; ; attempt++) {
      try {
        return await this.attempt<T>(method, path, body);
      } catch (err) {
        if (attempt >= this.retries || !isRetryable(err)) throw err;
        // Jittered exponential backoff, honouring Retry-After when the server sent one. A
        // fixed-delay loop from every integrator at once is how a struggling service is kept
        // struggling.
        await sleep(backoffMs(attempt, err));
      }
    }
  }

  private async attempt<T>(method: string, path: string, body?: unknown): Promise<Envelope<T>> {
    const controller = new AbortController();
    const timer = setTimeout(() => controller.abort(), this.timeoutMs);
    let res: Response;
    try {
      res = await this.fetchImpl(`${this.baseURL}${path}`, {
        method,
        headers: {
          "X-Token": this.token,
          Accept: "application/json",
          // Without this every SDK request is indistinguishable from curl server-side, so
          // nobody can tell which clients merchants run, warn a version with a known bug, or
          // plan a deprecation.
          "User-Agent": USER_AGENT,
          ...(body !== undefined ? { "Content-Type": "application/json" } : {}),
        },
        body: body !== undefined ? JSON.stringify(body) : undefined,
        signal: controller.signal,
      });
    } finally {
      clearTimeout(timer);
    }

    const text = await res.text();
    let env: Envelope<T> = {};
    if (text) {
      try {
        env = JSON.parse(text) as Envelope<T>;
      } catch {
        if (res.ok) throw new ApiError("INTERNAL_ERROR", "invalid JSON response", res.status);
      }
    }
    if (!res.ok || env.error) {
      const e = env.error ?? { code: "INTERNAL_ERROR", message: "request failed" };
      throw new ApiError(e.code, e.message, res.status, e.details, retryAfterMs(res));
    }
    return env;
  }
}
