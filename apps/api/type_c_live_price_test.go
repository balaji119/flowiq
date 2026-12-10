package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestTypeCPriceOnly(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/api/QuoteProcess/GetPrice" || r.URL.Query().Get("LoginToken") != "test+token" || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("unexpected pricing request: %s", r.URL.Path)
		}
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Fatal(err)
		}
		if len(payload) != 5 || payload["PriceOnly"] != true || payload["SkipFreight"] != true || payload["CustomerCode"] != "CLIENT" || payload["ProductCode"] != "FL product" {
			t.Errorf("unsafe price payload: %#v", payload)
		}
		q := payload["SelectedQuantity"].(map[string]any)
		if q["Quantity"] != float64(1) || q["Kinds"] != float64(1) {
			t.Errorf("unexpected quantity: %#v", q)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"IsError":false,"QuoteDetails":{"Products":[{"Quantities":[{"Quantity":1,"Kinds":1,"IsPriced":true,"PriceExclGST":215.02,"PriceIncGST":236.52,"CostPrice":115.41}]}]}}`))
	}))
	defer server.Close()
	service := newOptionService(server.URL, t.TempDir())
	service.setCachedLoginToken("test+token")
	cents, err := service.typeCPriceOnly(context.Background(), "CLIENT", "FL product", 1)
	if err != nil || cents != 21502 {
		t.Fatalf("cents=%d err=%v", cents, err)
	}
}

func TestTypeCPriceOnlyRejectsInvalidResults(t *testing.T) {
	for _, body := range []string{
		`{"IsError":true}`,
		`{"QuoteDetails":{"Products":[]}}`,
		`{"QuoteDetails":{"Products":[{"Quantities":[{"Quantity":2,"Kinds":1,"IsPriced":true,"PriceExclGST":10}]}]}}`,
		`{"QuoteDetails":{"Products":[{"Quantities":[{"Quantity":1,"Kinds":1,"IsPriced":false,"PriceExclGST":0}]}]}}`,
		`{"QuoteDetails":{"Products":[{"Quantities":[{"Quantity":1,"Kinds":1,"IsPriced":true}]}]}}`,
		`{"QuoteDetails":{"Products":[{"Quantities":[{"Quantity":1,"Kinds":1,"IsPriced":true,"PriceExclGST":-1}]}]}}`,
	} {
		var result any
		if err := json.Unmarshal([]byte(body), &result); err != nil {
			t.Fatal(err)
		}
		if _, err := typeCPriceOnlyCents(result, 1); err == nil {
			t.Fatalf("accepted invalid response: %s", body)
		}
	}
}

func TestTypeCPricesKindsAndKeepsServicePricing(t *testing.T) {
	calls := 0
	fail := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if fail {
			w.WriteHeader(500)
			return
		}
		var payload map[string]any
		_ = json.NewDecoder(r.Body).Decode(&payload)
		quantity := valueAtPath(payload, "SelectedQuantity", "Quantity")
		if quantity != float64(10) || valueAtPath(payload, "SelectedQuantity", "Kinds") != float64(1) {
			t.Errorf("expected aggregate quantity 10: %#v", payload)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"QuoteDetails": map[string]any{"Products": []any{map[string]any{"Quantities": []any{map[string]any{"Quantity": quantity, "Kinds": 1, "IsPriced": true, "PriceExclGST": 271.26}}}}}})
	}))
	defer server.Close()
	service := newOptionService(server.URL, t.TempDir())
	service.setCachedLoginToken("test")
	a := &app{optionService: service}
	serviceCents := int64(500)
	makeQuote := func() productQuote {
		return productQuote{SubmissionReady: true, Lines: []productQuoteLine{
			{productSpec: productSpec{Name: "FL product"}, Quantity: 10},
			{productSpec: productSpec{Name: "Service", Service: true}, Cents: &serviceCents},
		}}
	}

	quote := a.priceTypeCProducts(context.Background(), makeQuote(), "CLIENT")
	if calls != 1 || !quote.Ready || quote.TotalCents != 27626 || *quote.Lines[0].Cents != 27126 || quote.Fingerprint != productQuoteFingerprint(quote) {
		t.Fatalf("incorrect kind/service totals: %+v calls=%d", quote, calls)
	}
	// Both single-kind and split-kind campaign inputs must use the same total
	// quantity in the one upstream price request, independent of artwork grouping.
	for _, input := range []productCampaignLine{
		{ProductID: "p", Kinds: []productKind{{Name: "One", Quantity: 10}}},
		{ProductID: "p", MultipleKinds: true, Kinds: []productKind{{Name: "A", Quantity: 3}, {Name: "B", Quantity: 3}, {Name: "C", Quantity: 4}}},
	} {
		base, err := productQuoteFor([]productCampaignLine{input}, map[string]catalogueProduct{"p": {productSpec: productSpec{ID: "p", Name: "FL product"}}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		before := calls
		priced := a.priceTypeCProducts(context.Background(), base, "CLIENT")
		if calls != before+1 || priced.TotalCents != 27126 || priced.Lines[0].Quantity != 10 {
			t.Fatalf("kind split changed quantity or price: %+v", priced)
		}
	}
	fail = true
	quote = a.priceTypeCProducts(context.Background(), makeQuote(), "CLIENT")
	if quote.Ready || !quote.SubmissionReady || quote.TotalCents != 500 || quote.Lines[0].Cents != nil || quote.Lines[0].Issue == "" {
		t.Fatalf("failed lookup used a price or blocked existing submission policy: %+v", quote)
	}
}
