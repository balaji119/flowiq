package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"
)

// Price each kind independently, just as submission creates one job per kind.
// Never pass a saved QuoteNo: this is a disposable PriceOnly calculation.
func (o *optionService) typeCPriceOnly(ctx context.Context, customer, code string, quantity int64) (int64, error) {
	if o == nil || strings.TrimSpace(customer) == "" {
		return 0, fmt.Errorf("PrintIQ pricing requires a configured customer code")
	}
	result, status, err := o.postQuoteProcessContext(ctx, "GetPrice", map[string]any{
		"CustomerCode": customer, "ProductCode": code, "PriceOnly": true, "SkipFreight": true,
		"SelectedQuantity": map[string]any{"Quantity": quantity, "Kinds": 1},
	})
	if err != nil || status < 200 || status >= 300 {
		return 0, fmt.Errorf("PrintIQ pricing unavailable; retry the price lookup")
	}
	return typeCPriceOnlyCents(result, quantity)
}

func typeCPriceOnlyCents(result any, quantity int64) (int64, error) {
	var response struct {
		IsError      bool
		QuoteDetails struct {
			Products []struct {
				Quantities []struct {
					Quantity     int64
					Kinds        int
					IsPriced     bool
					PriceExclGST *float64
				}
			}
		}
	}
	data, err := json.Marshal(result)
	if err != nil || json.Unmarshal(data, &response) != nil || response.IsError || len(response.QuoteDetails.Products) != 1 {
		return 0, fmt.Errorf("PrintIQ did not return a valid product price")
	}
	quantities := response.QuoteDetails.Products[0].Quantities
	if len(quantities) != 1 || quantities[0].Quantity != quantity || quantities[0].Kinds != 1 || !quantities[0].IsPriced || quantities[0].PriceExclGST == nil {
		return 0, fmt.Errorf("PrintIQ did not price the requested quantity")
	}
	price := *quantities[0].PriceExclGST
	cents := math.Round(price * 100)
	if math.IsNaN(cents) || math.IsInf(cents, 0) || cents < 0 || cents > 9007199254740991 {
		return 0, fmt.Errorf("PrintIQ returned an invalid selling price")
	}
	return int64(cents), nil
}

func (a *app) priceTypeCProducts(ctx context.Context, quote productQuote, lines []productCampaignLine, customer string) productQuote {
	quote.TotalCents = 0
	for i := range quote.Lines {
		line := &quote.Lines[i]
		if !line.Service {
			line.Cents = nil
			line.Issue = ""
			kinds := lines[i].Kinds
			if !lines[i].MultipleKinds {
				kinds = kinds[:1]
			}
			var total int64
			for _, kind := range kinds {
				cents, err := a.optionService.typeCPriceOnly(ctx, customer, line.Name, kind.Quantity)
				if err != nil {
					line.Issue = err.Error()
					break
				}
				if cents > 9007199254740991-total {
					line.Issue = "Product price exceeds the supported range"
					break
				}
				total += cents
			}
			if line.Issue == "" {
				line.Cents = &total
			}
		}
		if line.Cents != nil {
			if *line.Cents > 9007199254740991-quote.TotalCents {
				line.Cents = nil
				line.Issue = "Campaign price exceeds the supported range"
			} else {
				quote.TotalCents += *line.Cents
			}
		}
	}
	quote.Ready = quote.SubmissionReady && len(quote.Lines) > 0
	for _, line := range quote.Lines {
		if line.Cents == nil {
			quote.Ready = false
		}
	}
	quote.Fingerprint = productQuoteFingerprint(quote)
	return quote
}
