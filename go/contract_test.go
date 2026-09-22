package shadpay

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// The contract this client is written against, generated in the backend repository from its
// swaggo spec and copied to contract/merchant-v1.json here.
//
// Five clients can agree with each other and still be wrong. This asserts the one thing that
// matters: what this client actually puts on the wire is exactly what the merchant API exposes,
// and every error code the envelope can carry has a name here. A route added to the API that
// this client does not call, or a code it cannot map, fails the build rather than surfacing as
// a merchant integration that quietly cannot reach half the surface.
type contract struct {
	Routes     []string `json:"routes"`
	ErrorCodes []string `json:"error_codes"`
}

func loadContract(t *testing.T) contract {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "contract", "merchant-v1.json"))
	if err != nil {
		t.Fatalf("read contract: %v", err)
	}
	var c contract
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatalf("parse contract: %v", err)
	}
	if len(c.Routes) == 0 {
		t.Fatal("the contract lists no routes; this test would pass vacuously")
	}
	return c
}

// recordingServer answers everything with an empty envelope and records what was asked for.
func recordingServer(t *testing.T, seen *[]string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The id is substituted back into the template so the two sides are comparable.
		path := strings.Replace(r.URL.Path, "PID", "{id}", 1)
		*seen = append(*seen, r.Method+" "+path)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":{},"meta":{"pagination":{"has_more":false}}}`))
	}))
}

func TestEveryContractRouteIsCalledAndNoOthers(t *testing.T) {
	want := loadContract(t)

	var seen []string
	srv := recordingServer(t, &seen)
	defer srv.Close()

	ctx := context.Background()
	c := New(srv.URL, "tok")

	// Every method this client exposes, once each.
	_, _ = c.CreatePayment(ctx, CreateInput{MerchantRef: "ref", AmountRial: 1, CallbackURL: "https://m/cb"})
	_, _ = c.GetPayment(ctx, "PID")
	_, _ = c.Verify(ctx, "PID")
	_, _ = c.Reverse(ctx, "PID")
	_, _ = c.Refund(ctx, "PID", RefundInput{MerchantRefundRef: "R1", AmountRial: 1})
	_, _ = c.ListRefunds(ctx, "PID")
	_, _ = c.ListPayments(ctx, "", 0)
	_, _ = c.ListSettlements(ctx, "", 0)
	_, _ = c.ListLedger(ctx, "", 0)
	_, _ = c.Balance(ctx)

	sort.Strings(seen)
	got := map[string]bool{}
	for _, r := range seen {
		got[r] = true
	}
	for _, route := range want.Routes {
		if !got[route] {
			t.Errorf("the merchant API exposes %s and this client never calls it", route)
		}
		delete(got, route)
	}
	for route := range got {
		t.Errorf("this client calls %s, which is not in the merchant API contract", route)
	}
}

func TestEveryContractErrorCodeHasAName(t *testing.T) {
	want := loadContract(t)

	// Listed by constant, not by literal: a code the contract gains and this package has not
	// defined cannot even be added to this list without adding the constant.
	known := map[string]bool{
		CodeValidation:              true,
		CodeUnauthenticated:         true,
		CodeIPNotAllowed:            true,
		CodeForbidden:               true,
		CodeNotFound:                true,
		CodeInvalidState:            true,
		CodeDuplicateRef:            true,
		CodePaymentNotPayable:       true,
		CodePaymentNotRefundable:    true,
		CodeRefundExceedsRefundable: true,
		CodeReverseNotSupported:     true,
		CodeRateLimited:             true,
		CodePSPError:                true,
		CodeInternal:                true,
	}
	for _, code := range want.ErrorCodes {
		if !known[code] {
			t.Errorf("the API can return %s and this client has no constant for it", code)
		}
	}
}
