package main

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/grodt-app/grodt/sdk"
)

// TestLive asks the real Yahoo Finance, with five requests: run by hand with YAHOO_LIVE=1 (README), never in CI.
func TestLive(t *testing.T) {
	if os.Getenv("YAHOO_LIVE") == "" {
		t.Skip("set YAHOO_LIVE=1 to ask the real Yahoo Finance")
	}
	y := newYahoo()
	ctx := context.Background()
	allow := func() (bool, time.Time, error) { return true, time.Time{}, nil }
	found, err := y.search(ctx, allow, "VWCE")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("search VWCE: %+v", found)
	want := sdk.Candidate{Symbol: "VWCE", Exchange: "XETR", Currency: "EUR", Code: "VWCE.DE"}
	ok := false
	for _, c := range found {
		c.Name = ""
		ok = ok || c == want
	}
	if !ok {
		t.Errorf("no %+v", want)
	}
	code, ok, err := y.code(ctx, allow, sdk.Instrument{Symbol: "VWCE", Exchange: "XETR", Currency: "EUR"})
	if err != nil || !ok || code != "VWCE.DE" {
		t.Fatalf("code: %q, %v, %v", code, ok, err)
	}
	got, err := y.prices(ctx, allow, code, time.Now().AddDate(0, 0, -14).Format(time.DateOnly))
	if err != nil || len(got.Quotes) < 5 {
		t.Fatalf("prices: %d quotes, %v", len(got.Quotes), err)
	}
	t.Logf("prices of %s: %s", code, prices(got.Quotes))
	nvda, err := y.prices(ctx, allow, "NVDA", "2024-06-03")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("prices of NVDA: %s, splits %+v", prices(nvda.Quotes), nvda.Splits)
	price, split := "", false
	for _, q := range nvda.Quotes {
		if q.Date == "2024-06-07" {
			price = q.Price.String()
		}
	}
	for _, s := range nvda.Splits {
		split = split || s.Date == "2024-06-10" && s.New.String() == "10" && s.Old.String() == "1"
	}
	if price != "1208.88" || !split {
		t.Errorf("NVDA: 2024-06-07 is %q, want 1208.88; 10:1 on 2024-06-10 reported: %v; splits %+v", price, split, nvda.Splits)
	}
}
