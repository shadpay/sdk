package shadpay

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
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
