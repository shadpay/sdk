package shadpay

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestCreatePayment_SendsTokenAndParsesRedirect(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Token") != "tok-123" {
			t.Errorf("missing/wrong X-Token: %q", r.Header.Get("X-Token"))
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["merchant_ref"] != "ref-1" || body["amount_rial"].(float64) != 50000 {
			t.Errorf("unexpected body: %v", body)
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"data":{"id":"p1","merchant_ref":"ref-1","amount_rial":50000,"state":"CREATED","created_at":"2026-01-01T00:00:00Z","redirect_url":"https://psp/pay/abc"}}`))
	}))
	defer srv.Close()

	c := New(srv.URL, "tok-123")
	res, err := c.CreatePayment(context.Background(), CreateInput{MerchantRef: "ref-1", AmountRial: 50000, CallbackURL: "https://m/cb"})
	if err != nil {
		t.Fatalf("CreatePayment: %v", err)
	}
	if res.ID != "p1" || res.RedirectURL != "https://psp/pay/abc" || res.AmountRial != 50000 {
		t.Fatalf("unexpected result: %+v", res)
	}
}

func TestVerify_ParsesPayment(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"data":{"id":"p1","merchant_ref":"ref-1","amount_rial":50000,"state":"VERIFIED","settled_amount_rial":50000,"created_at":"2026-01-01T00:00:00Z"}}`))
	}))
	defer srv.Close()

	p, err := New(srv.URL, "t").Verify(context.Background(), "p1")
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if p.State != "VERIFIED" || p.SettledAmountRial == nil || *p.SettledAmountRial != 50000 {
		t.Fatalf("unexpected payment: %+v", p)
	}
}

func TestListPayments_Pagination(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("limit") != "2" {
			t.Errorf("limit not forwarded: %q", r.URL.RawQuery)
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"p1"},{"id":"p2"}],"meta":{"pagination":{"next_cursor":"cur2","has_more":true,"limit":2}}}`))
	}))
	defer srv.Close()

	page, err := New(srv.URL, "t").ListPayments(context.Background(), "", 2)
	if err != nil {
		t.Fatalf("ListPayments: %v", err)
	}
	if len(page.Items) != 2 || page.NextCursor != "cur2" || !page.HasMore {
		t.Fatalf("unexpected page: %+v", page)
	}
}

func TestError_MappedToAPIError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = w.Write([]byte(`{"error":{"code":"PAYMENT_NOT_PAYABLE","message":"payment is not payable"}}`))
	}))
	defer srv.Close()

	_, err := New(srv.URL, "t").Verify(context.Background(), "p1")
	apiErr, ok := AsAPIError(err)
	if !ok {
		t.Fatalf("expected *APIError, got %v", err)
	}
	if apiErr.Code != CodePaymentNotPayable || apiErr.Status != 422 {
		t.Fatalf("unexpected api error: %+v", apiErr)
	}
}

// The ledger is listed in docs/api-design.md as part of the contract these clients wrap, and no
// client implemented it.
func TestListLedger_Pagination(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/ledger" {
			t.Errorf("path = %s, want /v1/ledger", r.URL.Path)
		}
		_, _ = io.WriteString(w, `{"data":[{"id":"e1","entry_type":"capture","amount_rial":500000,"created_at":"2026-01-01T00:00:00Z"}],`+
			`"meta":{"pagination":{"next_cursor":"c2","has_more":true,"limit":1}}}`)
	}))
	defer srv.Close()

	page, err := New(srv.URL, "tok").ListLedger(context.Background(), "", 1)
	if err != nil {
		t.Fatalf("ListLedger: %v", err)
	}
	if len(page.Items) != 1 || page.Items[0].AmountRial != 500000 {
		t.Fatalf("items = %+v", page.Items)
	}
	if page.NextCursor != "c2" || !page.HasMore {
		t.Fatalf("pagination = %q %v", page.NextCursor, page.HasMore)
	}
}

// Reverse is a money-moving call and had no test at all. The code specific to it — the one a
// merchant cannot predict, because ShadPay hides which PSP carried a payment — must reach the
// caller as a typed error.
func TestReverse_MapsReverseNotSupported(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusConflict)
		_, _ = io.WriteString(w, `{"error":{"code":"REVERSE_NOT_SUPPORTED","message":"this PSP has no reverse before verify"}}`)
	}))
	defer srv.Close()

	_, err := New(srv.URL, "tok").Reverse(context.Background(), "p1")
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("err = %v, want an *APIError", err)
	}
	if apiErr.Code != CodeReverseNotSupported {
		t.Fatalf("code = %q, want %q", apiErr.Code, CodeReverseNotSupported)
	}
}

// Every request identifies the client, so a deployment can tell which versions are in the field.
func TestRequestsCarryAUserAgent(t *testing.T) {
	var agent string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		agent = r.Header.Get("User-Agent")
		_, _ = io.WriteString(w, `{"data":{"settleable_rial":0,"settled_rial":0}}`)
	}))
	defer srv.Close()

	if _, err := New(srv.URL, "tok").Balance(context.Background()); err != nil {
		t.Fatalf("Balance: %v", err)
	}
	if !strings.HasPrefix(agent, "shadpay-go/") {
		t.Fatalf("User-Agent = %q, want it to name this client", agent)
	}
}

// A 503 is transient and every operation this client exposes is idempotent, so it is retried
// rather than handed to the caller. Without this every integrator writes the loop themselves
// against a contract they have to infer.
func TestATransientFailureIsRetried(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		if calls < 3 {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(w, `{"error":{"code":"INTERNAL_ERROR","message":"try later"}}`)
			return
		}
		_, _ = io.WriteString(w, `{"data":{"id":"p1","state":"VERIFIED"}}`)
	}))
	defer srv.Close()

	p, err := New(srv.URL, "tok", WithRetries(3)).Verify(context.Background(), "p1")
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if p.State != "VERIFIED" || calls != 3 {
		t.Fatalf("state = %q after %d calls, want VERIFIED after 3", p.State, calls)
	}
}

// A 409 means the same thing however many times it is sent. Retrying it wastes everyone's time
// and hides the real answer.
func TestAConflictIsNotRetried(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		w.WriteHeader(http.StatusConflict)
		_, _ = io.WriteString(w, `{"error":{"code":"INVALID_STATE","message":"already reversed"}}`)
	}))
	defer srv.Close()

	if _, err := New(srv.URL, "tok", WithRetries(3)).Verify(context.Background(), "p1"); err == nil {
		t.Fatal("expected the conflict to be returned")
	}
	if calls != 1 {
		t.Fatalf("a 409 was attempted %d times, want 1", calls)
	}
}

// The server says how long to wait; the client listens.
func TestRetryAfterIsHonoured(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		if calls == 1 {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, `{"error":{"code":"RATE_LIMITED","message":"slow down"}}`)
			return
		}
		_, _ = io.WriteString(w, `{"data":{"id":"p1","state":"VERIFIED"}}`)
	}))
	defer srv.Close()

	started := time.Now()
	if _, err := New(srv.URL, "tok", WithRetries(1)).Verify(context.Background(), "p1"); err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if waited := time.Since(started); waited < time.Second {
		t.Fatalf("waited %s before retrying a 429 that asked for 1s", waited)
	}
}

// Retrying is opt-out, and opting out must actually stop it.
func TestRetriesCanBeDisabled(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = io.WriteString(w, `{"error":{"code":"INTERNAL_ERROR","message":"down"}}`)
	}))
	defer srv.Close()

	if _, err := New(srv.URL, "tok", WithRetries(0)).Balance(context.Background()); err == nil {
		t.Fatal("expected the error")
	}
	if calls != 1 {
		t.Fatalf("made %d attempts with retries disabled, want 1", calls)
	}
}

func TestRefund_SendsTheReferenceAndParsesTheRefund(t *testing.T) {
	var body map[string]any
	var path string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.Method + " " + r.URL.Path
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"data":{"id":"r1","payment_id":"p1","merchant_refund_ref":"RFD-1","amount_rial":500000,"status":"SUCCEEDED","created_at":"2026-01-01T00:00:00Z"}}`))
	}))
	defer srv.Close()

	r, err := New(srv.URL, "t").Refund(context.Background(), "p1", RefundInput{MerchantRefundRef: "RFD-1", AmountRial: 500000})
	if err != nil {
		t.Fatalf("Refund: %v", err)
	}
	if path != "POST /v1/payments/p1/refunds" || body["merchant_refund_ref"] != "RFD-1" || body["amount_rial"] != float64(500000) {
		t.Fatalf("sent %s %v", path, body)
	}
	if r.Status != "SUCCEEDED" || r.AmountRial != 500000 {
		t.Fatalf("unexpected refund: %+v", r)
	}
}

func TestRefund_MapsRefundExceedsRefundable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"error":{"code":"REFUND_EXCEEDS_REFUNDABLE","message":"too much"}}`))
	}))
	defer srv.Close()

	_, err := New(srv.URL, "t").Refund(context.Background(), "p1", RefundInput{MerchantRefundRef: "R", AmountRial: 1})
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Code != CodeRefundExceedsRefundable {
		t.Fatalf("err = %v, want %s", err, CodeRefundExceedsRefundable)
	}
}

// The paying user is named only when the caller knows them; an empty one is not sent at all.
func TestCreatePayment_NamesThePayerOnlyWhenGiven(t *testing.T) {
	var bodies []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		bodies = append(bodies, body)
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"data":{"id":"p1","merchant_ref":"ref-1","amount_rial":50000,"state":"CREATED","created_at":"2026-01-01T00:00:00Z","redirect_url":"https://pay/p1"}}`))
	}))
	defer srv.Close()

	c := New(srv.URL, "tok")
	for _, id := range []string{"09120000001", ""} {
		if _, err := c.CreatePayment(context.Background(), CreateInput{MerchantRef: "ref-1", AmountRial: 50000, CallbackURL: "https://m/cb", ShadIdentifier: id}); err != nil {
			t.Fatalf("CreatePayment: %v", err)
		}
	}
	if bodies[0]["shad_identifier"] != "09120000001" {
		t.Fatalf("first body = %v, want the payer named", bodies[0])
	}
	if _, sent := bodies[1]["shad_identifier"]; sent {
		t.Fatalf("second body = %v, want no payer field", bodies[1])
	}
}
