// Command plugin-yahoo is the Grodt plugin yahoo: the market-data provider "Yahoo Finance", which
// finds equities with Yahoo's search and prices them with its daily closes, without a key.
package main

import "github.com/grodt-app/grodt/sdk"

func main() {
	sdk.Serve(register)
}

// register registers the plugin's handlers: the market-data provider yahoo.
func register(p *sdk.Plugin) {
	y := newYahoo()
	p.MarketData("yahoo", sdk.MarketData{
		Search: func(c *sdk.Call, query string) ([]sdk.Candidate, error) {
			return y.search(c, c.Limit("yahoo").Take, query)
		},
		Code: func(c *sdk.Call, i sdk.Instrument) (string, bool, error) {
			return y.code(c, c.Limit("yahoo").Take, i)
		},
		Prices: func(c *sdk.Call, code, from string) (sdk.PriceHistory, error) {
			return y.prices(c, c.Limit("yahoo").Take, code, from)
		},
	})
}
