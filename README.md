# plugin-yahoo

The Grodt plugin `yahoo`: the market-data provider **Yahoo Finance**. It finds equities with
Yahoo's search and prices them with Yahoo's daily closes. It needs no key. Yahoo's API is unofficial and undocumented,
so it can change or block without notice.

## Install

1. In Grodt, on the Plugins page, add it from the list or by its repository.
2. Or by hand: download `yahoo-vX.Y.Z.tar.gz` from the repository's release, and unpack it into Grodt's plugin folder
   (`/plugins` in the container, `PLUGINS_DIR` otherwise):
   `tar -C /path/to/plugins -xzf yahoo-vX.Y.Z.tar.gz`. This gives `plugins/yahoo/manifest.json` and
   `plugins/yahoo/bin/<os>-<arch>`.
3. Within a few seconds the plugin shows on the Plugins page. Any user enables it once, for the whole installation.
   It then appears under "Market-data providers".

To update, replace the folder with the new release's. To remove, delete the folder.

## What it does

- **Search** asks Yahoo's search (`query2…/v1/finance/search`). It keeps the equities and ETFs listed on an exchange
  in the table below. Yahoo's search does not give a currency, so one spark request (`query1…/v7/finance/spark`) gets
  the currencies of all those listings together. A search costs two requests.
- **Code** turns an equity (ticker, MIC, currency) into Yahoo's symbol: the ticker plus the exchange's suffix
  (`VWCE` on `XETR` is `VWCE.DE`). Before it trusts that symbol, it asks Yahoo's chart for it (one request). If Yahoo
  puts that symbol on another exchange or in another currency, or does not know it, the answer is "cannot serve".
  Any user's code in Grodt wins over this, and Grodt does not ask Code for it.
- **History** asks Yahoo's chart (`query1…/v8/finance/chart/<symbol>?period1=…&period2=…&interval=1d&events=split`)
  for the daily closes from a day, or for all of them (`period1=0`), and the splits Yahoo knows. It costs one request.
  - Each close is read from the JSON text (`json.Number`) into an exact decimal, never through a float.
  - Yahoo sends each price as a float32 written out as a float64: 169.08 arrives as `169.0800018310547`. So each
    price is rounded, in decimal arithmetic, to 7 significant digits, which is all that a float32 holds. Yahoo's
    `priceHint` is not used: it says 2 for listings that trade in thirds of a cent, such as 129.045.
  - Prices in pence (`GBp`) are divided by 100 into pounds. Days without a close (`null`) are skipped.
  - Yahoo sometimes sends the last day twice; the later one wins.
  - Yahoo also sends the last close when it is before the day asked for; such days are dropped.
  - A day whose market has not closed yet (`currentTradingPeriod.regular.end` is still ahead) is dropped. Its
    price is not a close, and Grodt would never ask for that day again.
  - Each day is the exchange's local date (`gmtoffset`), and so is each split's.
  - Yahoo restates its past closes for every later split, so the plugin turns them back into the close as traded:
    with `sdk.AsTraded` it multiplies each close by New/Old of every split dated after it (splits dated after the
    last close too), then rounds to at most 8 decimals, as Grodt stores. For example, on NVIDIA 2024-06-07 Yahoo
    says 120.888, and the plugin answers 1208.88 after the 10:1 split on 2024-06-10.
  - It reports the splits dated from the day asked for on (all of them when asked for all), whatever their ratio,
    such as 1281:1000. A split whose numerator or denominator is missing or not above 0 is skipped.
  - Known limit: a price that arrives before Yahoo lists the split is of the new scale, while Grodt does not know
    the split until the next run.

### The tables

Both tables are small and explicit. Anything not in them is not found and not served.

| Yahoo's exchange | MIC | Suffix | Exchange |
|---|---|---|---|
| `GER` | `XETR` | `.DE` | XETRA |
| `FRA` | `XFRA` | `.F` | Frankfurt |
| `LSE` | `XLON` | `.L` | London (prices in `GBp` are turned into `GBP`) |
| `AMS` | `XAMS` | `.AS` | Euronext Amsterdam |
| `PAR` | `XPAR` | `.PA` | Euronext Paris |
| `MIL` | `XMIL` | `.MI` | Borsa Italiana, Milan |
| `EBS` | `XSWX` | `.SW` | SIX Swiss Exchange |
| `NYQ` | `XNYS` | none | NYSE |
| `PCX` | `ARCX` | none | NYSE Arca |
| `NMS`, `NGM`, `NCM` | `XNAS` | none | NASDAQ (Global Select, Global Market, Capital Market) |

`GER`, `LSE`, `AMS`, `MIL` and `EBS` were seen in Yahoo's answers on 2026-11-21. The others are Yahoo's usual codes for
those exchanges, but they were not checked live.

### Limits, throttling, cookies

- The manifest declares the provider `yahoo` with **30 requests a minute and 2,000 a day**. Yahoo publishes no
  limit, so these are deliberately low guesses, about one request every two seconds on average. They still fit
  Grodt's use: a search costs 2 requests, a nightly price run costs 2 per equity (Code and
  History). Any user can change both limits on the Plugins page.
- Before every request the plugin takes a token (`Call.Limit("yahoo").Take()`). When the limit refuses one, or Yahoo
  answers `429 Too Many Requests`, History returns `sdk.Throttled(retryAt, reason)`. Grodt's prices job then waits
  and asks again for the same equity. `retryAt` is Yahoo's `Retry-After` when it sends one, else an hour later.
  Search and Code have no "not ready" answer in the protocol, so they return the same error. On that error, Grodt's
  search asks the next provider, and the prices job counts it as a failure and retries with its backoff.
- No cookie or crumb is needed for search, spark and chart (checked 2026-11-21). The plugin sends the User-Agent
  `grodt-plugin-yahoo/1`. A full browser User-Agent without Yahoo's cookies was answered 429 at once. If Yahoo
  starts to ask for a crumb, it shows up as errors from every request.

## Development

The SDK `github.com/grodt-app/grodt/sdk` lives in the `sdk/` folder of the `grodt-app/grodt` repository. This plugin
needs SDK v1 and plugin API 2 (`apiVersion` 2 in `manifest.json`). `go.mod` requires it by its tag (`v1.0.0`, tag
`sdk/v1.0.0`). Until that tag exists, or to build against an SDK you are changing, use a **Go workspace that is not
committed** (`go.work` is in `.gitignore`):

```sh
cat > go.work <<'EOF'
go 1.27.5

use .

replace github.com/grodt-app/grodt/sdk => /path/to/grodt/sdk
EOF
```

`go.mod` therefore never carries a `replace`, and nothing has to be taken out before a release. (`use /path/to/sdk`
does not work in place of the `replace`: Go still looks for the tag.) Without a `go.work` file, Go fetches the SDK by
its tag.

Checks, all run on your machine before you push:

```sh
gofmt -l .                  # prints nothing
go vet ./...
go test ./...               # against the recorded responses in testdata/
go tool grodt-plugin build . # bin/linux-arm64, bin/linux-amd64, bin/darwin-arm64
```

The tests use responses recorded from Yahoo on 2026-11-21: search, spark and chart, a London listing in pence, an
unknown symbol, a weekend request, and a 429. Each file is stored as Yahoo sent it.

### The live check, by hand

Once before each release, and whenever Yahoo seems to have changed:

```sh
YAHOO_LIVE=1 go test -run Live -v ./...
```

It sends five real requests. It searches for VWCE and expects `VWCE` on `XETR` in `EUR` with the symbol `VWCE.DE`.
It checks the code of that equity. Then it fetches its last two weeks of closes and logs them. It also asks NVDA from
2024-06-03 and expects 2024-06-07 to be 1208.88 and the 10:1 split on 2024-06-10, logging both. On 2026-11-21 it found
VWCE on XETR, XMIL and XAMS, and closes up to 2026-11-20 (159.34). Never run it in a loop.

## Release

1. In `grodt`, tag the SDK if its tag does not exist yet, for example `git tag sdk/v1.0.0 && git push origin sdk/v1.0.0`.
2. Here, ignoring any `go.work`: `GOWORK=off go get github.com/grodt-app/grodt/sdk@v1.0.0 && GOWORK=off go mod tidy`.
   This sets the required version and writes the SDK's checksums into `go.sum`. Commit both files.
3. Set `version` in `manifest.json` to the new version, for example `0.1.0`, and commit.
4. Add a section `## X.Y.Z` to `CHANGELOG.md` with what changed, and commit: the release workflow fails without it.
5. Tag and push: `git tag v0.1.0 && git push origin v0.1.0`.

The workflow `release.yml` checks that the tag is `v` plus the manifest's version. It runs vet and the tests, builds
the three binaries with `go tool grodt-plugin build .`, and attaches `yahoo-v0.1.0.tar.gz` (the folder `yahoo/` with
`manifest.json` and `bin/`) to the release. The workflow `ci.yml` runs the same checks on every
push and pull request to `main` and on demand.

## License

MIT: see [LICENSE](LICENSE).
