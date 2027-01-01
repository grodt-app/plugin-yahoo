package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/grodt-app/grodt/sdk"
	"github.com/grodt-app/grodt/sdk/sdktest"
)

// saturday is when the responses in testdata were recorded: 2026-11-21, the day after the last close in them.
var saturday = time.Date(2026, 11, 21, 18, 0, 0, 0, time.UTC)

// fake is Yahoo answering with the recorded files of testdata, by the path and query of each request: answer gives the
// file (or a status) for a request, and requests are the requests it was sent.
type fake struct {
	answer   func(r *http.Request) (file string, status int)
	requests []string
	takes    int
}

func (f *fake) yahoo(t *testing.T) *yahoo {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.requests = append(f.requests, r.URL.Path+"?"+r.URL.RawQuery)
		if ua := r.Header.Get("User-Agent"); !strings.HasPrefix(ua, "grodt-plugin-yahoo/") {
			t.Errorf("User-Agent %q", ua)
		}
		file, status := f.answer(r)
		if status == http.StatusTooManyRequests && file == "" {
			file = "too-many-requests.txt"
		}
		if file != "" {
			b, err := os.ReadFile("testdata/" + file)
			if err != nil {
				t.Fatal(err)
			}
			w.WriteHeader(status)
			w.Write(b)
			return
		}
		w.WriteHeader(status)
	}))
	t.Cleanup(s.Close)
	return &yahoo{s.URL, s.URL, s.Client(), func() time.Time { return saturday }}
}

// take is a limit that always allows, counting its takes.
func (f *fake) take() (bool, time.Time, error) {
	f.takes++
	return true, time.Time{}, nil
}

func TestSearch(t *testing.T) {
	f := &fake{answer: func(r *http.Request) (string, int) {
		switch r.URL.Path {
		case "/v1/finance/search":
			if r.URL.Query().Get("q") != "VWCE" {
				t.Errorf("searched for %q", r.URL.Query().Get("q"))
			}
			return "search-vwce.json", 200
		case "/v7/finance/spark":
			// Only the listings on exchanges of the table: not Munich, Hamburg, Düsseldorf or VWCED.XD.
			if got := r.URL.Query().Get("symbols"); got != "VWCE.DE,VWCE.MI,VWCE.AS" {
				t.Errorf("spark for %q", got)
			}
			return "spark-vwce.json", 200
		}
		return "", 404
	}}
	found, err := f.yahoo(t).search(context.Background(), f.take, "VWCE")
	if err != nil {
		t.Fatal(err)
	}
	name := "Vanguard FTSE All-World UCITS ETF USD Accumulation"
	want := []sdk.Candidate{
		{Symbol: "VWCE", Exchange: "XETR", Currency: "EUR", Name: name, Code: "VWCE.DE"},
		{Symbol: "VWCE", Exchange: "XMIL", Currency: "EUR", Name: name, Code: "VWCE.MI"},
		{Symbol: "VWCE", Exchange: "XAMS", Currency: "EUR", Name: name, Code: "VWCE.AS"},
	}
	if !reflect.DeepEqual(found, want) {
		t.Errorf("found %+v, want %+v", found, want)
	}
	if f.takes != 2 || len(f.requests) != 2 {
		t.Errorf("%d takes and %d requests, want 2 of each", f.takes, len(f.requests))
	}
}

func TestCode(t *testing.T) {
	charts := map[string]string{"/v8/finance/chart/VUAA.DE": "chart-vuaa-de.json", "/v8/finance/chart/ISF.L": "chart-isf-l.json"}
	f := &fake{answer: func(r *http.Request) (string, int) {
		if file, ok := charts[r.URL.Path]; ok {
			return file, 200
		}
		return "chart-unknown.json", 404
	}}
	y := f.yahoo(t)
	for _, c := range []struct {
		i     sdk.Instrument
		code  string
		takes int
	}{
		{sdk.Instrument{Symbol: "VUAA", Exchange: "XETR", Currency: "EUR"}, "VUAA.DE", 1},
		// Quoted in pence: the instrument is in pounds.
		{sdk.Instrument{Symbol: "ISF", Exchange: "XLON", Currency: "GBP"}, "ISF.L", 1},
		// Yahoo's VUAA.DE is in euros.
		{sdk.Instrument{Symbol: "VUAA", Exchange: "XETR", Currency: "USD"}, "", 1},
		// A London ISF in euros is another listing.
		{sdk.Instrument{Symbol: "ISF", Exchange: "XLON", Currency: "EUR"}, "", 1},
		// Yahoo knows no such symbol.
		{sdk.Instrument{Symbol: "NOPEXYZ", Exchange: "XETR", Currency: "EUR"}, "", 1},
		// An exchange not in the table: not asked.
		{sdk.Instrument{Symbol: "VWCE", Exchange: "XWBO", Currency: "EUR"}, "", 0},
	} {
		f.takes = 0
		code, ok, err := y.code(context.Background(), f.take, c.i)
		if err != nil || code != c.code && ok || ok != (c.code != "") || f.takes != c.takes {
			t.Errorf("%+v: %q, %v, %v after %d takes; want %q after %d", c.i, code, ok, err, f.takes, c.code, c.takes)
		}
	}
}

// prices are the dates and prices of quotes, as text.
func prices(quotes []sdk.Quote) string {
	var s []string
	for _, q := range quotes {
		s = append(s, q.Date+" "+q.Price.String())
	}
	return strings.Join(s, ", ")
}

func TestHistory(t *testing.T) {
	f := &fake{answer: func(r *http.Request) (string, int) {
		switch r.URL.Path {
		case "/v8/finance/chart/VUAA.DE":
			return "chart-vuaa-de.json", 200
		case "/v8/finance/chart/ISF.L":
			return "chart-isf-l.json", 200
		case "/v8/finance/chart/VWCE.DE":
			return "chart-vwce-de-weekend.json", 200
		}
		return "chart-unknown.json", 404
	}}
	y := f.yahoo(t)
	for _, c := range []struct {
		code, from string
		now        time.Time
		want       string
	}{
		// The float32 noise goes, 129.045 keeps its third place.
		{"VUAA.DE", "2026-11-11", saturday, "2026-11-11 132.795, 2026-11-12 133.615, 2026-11-13 132.165, 2026-11-16 131.68, " +
			"2026-11-17 128.69, 2026-11-18 129.045, 2026-11-19 128.95, 2026-11-20 124.465"},
		// On Friday at noon XETRA is open: Friday has no close yet.
		{"VUAA.DE", "2026-11-18", time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC), "2026-11-18 129.045, 2026-11-19 128.95"},
		// Pence into pounds.
		{"ISF.L", "", saturday, "2026-11-16 10.624, 2026-11-17 10.434, 2026-11-18 10.298, 2026-11-19 10.208, 2026-11-20 10.108"},
		// Asked from Saturday, Yahoo sends Friday's close all the same.
		{"VWCE.DE", "2026-11-21", saturday, ""},
		{"VWCE.DE", "2026-11-20", saturday, "2026-11-20 159.34"},
	} {
		y.now = func() time.Time { return c.now }
		f.requests = nil
		got, err := y.prices(context.Background(), f.take, c.code, c.from)
		if err != nil || prices(got.Quotes) != c.want {
			t.Errorf("%s from %q: %s, %v; want %s", c.code, c.from, prices(got.Quotes), err, c.want)
		}
		if c.from == "" && !strings.Contains(f.requests[0], "period1=0&") {
			t.Errorf("all of %s asked as %s", c.code, f.requests[0])
		}
		if !strings.Contains(f.requests[0], "events=split") {
			t.Errorf("%s asked without events=split: %s", c.code, f.requests[0])
		}
	}
	if _, err := y.prices(context.Background(), f.take, "NOPEXYZ.DE", ""); err != errNotFound {
		t.Errorf("an unknown symbol: %v", err)
	}
}

// TestHistoryDuplicateAndNull is a chart, cut down from a recorded one, that sends Friday twice (the second at its
// last trade) and a day without a close.
func TestHistoryDuplicateAndNull(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"chart":{"result":[{"meta":{"currency":"EUR","exchangeName":"GER","gmtoffset":3600,
			"currentTradingPeriod":{"regular":{"start":1795161600,"end":1795192200}}},
			"timestamp":[1794988800,1795075200,1795161600,1795192549],
			"indicators":{"quote":[{"close":[165.32000732421875,null,159.5,159.33999633789062]}]}}],"error":null}}`)
	}))
	defer s.Close()
	y := &yahoo{s.URL, s.URL, s.Client(), func() time.Time { return saturday }}
	got, err := y.prices(context.Background(), (&fake{}).take, "VWCE.DE", "")
	if want := "2026-11-18 165.32, 2026-11-20 159.34"; err != nil || prices(got.Quotes) != want {
		t.Errorf("%s, %v; want %s", prices(got.Quotes), err, want)
	}
}

// TestPricesNVDA is the recorded NVDA answer with its 10:1 split on 2024-06-10: the closes before it are turned back
// as traded, the split is reported, and asking from after it reports no split and leaves the closes alone.
func TestPricesNVDA(t *testing.T) {
	f := &fake{answer: func(r *http.Request) (string, int) {
		if r.URL.Path == "/v8/finance/chart/NVDA" {
			return "chart-nvda-split.json", 200
		}
		return "chart-unknown.json", 404
	}}
	y := f.yahoo(t)
	got, err := y.prices(context.Background(), f.take, "NVDA", "2024-06-03")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.requests[0], "events=split") {
		t.Errorf("asked without events=split: %s", f.requests[0])
	}
	byDay := map[string]string{}
	for _, q := range got.Quotes {
		byDay[q.Date] = q.Price.String()
	}
	if byDay["2024-06-07"] != "1208.88" || byDay["2024-06-10"] != "121.79" {
		t.Errorf("2024-06-07 %s, 2024-06-10 %s; want 1208.88 and 121.79", byDay["2024-06-07"], byDay["2024-06-10"])
	}
	if len(got.Splits) != 1 || got.Splits[0].Date != "2024-06-10" || got.Splits[0].New.String() != "10" ||
		got.Splits[0].Old.String() != "1" {
		t.Errorf("splits %+v, want one 10:1 on 2024-06-10", got.Splits)
	}

	f.requests = nil
	got, err = y.prices(context.Background(), f.take, "NVDA", "2024-06-11")
	if err != nil {
		t.Fatal(err)
	}
	if want := "2024-06-11 120.91, 2024-06-12 125.2, 2024-06-13 129.61"; prices(got.Quotes) != want {
		t.Errorf("from 2024-06-11: %s, want %s", prices(got.Quotes), want)
	}
	if got.Splits == nil || len(got.Splits) != 0 {
		t.Errorf("from 2024-06-11: splits %+v, want an empty non-nil list", got.Splits)
	}
}

// TestPricesGE uses crafted-chart-ge-splits.json: the recorded 2021-07-28..2021-08-04 GE answer with the 1281:1000 on
// 2023-01-04 and 1253:1000 on 2024-04-02 splits added, because Yahoo's short recorded window does not list the later
// splits that the plugin's real request, up to now, does.
func TestPricesGE(t *testing.T) {
	f := &fake{answer: func(r *http.Request) (string, int) {
		if r.URL.Path == "/v8/finance/chart/GE" {
			return "crafted-chart-ge-splits.json", 200
		}
		return "chart-unknown.json", 404
	}}
	got, err := f.yahoo(t).prices(context.Background(), f.take, "GE", "2021-07-28")
	if err != nil {
		t.Fatal(err)
	}
	var twoDecimal []string
	for _, q := range got.Quotes {
		twoDecimal = append(twoDecimal, q.Date+" "+q.Price.Round(2).StringFixed(2))
	}
	want := "2021-07-28 13.13, 2021-07-29 13.29, 2021-07-30 12.95, 2021-08-02 100.60, 2021-08-03 103.06"
	if strings.Join(twoDecimal, ", ") != want {
		t.Errorf("GE rounded to 2 decimals: %s, want %s", strings.Join(twoDecimal, ", "), want)
	}
	var splits []string
	for _, s := range got.Splits {
		splits = append(splits, s.Date+" "+s.New.String()+":"+s.Old.String())
	}
	wantSplits := "2021-08-02 1:8, 2023-01-04 1281:1000, 2024-04-02 1253:1000"
	if strings.Join(splits, ", ") != wantSplits {
		t.Errorf("splits %s, want %s", strings.Join(splits, ", "), wantSplits)
	}
}

// splitChart is a yahoo answering every request with body, a cut-down chart.
func splitChart(t *testing.T, body string) *yahoo {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, body)
	}))
	t.Cleanup(s.Close)
	return &yahoo{s.URL, s.URL, s.Client(), func() time.Time { return saturday }}
}

func TestPricesSplits(t *testing.T) {
	// A split after the last close turns the closes back too.
	y := splitChart(t, `{"chart":{"result":[{"meta":{"currency":"USD","exchangeName":"NMS","gmtoffset":0},
		"timestamp":[1720137600],"events":{"splits":{"1720569600":{"date":1720569600,"numerator":2.0,"denominator":1.0,"splitRatio":"2:1"}}},
		"indicators":{"quote":[{"close":[100]}]}}],"error":null}}`)
	got, err := y.prices(context.Background(), (&fake{}).take, "TEST", "")
	if err != nil || prices(got.Quotes) != "2024-07-05 200" || len(got.Splits) != 1 ||
		got.Splits[0].Date != "2024-07-10" || got.Splits[0].New.String() != "2" || got.Splits[0].Old.String() != "1" {
		t.Errorf("after last close: %s, splits %+v, %v", prices(got.Quotes), got.Splits, err)
	}

	// A 1281:1000 dated on or after from is reported, whatever its ratio.
	y = splitChart(t, `{"chart":{"result":[{"meta":{"currency":"USD","exchangeName":"NMS","gmtoffset":0},
		"timestamp":[1720137600],"events":{"splits":{"1720569600":{"date":1720569600,"numerator":1281.0,"denominator":1000.0,"splitRatio":"1281:1000"}}},
		"indicators":{"quote":[{"close":[100]}]}}],"error":null}}`)
	got, err = y.prices(context.Background(), (&fake{}).take, "TEST", "2024-07-05")
	if err != nil || prices(got.Quotes) != "2024-07-05 128.1" || len(got.Splits) != 1 ||
		got.Splits[0].Date != "2024-07-10" || got.Splits[0].New.String() != "1281" || got.Splits[0].Old.String() != "1000" {
		t.Errorf("1281:1000 on or after from: %s, splits %+v, %v", prices(got.Quotes), got.Splits, err)
	}

	// A 1281:1000 dated before from is not reported.
	y = splitChart(t, `{"chart":{"result":[{"meta":{"currency":"USD","exchangeName":"NMS","gmtoffset":0},
		"timestamp":[1720137600],"events":{"splits":{"1719792000":{"date":1719792000,"numerator":1281.0,"denominator":1000.0,"splitRatio":"1281:1000"}}},
		"indicators":{"quote":[{"close":[100]}]}}],"error":null}}`)
	got, err = y.prices(context.Background(), (&fake{}).take, "TEST", "2024-07-05")
	if err != nil || prices(got.Quotes) != "2024-07-05 100" || got.Splits == nil || len(got.Splits) != 0 {
		t.Errorf("1281:1000 before from: %s, splits %+v, %v", prices(got.Quotes), got.Splits, err)
	}

	// A split without a denominator is skipped.
	y = splitChart(t, `{"chart":{"result":[{"meta":{"currency":"USD","exchangeName":"NMS","gmtoffset":0},
		"timestamp":[1720137600],"events":{"splits":{"1720569600":{"date":1720569600,"numerator":2.0}}},
		"indicators":{"quote":[{"close":[100]}]}}],"error":null}}`)
	got, err = y.prices(context.Background(), (&fake{}).take, "TEST", "")
	if err != nil || prices(got.Quotes) != "2024-07-05 100" || got.Splits == nil || len(got.Splits) != 0 {
		t.Errorf("no denominator: %s, splits %+v, %v", prices(got.Quotes), got.Splits, err)
	}

	// The quotient is rounded to at most 8 decimals, not left at 16.
	y = splitChart(t, `{"chart":{"result":[{"meta":{"currency":"USD","exchangeName":"NMS","gmtoffset":0},
		"timestamp":[1720137600],"events":{"splits":{"1720569600":{"date":1720569600,"numerator":1.0,"denominator":3.0}}},
		"indicators":{"quote":[{"close":[100]}]}}],"error":null}}`)
	got, err = y.prices(context.Background(), (&fake{}).take, "TEST", "")
	if err != nil || prices(got.Quotes) != "2024-07-05 33.33333333" {
		t.Errorf("rounded: %s, %v", prices(got.Quotes), err)
	}
}

// redirectTransport sends the plugin's requests to the test server instead of Yahoo.
type redirectTransport struct {
	target *url.URL
	base   http.RoundTripper
}

func (r redirectTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	c := req.Clone(req.Context())
	c.URL.Scheme = r.target.Scheme
	c.URL.Host = r.target.Host
	return r.base.RoundTrip(c)
}

// TestPricesNoEventsThroughSDKTest calls the registered plugin as the core does: a chart with no events answers
// splits as an empty non-nil list.
func TestPricesNoEventsThroughSDKTest(t *testing.T) {
	var requests []string
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.URL.Path+"?"+r.URL.RawQuery)
		if ua := r.Header.Get("User-Agent"); !strings.HasPrefix(ua, "grodt-plugin-yahoo/") {
			t.Errorf("User-Agent %q", ua)
		}
		b, err := os.ReadFile("testdata/chart-vuaa-de.json")
		if err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Write(b)
	}))
	defer s.Close()
	target, err := url.Parse(s.URL)
	if err != nil {
		t.Fatal(err)
	}
	old := http.DefaultTransport
	http.DefaultTransport = redirectTransport{target: target, base: s.Client().Transport}
	defer func() { http.DefaultTransport = old }()

	p, _ := sdktest.New(t, register)
	h, err := p.History("yahoo", "VUAA.DE", "2026-11-11")
	if err != nil {
		t.Fatal(err)
	}
	if h.Splits == nil {
		t.Errorf("splits is nil, want an empty non-nil list")
	} else if len(*h.Splits) != 0 {
		t.Errorf("splits %+v, want an empty list", *h.Splits)
	}
	if len(requests) != 1 || !strings.Contains(requests[0], "events=split") {
		t.Errorf("requests %v, want one with events=split", requests)
	}
}

func TestThrottled(t *testing.T) {
	f := &fake{answer: func(r *http.Request) (string, int) { return "", http.StatusTooManyRequests }}
	y := f.yahoo(t)
	// Yahoo's 429, recorded with a browser's User-Agent: an hour without Retry-After.
	until := " (until " + saturday.Add(time.Hour).Format(time.RFC3339) + ")"
	if _, err := y.prices(context.Background(), f.take, "VWCE.DE", ""); err == nil || err.Error() != "Yahoo Finance is throttling requests"+until {
		t.Errorf("prices: %v", err)
	}
	if _, err := y.search(context.Background(), f.take, "VWCE"); err == nil || err.Error() != "Yahoo Finance is throttling requests"+until {
		t.Errorf("search: %v", err)
	}
	if _, ok, err := y.code(context.Background(), f.take, sdk.Instrument{Symbol: "VWCE", Exchange: "XETR", Currency: "EUR"}); ok || err == nil {
		t.Errorf("code: %v, %v", ok, err)
	}

	// With Retry-After.
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "120")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer s.Close()
	y = &yahoo{s.URL, s.URL, s.Client(), func() time.Time { return saturday }}
	if _, err := y.prices(context.Background(), f.take, "VWCE.DE", ""); err == nil ||
		!strings.HasSuffix(err.Error(), saturday.Add(2*time.Minute).Format(time.RFC3339)+")") {
		t.Errorf("Retry-After: %v", err)
	}
}

func TestLimitReached(t *testing.T) {
	f := &fake{answer: func(*http.Request) (string, int) { return "", 500 }}
	y := f.yahoo(t)
	retryAt := saturday.Add(42 * time.Second)
	refused := func() (bool, time.Time, error) { return false, retryAt, nil }
	want := "Yahoo Finance's request limit is reached (until " + retryAt.Format(time.RFC3339) + ")"
	if _, err := y.prices(context.Background(), refused, "VWCE.DE", ""); err == nil || err.Error() != want {
		t.Errorf("prices: %v", err)
	}
	if _, err := y.search(context.Background(), refused, "VWCE"); err == nil || err.Error() != want {
		t.Errorf("search: %v", err)
	}
	if len(f.requests) != 0 {
		t.Errorf("sent %v", f.requests)
	}
}

func TestSignificant(t *testing.T) {
	for in, want := range map[string]string{
		"169.0800018310547": "169.08", "129.0449981689453": "129.045", "1234.56005859375": "1234.56",
		"0.012345678": "0.01234568", "159.388": "159.388", "1062.4000244140625": "1062.4", "700000.0625": "700000.1",
	} {
		if got := significant(decimal.RequireFromString(in)).String(); got != want {
			t.Errorf("%s: %s, want %s", in, got, want)
		}
	}
}
