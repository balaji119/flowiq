package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

func TestTypeCQuoteDeliveryDefaults(t *testing.T) {
	customer := map[string]any{"AccountManagerId": "customer-manager", "Contacts": []any{map[string]any{"Id": 7, "AddressId": 8, "Active": true, "IsDeliveryDefault": true, "Email": "customer@example.test"}}, "Addresses": []any{map[string]any{"Id": 8, "Active": true, "Address1": "Customer address", "Country": "Australia", "StateID": 7, "PostCode": "3144"}}}
	defaults, err := typeCQuoteDefaults(customer)
	if err != nil || valueAtPath(defaults, "Address", "AddressKey") != 8 || valueAtPath(defaults, "QuoteContact", "ContactKey") != 7 || defaults["AccountManagerID"] != "customer-manager" {
		t.Fatalf("incorrect customer defaults: %+v %v", defaults, err)
	}
	if valueAtPath(defaults, "Address", "AddressLine1") != "Customer address" || valueAtPath(defaults, "Address", "PostCode") != "3144" || valueAtPath(defaults, "DeliveryContact", "Email") != "customer@example.test" {
		t.Fatal("delivery address and contact details must be supplied to PrintIQ")
	}
	customer["Addresses"] = []any{map[string]any{"Id": 9, "Active": true, "PostCode": "3144"}}
	if _, err := typeCQuoteDefaults(customer); err == nil {
		t.Fatal("must not choose an unrelated delivery address")
	}
}

func TestTypeCNullReferenceNeverAutomaticallyRetries(t *testing.T) {
	journal := &printIQJournal{Steps: map[string]*printIQSavedStep{}, save: func() error { return nil }}
	journal.uncertainFailure = func(f *printIQSubmissionFailure) bool {
		return strings.Contains(printIQStringValue(f.Body["printIqMessage"]), "Object reference")
	}
	calls := 0
	_, failure := journal.run("Type C:0", "CreateQuoteWithDelivery", map[string]any{}, func() (any, *printIQSubmissionFailure) {
		calls++
		return map[string]any{"IsError": true}, &printIQSubmissionFailure{Body: map[string]any{"printIqMessage": "Object reference not set to an instance of an object."}}
	})
	if failure == nil || calls != 1 || journal.Steps["Type C:0"].State != "pending" {
		t.Fatal("server exceptions may have created a quote and must not be replayed")
	}
}

func TestTypeCPrintIQProducts(t *testing.T) {
	c := productCampaign{Name: "Campaign", Reference: "Ref", DeliveryDate: "2027-01-04",
		Lines: []productCampaignLine{
			{MultipleKinds: true, Kinds: []productKind{{Name: "A", Quantity: 4, Artwork: "file:1"}, {Name: "B", Quantity: 7, Artwork: "file:2"}}},
			{Kinds: []productKind{{Quantity: 2, Artwork: "file:3"}}},
		},
		Quote: productQuote{Lines: []productQuoteLine{{productSpec: productSpec{Name: "Product One", SKU: "unused"}}, {productSpec: productSpec{Name: "Product Two"}}}},
	}
	plan := typeCPrintIQPlan(c, TenantRecord{Code: "CLIENT"}, AuthUser{})
	if !plan.TypeCGroupedKinds || len(plan.Products) != 2 || plan.Products[0].ProductCode != "Product One" || plan.Products[0].Quantity != 11 || len(plan.Products[0].Kinds) != 2 || plan.Products[0].Kinds[1].ArtworkImageID != "file:2" || plan.Products[1].ProductCode != "Product Two" || plan.Values.CustomerCode != "CLIENT" {
		t.Fatalf("incorrect products or artwork assignments: %+v", plan)
	}
}

func TestTypeCGroupedArtworkManifest(t *testing.T) {
	product := printIQSheetProduct{Kinds: []printIQProductKind{
		{Name: "Front and back", Quantity: 3, ArtworkImageID: "file:1|file:2"},
		{Name: "Same front and back", Quantity: 7, ArtworkImageID: "file:1|file:1"},
	}}
	manifest := typeCKindManifest(product)
	if !strings.Contains(manifest, "Front and back: quantity 3; artwork pages 1-2") || !strings.Contains(manifest, "Same front and back: quantity 7; artwork pages 3-4") {
		t.Fatalf("incorrect kind-to-page mapping: %s", manifest)
	}
	// Historical saved plans have no grouping flag and retain their original
	// per-kind product/job mapping when resumed after deployment.
	var legacy printIQMarketPlan
	if err := json.Unmarshal([]byte(`{"Market":"Type C","Products":[{"ProductCode":"A","Quantity":3},{"ProductCode":"A","Quantity":7}]}`), &legacy); err != nil || legacy.TypeCGroupedKinds || len(legacy.Products) != 2 {
		t.Fatalf("legacy submission plan was regrouped: %+v %v", legacy, err)
	}
}

type correctedProductDB struct{}

func (correctedProductDB) Query(context.Context, string, ...any) (pgx.Rows, error) {
	panic("unexpected query")
}

func (correctedProductDB) QueryRow(context.Context, string, ...any) pgx.Row {
	return correctedProductRow{}
}

type correctedProductRow struct{}

func (correctedProductRow) Scan(values ...any) error {
	*values[0].(*string) = "Corrected name"
	return nil
}

func TestTypeCNameCorrectionPreservesExistingAndUncertainProducts(t *testing.T) {
	plan := printIQMarketPlan{Market: "Type C", Products: make([]printIQSheetProduct, 4)}
	for i := range plan.Products {
		plan.Products[i] = printIQSheetProduct{ProductCode: "Original name", Quantity: i + 1, ArtworkImageID: "artwork"}
	}
	payload, _ := json.Marshal(buildPrintIQGetPricePayload(plan.Values, plan.Products[2], "Q1", "CLIENT"))
	failure := &printIQSubmissionFailure{Body: map[string]any{"printIqMessage": "Product code does not exist."}}
	journal := &printIQJournal{Plans: []printIQMarketPlan{plan}, Steps: map[string]*printIQSavedStep{
		"Type C:0": {Name: "CreateQuoteWithDelivery", State: "done", Response: map[string]any{"QuoteNo": "Q1"}},
		"Type C:1": {Name: "GetPrice", State: "pending", Failure: failure},
		"Type C:2": {Name: "GetPrice", State: "failed", Payload: string(payload), Failure: failure},
	}}
	saved := false
	journal.save = func() error { saved = true; return nil }
	c := productCampaign{Lines: []productCampaignLine{{MultipleKinds: true, Kinds: make([]productKind, 4)}}}
	if err := refreshTypeCPrintIQNames(context.Background(), correctedProductDB{}, "CLIENT", c, journal); err != nil {
		t.Fatal(err)
	}
	for i, product := range journal.Plans[0].Products {
		want := "Original name"
		if i >= 2 {
			want = "Corrected name"
		}
		if product.ProductCode != want || product.Quantity != i+1 || product.ArtworkImageID != "artwork" || !saved {
			t.Fatalf("unsafe correction of product %d: %+v", i, product)
		}
	}
}
