// Package shadpay is the Go client for the ShadPay merchant API (the /v1 surface). It is a thin,
// idiomatic wrapper over the standard response envelope and error codes. All amounts are integer
// Rial — never floats; convert to Toman for display in your own code.
package shadpay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// DefaultTimeout bounds each request when the caller does not set one.
const DefaultTimeout = 30 * time.Second

// Version is this client's version, sent as the User-Agent. Without it every SDK request is
// indistinguishable from curl server-side, so nobody can tell which clients merchants are
// running, warn a version with a known bug, or plan a deprecation.
const Version = "0.1.0"

const userAgent = "shadpay-go/" + Version

// Error codes returned by the API (see docs/api-design.md). Compare an *APIError's Code against
// these to branch on failure kinds.
const (
	CodeValidation        = "VALIDATION_ERROR"
	CodeUnauthenticated   = "UNAUTHENTICATED"
	CodeIPNotAllowed      = "IP_NOT_ALLOWED"
	CodeForbidden         = "FORBIDDEN"
	CodeNotFound          = "NOT_FOUND"
	CodeInvalidState      = "INVALID_STATE"
	CodeDuplicateRef      = "DUPLICATE_REF"
	CodePaymentNotPayable = "PAYMENT_NOT_PAYABLE"
	// CodePaymentNotRefundable: nothing on this payment can be refunded through ShadPay — it is
	// not verified, or no Shad wallet paid any of it. A card's share is refunded at the PSP.
	CodePaymentNotRefundable = "PAYMENT_NOT_REFUNDABLE"
	// CodeRefundExceedsRefundable: the refund asks for more than the payer's wallets paid and
	// have not already been given back.
	CodeRefundExceedsRefundable = "REFUND_EXCEEDS_REFUNDABLE"
	// CodeReverseNotSupported: the payment's PSP has no reverse before verify. ShadPay
	// deliberately hides which PSP carried a payment, so a merchant cannot predict this — which
	// is exactly why it has to be reachable from here.
	CodeReverseNotSupported = "REVERSE_NOT_SUPPORTED"
	CodeRateLimited         = "RATE_LIMITED"
	CodePSPError            = "PSP_ERROR"
	CodeInternal            = "INTERNAL_ERROR"
)

// FieldError is one field-level validation error.
type FieldError struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}

// APIError is a non-2xx response mapped to the standard error envelope.
type APIError struct {
	Status  int          // HTTP status code
	Code    string       // stable error code (see the Code* constants)
	Message string       // human-readable message
	Details []FieldError // field-level details for validation errors
	// RetryAfter is what the server asked for on a 429. Zero when it sent nothing.
	RetryAfter time.Duration
}

func (e *APIError) Error() string {
	return fmt.Sprintf("shadpay: %s (%s, http %d)", e.Message, e.Code, e.Status)
}

// Payment is a transaction in the merchant's own view. Amounts are integer Rial.
type Payment struct {
	ID                string `json:"id"`
	MerchantRef       string `json:"merchant_ref"`
	AmountRial        int64  `json:"amount_rial"`
	State             string `json:"state"`
	SettledAmountRial *int64 `json:"settled_amount_rial,omitempty"`
	CreatedAt         string `json:"created_at"`
}

// Refund is money returned to the Shad wallets that paid for a payment. Status is PENDING while
// it is on its way back and SUCCEEDED once every wallet has it; a PENDING refund completes on its
// own, so read it again rather than refunding again.
type Refund struct {
	ID                string  `json:"id"`
	PaymentID         string  `json:"payment_id"`
	MerchantRefundRef string  `json:"merchant_refund_ref"`
	AmountRial        int64   `json:"amount_rial"`
	Status            string  `json:"status"`
	Reason            string  `json:"reason,omitempty"`
	CreatedAt         string  `json:"created_at"`
	CompletedAt       *string `json:"completed_at,omitempty"`
}

// RefundInput is the payload for Refund. MerchantRefundRef is the idempotency key: repeating it
// returns the existing refund instead of refunding again.
type RefundInput struct {
	MerchantRefundRef string
	AmountRial        int64
	Reason            string
}

// CreateResult is a created (or idempotently-returned existing) payment plus the payer redirect.
type CreateResult struct {
	Payment
	RedirectURL string `json:"redirect_url"`
}

// Balance is the merchant's settleable and settled balances (integer Rial).
type Balance struct {
	SettleableRial int64  `json:"settleable_rial"`
	SettledRial    int64  `json:"settled_rial"`
	UpdatedAt      string `json:"updated_at,omitempty"`
}

// Settlement is one settlement record and its status.
type Settlement struct {
	ID          string  `json:"id"`
	PeriodStart string  `json:"period_start"`
	PeriodEnd   string  `json:"period_end"`
	GrossRial   int64   `json:"gross_rial"`
	FeeRial     int64   `json:"fee_rial"`
	NetRial     int64   `json:"net_rial"`
	Status      string  `json:"status"`
	Reference   string  `json:"reference,omitempty"`
	SettledAt   *string `json:"settled_at,omitempty"`
	CreatedAt   string  `json:"created_at"`
}

// Page is a keyset-paginated slice. Pass NextCursor to the next call while HasMore is true.
type Page[T any] struct {
	Items      []T
	NextCursor string
	HasMore    bool
}

// CreateInput is the payload for CreatePayment. MerchantRef is the client-side idempotency key:
// repeating it returns the existing payment instead of charging again.
type CreateInput struct {
	MerchantRef string
	AmountRial  int64
	CallbackURL string
	// ShadIdentifier is the paying user's Shad identifier, when you know it. Optional. It puts the
	// payment into the user's wallet history however they pay, and gives a card payment their
	// wallet to fall back on.
	ShadIdentifier string
}

// Client talks to one ShadPay environment with one merchant token.
type Client struct {
	baseURL string
	token   string
	http    *http.Client
	retries int
}

// DefaultRetries is how many extra attempts a transient failure gets.
//
// Retrying is safe on every operation this client exposes, and that is a property of the API
// rather than a hope: create is idempotent on merchant_ref, verify and reverse are idempotent by
// state machine and row lock, and reads are reads. Without this every integrator writes the loop
// themselves against a contract they have to infer, and the first thing a naive one does is
// hammer verify with no backoff.
const DefaultRetries = 2

// Option configures a Client.
type Option func(*Client)

// WithHTTPClient sets a custom http.Client (e.g. to tune transport or timeout).
func WithHTTPClient(h *http.Client) Option { return func(c *Client) { c.http = h } }

// WithTimeout sets the per-request timeout (ignored if WithHTTPClient is also used).
func WithTimeout(d time.Duration) Option {
	return func(c *Client) { c.http = &http.Client{Timeout: d} }
}

// WithRetries sets how many extra attempts a transient failure gets. Zero disables retrying.
func WithRetries(n int) Option {
	return func(c *Client) {
		if n >= 0 {
			c.retries = n
		}
	}
}

// New builds a client. baseURL is the API root (e.g. "https://api.shadpay.ir"); token is the
// merchant's static API token (sent as X-Token). The merchant's server must also be on the
// IP allowlist — enforced server-side.
func New(baseURL, token string, opts ...Option) *Client {
	c := &Client{
		baseURL: strings.TrimRight(baseURL, "/"),
		token:   token,
		http:    &http.Client{Timeout: DefaultTimeout},
		retries: DefaultRetries,
	}
	for _, o := range opts {
		o(c)
	}
	return c
}

// CreatePayment creates a payment and returns the payer redirect URL. It is idempotent on
// MerchantRef.
func (c *Client) CreatePayment(ctx context.Context, in CreateInput) (*CreateResult, error) {
	body := map[string]any{
		"merchant_ref": in.MerchantRef,
		"amount_rial":  in.AmountRial,
		"callback_url": in.CallbackURL,
	}
	if in.ShadIdentifier != "" {
		body["shad_identifier"] = in.ShadIdentifier
	}
	var out CreateResult
	if err := c.do(ctx, http.MethodPost, "/v1/payments", body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetPayment fetches a payment by id.
func (c *Client) GetPayment(ctx context.Context, id string) (*Payment, error) {
	var out Payment
	if err := c.do(ctx, http.MethodGet, "/v1/payments/"+url.PathEscape(id), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Verify confirms a paid payment against the PSP and captures it. It is idempotent: a
// already-verified payment returns its stored result.
func (c *Client) Verify(ctx context.Context, id string) (*Payment, error) {
	return c.mutate(ctx, id, "verify")
}

// Reverse returns the money to the payer before settlement. It is idempotent.
func (c *Client) Reverse(ctx context.Context, id string) (*Payment, error) {
	return c.mutate(ctx, id, "reverse")
}

// Refund returns part or all of what the payer's Shad wallets paid for a verified payment, each
// wallet its own share. A card's share is not refunded here; it is returned at the PSP. It is
// idempotent on MerchantRefundRef.
func (c *Client) Refund(ctx context.Context, paymentID string, in RefundInput) (*Refund, error) {
	body := map[string]any{
		"merchant_refund_ref": in.MerchantRefundRef,
		"amount_rial":         in.AmountRial,
	}
	if in.Reason != "" {
		body["reason"] = in.Reason
	}
	var out Refund
	if err := c.do(ctx, http.MethodPost, "/v1/payments/"+url.PathEscape(paymentID)+"/refunds", body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListRefunds returns a payment's refunds, oldest first.
func (c *Client) ListRefunds(ctx context.Context, paymentID string) ([]Refund, error) {
	page, err := listPage[Refund](ctx, c, "/v1/payments/"+url.PathEscape(paymentID)+"/refunds", "", 0)
	if err != nil {
		return nil, err
	}
	return page.Items, nil
}

func (c *Client) mutate(ctx context.Context, id, action string) (*Payment, error) {
	var out Payment
	path := "/v1/payments/" + url.PathEscape(id) + "/" + action
	if err := c.do(ctx, http.MethodPost, path, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListPayments returns a page of the merchant's payments, newest first. cursor is empty for the
// first page; limit 0 uses the server default.
func (c *Client) ListPayments(ctx context.Context, cursor string, limit int) (*Page[Payment], error) {
	return listPage[Payment](ctx, c, "/v1/payments", cursor, limit)
}

// ListSettlements returns a page of the merchant's settlements.
func (c *Client) ListSettlements(ctx context.Context, cursor string, limit int) (*Page[Settlement], error) {
	return listPage[Settlement](ctx, c, "/v1/settlements", cursor, limit)
}

// LedgerEntry is one signed line in the merchant's ledger. Amounts are integer Rial: a capture
// is positive, a fee and a reversal are negative, and a fee given back with a refund is positive.
type LedgerEntry struct {
	ID           string `json:"id"`
	PaymentID    string `json:"payment_id,omitempty"`
	EntryType    string `json:"entry_type"`
	AmountRial   int64  `json:"amount_rial"`
	SettlementID string `json:"settlement_id,omitempty"`
	CreatedAt    string `json:"created_at"`
}

// ListLedger returns a page of the merchant's ledger entries, newest first. It is the statement
// behind the balance: what each figure is made of.
func (c *Client) ListLedger(ctx context.Context, cursor string, limit int) (*Page[LedgerEntry], error) {
	return listPage[LedgerEntry](ctx, c, "/v1/ledger", cursor, limit)
}

// Balance returns the merchant's current balances.
func (c *Client) Balance(ctx context.Context) (*Balance, error) {
	var out Balance
	if err := c.do(ctx, http.MethodGet, "/v1/balance", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// envelope shapes for decoding.
type dataEnvelope struct {
	Data  json.RawMessage `json:"data"`
	Meta  *meta           `json:"meta"`
	Error *apiErrorBody   `json:"error"`
}

type meta struct {
	Pagination *pagination `json:"pagination"`
}

type pagination struct {
	NextCursor string `json:"next_cursor"`
	HasMore    bool   `json:"has_more"`
	Limit      int    `json:"limit"`
}

type apiErrorBody struct {
	Code    string       `json:"code"`
	Message string       `json:"message"`
	Details []FieldError `json:"details"`
}

func listPage[T any](ctx context.Context, c *Client, path, cursor string, limit int) (*Page[T], error) {
	q := url.Values{}
	if cursor != "" {
		q.Set("cursor", cursor)
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	if e := q.Encode(); e != "" {
		path += "?" + e
	}
	env, err := c.raw(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	page := &Page[T]{}
	if len(env.Data) > 0 {
		if err := json.Unmarshal(env.Data, &page.Items); err != nil {
			return nil, err
		}
	}
	if env.Meta != nil && env.Meta.Pagination != nil {
		page.NextCursor = env.Meta.Pagination.NextCursor
		page.HasMore = env.Meta.Pagination.HasMore
	}
	return page, nil
}

// do performs a request and unmarshals the single-resource "data" into out.
func (c *Client) do(ctx context.Context, method, path string, body any, out any) error {
	env, err := c.raw(ctx, method, path, body)
	if err != nil {
		return err
	}
	if out == nil || len(env.Data) == 0 {
		return nil
	}
	return json.Unmarshal(env.Data, out)
}

// raw performs a request and returns the decoded envelope, mapping a non-2xx / error body to an
// *APIError.
func (c *Client) raw(ctx context.Context, method, path string, body any) (*dataEnvelope, error) {
	var (
		env *dataEnvelope
		err error
	)
	for attempt := 0; ; attempt++ {
		env, err = c.attempt(ctx, method, path, body)
		if attempt >= c.retries || !retryable(err) {
			return env, err
		}
		// Jittered exponential backoff, honouring Retry-After when the server sent one. A
		// fixed-delay loop from every integrator at once is how a struggling service is kept
		// struggling.
		select {
		case <-ctx.Done():
			return env, err
		case <-time.After(backoff(attempt, err)):
		}
	}
}

// retryable reports whether an error is worth another attempt.
//
// Only 429, 502, 503, 504 and transport failures. Every other 4xx means the same thing however
// many times it is sent, and retrying it wastes the caller's time and ours.
func retryable(err error) bool {
	if err == nil {
		return false
	}
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		// A transport failure: the request may not have reached us at all. Every operation this
		// client exposes is idempotent, which is what makes re-sending safe.
		return true
	}
	switch apiErr.Status {
	case http.StatusTooManyRequests, http.StatusBadGateway,
		http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}

// backoff is 250ms, 500ms, 1s… with jitter, or whatever Retry-After asked for.
func backoff(attempt int, err error) time.Duration {
	var apiErr *APIError
	if errors.As(err, &apiErr) && apiErr.RetryAfter > 0 {
		return apiErr.RetryAfter
	}
	base := 250 * time.Millisecond << uint(attempt)
	if base > 4*time.Second {
		base = 4 * time.Second
	}
	return base + time.Duration(rand.Int64N(int64(base/2)+1))
}

func (c *Client) attempt(ctx context.Context, method, path string, body any) (*dataEnvelope, error) {
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, reader)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Token", c.token)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", userAgent)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}

	var env dataEnvelope
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &env); err != nil {
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				return nil, fmt.Errorf("shadpay: decode response: %w", err)
			}
			// Non-2xx with an unparseable body: still surface a typed error.
			return nil, &APIError{
				Status: resp.StatusCode, Code: CodeInternal,
				Message:    strings.TrimSpace(string(raw)),
				RetryAfter: retryAfter(resp),
			}
		}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || env.Error != nil {
		e := &APIError{
			Status: resp.StatusCode, Code: CodeInternal, Message: "request failed",
			RetryAfter: retryAfter(resp),
		}
		if env.Error != nil {
			e.Code, e.Message, e.Details = env.Error.Code, env.Error.Message, env.Error.Details
		}
		return nil, e
	}
	return &env, nil
}

// retryAfter reads the server's Retry-After header, in the seconds form the API sends.
func retryAfter(resp *http.Response) time.Duration {
	secs, err := strconv.Atoi(strings.TrimSpace(resp.Header.Get("Retry-After")))
	if err != nil || secs <= 0 {
		return 0
	}
	return time.Duration(secs) * time.Second
}

// AsAPIError returns the *APIError in err's chain, if any.
func AsAPIError(err error) (*APIError, bool) {
	var e *APIError
	if errors.As(err, &e) {
		return e, true
	}
	return nil, false
}
