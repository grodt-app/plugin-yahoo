package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"github.com/grodt-app/grodt/sdk"
)

// exchanges maps the exchange codes Yahoo's search and chart answer with to the exchange's MIC (ISO 10383). A listing
// on an exchange not in it is not found and not served.
var exchanges = map[string]string{
	"GER": "XETR", // XETRA
	"FRA": "XFRA", // Frankfurt
	"LSE": "XLON", // London
	"AMS": "XAMS", // Euronext Amsterdam
	"PAR": "XPAR", // Euronext Paris
	"MIL": "XMIL", // Borsa Italiana, Milan
	"EBS": "XSWX", // SIX Swiss Exchange
	"NYQ": "XNYS", // New York Stock Exchange
	"PCX": "ARCX", // NYSE Arca
	"NMS": "XNAS", // NASDAQ Global Select
	"NGM": "XNAS", // NASDAQ Global Market
	"NCM": "XNAS", // NASDAQ Capital Market
}

// suffixes maps a MIC of exchanges to what Yahoo puts after the ticker for a listing there.
var suffixes = map[string]string{
	"XETR": ".DE", "XFRA": ".F", "XLON": ".L", "XAMS": ".AS", "XPAR": ".PA", "XMIL": ".MI", "XSWX": ".SW",
	"XNYS": "", "ARCX": "", "XNAS": "",
}

// mainUnit is Yahoo's currency code c in its main unit, and how many places its prices move left into it: London
// quotes many listings in pence (GBp). ok is false for a code that is not a currency's, such as ZAc.
func mainUnit(c string) (code string, shift int32, ok bool) {
	if c == "GBp" {
		return "GBP", 2, true
	}
	return c, 0, len(c) == 3 && strings.ToUpper(c) == c
}

// yahoo is the client of Yahoo Finance's unofficial JSON API. Search, spark and chart need no cookie or crumb (checked
// 2026-11-21); a browser's full User-Agent without Yahoo's cookies is answered 429, a plain product name is not.
type yahoo struct {
	query1, query2 string // the hosts' base URLs, replaced in tests
	client         *http.Client
	now            func() time.Time
}

func newYahoo() *yahoo {
	return &yahoo{"https://query1.finance.yahoo.com", "https://query2.finance.yahoo.com",
		&http.Client{Timeout: 30 * time.Second}, time.Now}
}

// take is sdk.Limit.Take of the provider yahoo: one before every request.
type take func() (ok bool, retryAt time.Time, err error)

// errNotFound is Yahoo's 404: it knows no such symbol.
var errNotFound = errors.New("Yahoo Finance knows no such symbol")

// get takes a limit token, then GETs u and decodes its JSON answer into out. A refused token and Yahoo's 429 are
// sdk.Throttled, which Prices returns as it is and Search and Code as their error.
func (y *yahoo) get(ctx context.Context, t take, u string, out any) error {
	ok, retryAt, err := t()
	if err != nil {
		return err
	}
	if !ok {
		return sdk.Throttled(retryAt, "Yahoo Finance's request limit is reached")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "grodt-plugin-yahoo/1")
	req.Header.Set("Accept", "application/json")
	res, err := y.client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	switch {
	case res.StatusCode == http.StatusTooManyRequests:
		wait := time.Hour
		if s, err := strconv.Atoi(res.Header.Get("Retry-After")); err == nil && s > 0 {
			wait = time.Duration(s) * time.Second
		}
		return sdk.Throttled(y.now().Add(wait), "Yahoo Finance is throttling requests")
	case res.StatusCode == http.StatusNotFound:
		return errNotFound
	case res.StatusCode != http.StatusOK:
		b, _ := io.ReadAll(io.LimitReader(res.Body, 300))
		return fmt.Errorf("Yahoo Finance answered %s: %s", res.Status, strings.TrimSpace(string(b)))
	}
	// shortcut: 32 MB is decades of daily bars; a longer answer fails, raise it if one ever does.
	if err := json.NewDecoder(io.LimitReader(res.Body, 32<<20)).Decode(out); err != nil {
		return fmt.Errorf("Yahoo Finance's answer cannot be read: %w", err)
	}
	return nil
}

// meta is what Yahoo's chart and spark say of a listing.
type meta struct {
	Symbol               string `json:"symbol"`
	Currency             string `json:"currency"`
	ExchangeName         string `json:"exchangeName"`
	GMTOffset            int64  `json:"gmtoffset"`
	CurrentTradingPeriod struct {
		Regular struct {
			Start int64 `json:"start"`
			End   int64 `json:"end"`
		} `json:"regular"`
	} `json:"currentTradingPeriod"`
}

// search is Yahoo's search for query, each listing on an exchange of exchanges, with its currency from one spark
// request for them all, as the search does not tell it: two requests.
func (y *yahoo) search(ctx context.Context, t take, query string) ([]sdk.Candidate, error) {
	var s struct {
		Quotes []struct {
			Symbol    string `json:"symbol"`
			Exchange  string `json:"exchange"`
			QuoteType string `json:"quoteType"`
			LongName  string `json:"longname"`
			ShortName string `json:"shortname"`
		} `json:"quotes"`
	}
	u := y.query2 + "/v1/finance/search?" + url.Values{"q": {query}, "quotesCount": {"10"}, "newsCount": {"0"}}.Encode()
	if err := y.get(ctx, t, u, &s); err != nil {
		return nil, err
	}
	var found []sdk.Candidate
	var symbols []string
	for _, q := range s.Quotes {
		mic, ok := exchanges[q.Exchange]
		ticker, suffixed := strings.CutSuffix(q.Symbol, suffixes[mic])
		if !ok || !suffixed || ticker == "" || (q.QuoteType != "EQUITY" && q.QuoteType != "ETF") {
			continue
		}
		name := q.LongName
		if name == "" {
			name = q.ShortName
		}
		found = append(found, sdk.Candidate{Symbol: ticker, Exchange: mic, Name: name, Code: q.Symbol})
		symbols = append(symbols, q.Symbol)
	}
	if len(found) == 0 {
		return nil, nil
	}
	listings, err := y.spark(ctx, t, symbols)
	if err != nil {
		return nil, err
	}
	var out []sdk.Candidate
	for _, c := range found {
		if currency, _, ok := mainUnit(listings[c.Code].Currency); ok {
			c.Currency = currency
			out = append(out, c)
		}
	}
	return out, nil
}

// spark is what Yahoo says of each of symbols, by symbol, in one request.
func (y *yahoo) spark(ctx context.Context, t take, symbols []string) (map[string]meta, error) {
	var s struct {
		Spark struct {
			Result []struct {
				Symbol   string `json:"symbol"`
				Response []struct {
					Meta meta `json:"meta"`
				} `json:"response"`
			} `json:"result"`
		} `json:"spark"`
	}
	u := y.query1 + "/v7/finance/spark?" + url.Values{"symbols": {strings.Join(symbols, ",")}, "range": {"1d"}, "interval": {"1d"}}.Encode()
	if err := y.get(ctx, t, u, &s); err != nil {
		return nil, err
	}
	out := map[string]meta{}
	for _, r := range s.Spark.Result {
		if len(r.Response) > 0 {
			out[r.Symbol] = r.Response[0].Meta
		}
	}
	return out, nil
}

// code is Yahoo's symbol for i, the ticker and the suffix of its exchange, once Yahoo's chart says that symbol is on
// the same exchange in the same currency: one request. ok is false when it is not, or Yahoo knows no such symbol.
func (y *yahoo) code(ctx context.Context, t take, i sdk.Instrument) (string, bool, error) {
	suffix, ok := suffixes[i.Exchange]
	if !ok {
		return "", false, nil
	}
	code := i.Symbol + suffix
	c, err := y.chart(ctx, t, code, url.Values{"range": {"5d"}, "interval": {"1d"}})
	if errors.Is(err, errNotFound) {
		return "", false, nil
	} else if err != nil {
		return "", false, err
	}
	currency, _, _ := mainUnit(c.Meta.Currency)
	return code, exchanges[c.Meta.ExchangeName] == i.Exchange && currency == i.Currency, nil
}

// chartResult is one listing of Yahoo's chart answer. Close keeps each price as the text Yahoo sent, "" for null.
type chartResult struct {
	Meta      meta    `json:"meta"`
	Timestamp []int64 `json:"timestamp"`
	Events    struct {
		Splits map[string]struct {
			Date        int64       `json:"date"`
			Numerator   json.Number `json:"numerator"`
			Denominator json.Number `json:"denominator"`
		} `json:"splits"`
	} `json:"events"`
	Indicators struct {
		Quote []struct {
			Close []json.Number `json:"close"`
		} `json:"quote"`
	} `json:"indicators"`
}

// chart is Yahoo's chart of code with the query q.
func (y *yahoo) chart(ctx context.Context, t take, code string, q url.Values) (chartResult, error) {
	var c struct {
		Chart struct {
			Result []chartResult `json:"result"`
		} `json:"chart"`
	}
	if err := y.get(ctx, t, y.query1+"/v8/finance/chart/"+url.PathEscape(code)+"?"+q.Encode(), &c); err != nil {
		return chartResult{}, err
	}
	if len(c.Chart.Result) == 0 {
		return chartResult{}, errNotFound
	}
	return c.Chart.Result[0], nil
}

// prices is the daily closes of code from the day from (YYYY-MM-DD, "" for all Yahoo has) as traded, and the splits
// Yahoo knows from that day on: one request. Yahoo restates its past closes for every later split, so they are turned
// back with sdk.AsTraded.
func (y *yahoo) prices(ctx context.Context, t take, code, from string) (sdk.PriceHistory, error) {
	start := int64(0)
	if from != "" {
		d, err := time.Parse(time.DateOnly, from)
		if err != nil {
			return sdk.PriceHistory{}, err
		}
		start = d.Unix()
	}
	now := y.now()
	if start > now.Unix() {
		return sdk.PriceHistory{Splits: []sdk.Split{}}, nil
	}
	c, err := y.chart(ctx, t, code, url.Values{"period1": {strconv.FormatInt(start, 10)},
		"period2": {strconv.FormatInt(now.Add(24*time.Hour).Unix(), 10)}, "interval": {"1d"}, "events": {"split"}})
	if err != nil {
		return sdk.PriceHistory{}, err
	}
	_, shift, ok := mainUnit(c.Meta.Currency)
	if !ok {
		return sdk.PriceHistory{}, fmt.Errorf("Yahoo Finance quotes %s in %q, which is not a currency", code, c.Meta.Currency)
	}
	day := func(ts int64) string { return time.Unix(ts+c.Meta.GMTOffset, 0).UTC().Format(time.DateOnly) }
	// All of Yahoo's splits are used to turn the closes back, those after the last close too.
	var splits []sdk.Split
	for key, s := range c.Events.Splits {
		if s.Numerator == "" || s.Denominator == "" {
			continue
		}
		n, err := decimal.NewFromString(s.Numerator.String())
		if err != nil {
			return sdk.PriceHistory{}, fmt.Errorf("Yahoo Finance's split %s of %s has numerator %q: %w", key, code, s.Numerator, err)
		}
		o, err := decimal.NewFromString(s.Denominator.String())
		if err != nil {
			return sdk.PriceHistory{}, fmt.Errorf("Yahoo Finance's split %s of %s has denominator %q: %w", key, code, s.Denominator, err)
		}
		if !n.IsPositive() || !o.IsPositive() {
			continue
		}
		splits = append(splits, sdk.Split{Date: day(s.Date), New: n, Old: o})
	}
	sort.Slice(splits, func(i, j int) bool { return splits[i].Date < splits[j].Date })
	// Reported: those dated from from on, all for "", whatever their ratio.
	reported := []sdk.Split{}
	for _, s := range splits {
		if from == "" || s.Date >= from {
			reported = append(reported, s)
		}
	}
	if len(c.Indicators.Quote) == 0 {
		return sdk.PriceHistory{Splits: reported}, nil
	}
	closes := c.Indicators.Quote[0].Close
	if len(closes) != len(c.Timestamp) {
		return sdk.PriceHistory{}, fmt.Errorf("Yahoo Finance sent %d days and %d closes for %s", len(c.Timestamp), len(closes), code)
	}
	// A day the market has not closed yet has a price, not a close; the next run, from that day, gets the close.
	open := ""
	if p := c.Meta.CurrentTradingPeriod.Regular; p.End > now.Unix() && p.Start != 0 {
		open = day(p.Start)
	}
	// Yahoo sometimes sends the last day twice, the second at its last trade: the later wins.
	at := map[string]int{}
	var quotes []sdk.Quote
	for n, ts := range c.Timestamp {
		d := day(ts)
		if closes[n] == "" || d < from || d == open {
			continue
		}
		price, err := decimal.NewFromString(closes[n].String())
		if err != nil {
			return sdk.PriceHistory{}, fmt.Errorf("Yahoo Finance's close of %s on %s is %q: %w", code, d, closes[n], err)
		}
		q := sdk.Quote{Date: d, Price: significant(price).Shift(-shift)}
		if k, ok := at[d]; ok {
			quotes[k] = q
		} else {
			at[d] = len(quotes)
			quotes = append(quotes, q)
		}
	}
	quotes = sdk.AsTraded(quotes, splits)
	for i := range quotes {
		quotes[i].Price = quotes[i].Price.Round(8)
	}
	return sdk.PriceHistory{Quotes: quotes, Splits: reported}, nil
}

// significant rounds d to 7 significant digits. Yahoo's chart sends each price as a float32 written out as a float64
// (169.08 as 169.0800018310547); a float32 holds about 7 digits, so the rest is noise. Exact decimal arithmetic.
func significant(d decimal.Decimal) decimal.Decimal {
	if d.IsZero() {
		return d
	}
	return d.Round(7 - int32(d.NumDigits()) - d.Exponent())
}
