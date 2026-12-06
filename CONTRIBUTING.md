# Contributing

Thanks for helping! Issues and pull requests are welcome.

## Development

You need Go (see `go.mod` for the version). No other services are required to run the tests.

```sh
go test -race ./...
go vet ./...
gofmt -l .        # should print nothing
```

Tests never call eBird, iNaturalist or Discord: HTTP sources are tested against
`httptest` fixtures in `testdata/`, and the Discord side against fakes.

To see real output without posting anything, use a dry run with your own eBird key:

```sh
export NB_EBIRD_API_KEY=...
go run ./cmd/naturalist-bots poll-once --dry-run --subscriptions subscriptions.example.yaml
```

### Golden files

Embed formatting is pinned by golden files (`*.golden.json`). If you change formatting on
purpose, regenerate them and review the diff:

```sh
go test ./internal/source/... -update
```

## Regional ignore lists

`lists/ebird/<region>.txt` holds eBird common names to skip for a region's notable feed,
one per line (blank lines and `#` comments are ignored). The file name is the region code
in lower case: `us-wi.txt` for Wisconsin. Subscriptions in that region use it by default.

- Use current eBird common names exactly. Matching ignores case and anything in
  parentheses, so `Mallard` also covers `Mallard (Domestic type)`.
- A weekly workflow checks every entry against the eBird taxonomy and opens an issue for
  names it doesn't recognise (usually renames after a taxonomy update). It reads the
  `EBIRD_API_KEY` repository secret, which is the **same key the hosted instance uses**.
  If you rotate the hosted bot's key, update this secret too, or the check fails. If the
  secret might have leaked, rotate the key, which also changes it for the hosted bot.
- Lists are compiled into the binary, so a change reaches a running bot with the next release.

## Architecture

See [docs/architecture.md](docs/architecture.md). In short: sources fetch observations,
the engine filters out what each subscription has already seen or ignores, and sinks post
messages. All persistent state is in a small key-value store (SQLite by default).

## Pull requests

- Keep changes focused, with tests.
- Run the commands above before pushing; CI runs the same checks plus golangci-lint.
- By contributing you agree your work is released under the MIT license.
