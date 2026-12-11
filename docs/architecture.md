# Architecture

One always-on process does two things: it answers Discord interactions over the gateway,
and it polls sources on a timer.

```
cmd/naturalist-bots      CLI: run | poll-once | import | export | version
internal/discordbot      gateway session, slash commands, autocomplete, allowlist, /admin, guild events
internal/engine          the poll loop
internal/source          Source interface; ebird/ (notable, checklists), inat/
internal/sink            Sink interface and Message type; discord/ (REST), stdout/ (dry runs)
internal/subs            subscriptions and the allowlist; the only writer of their keys
internal/store           key-value Store interface; sqlite/, memory/
internal/ignorelist      embedded regional lists and matching
internal/portable        YAML import/export
internal/config, secrets runtime config and secret references
lists/ebird/*.txt        regional ignore lists (compiled in)
```

## Poll loop

Every interval (default one hour, configurable per source type) the engine:

1. Loads **active** subscriptions in **allowlisted** servers.
2. Groups them by source type and canonical query, and fetches each group once. A failing
   group is logged and skipped; the others carry on.
3. For each subscription in the group:
   - If it has never been **baselined**, records everything fetched as seen and posts
     nothing.
   - Otherwise drops ignored species and anything already seen, formats the rest, and
     posts up to 25 messages plus one "…and N more" summary.
   - Marks items seen only after they're posted successfully.
4. Advances shared cursors (iNaturalist) once every subscription on the query has posted
   successfully or been paused.
5. Pings the optional heartbeat URL.

### Baselining

Any subscription that becomes active is baselined before it can post: new subscriptions
(from `/subscribe` or `import`), resumed ones, those in a newly allowed server, and those
resumed after the bot is re-invited. `/subscribe`, `/admin allow` and re-invites baseline
immediately; anything else is baselined on the next poll. This is what prevents floods
after imports, restarts and outages.

### eBird rate limits

eBird allows 25 requests per 5 seconds and 500 per hour for each API key. Listing a
county's checklists is one request, but each checklist's details are another, so those are
fetched only for checklists about to be posted: none when baselining, and at most the
per-poll post limit after that. All eBird feeds share one client, which sends at most four
requests a second and waits and retries briefly after a 429. Anything that still fails is
retried at the next poll. Checklist feeds are polled last, so they can't hold up rare-bird
alerts.

### Send errors

The Discord sink classifies every failed post:

| Kind | Examples | Effect |
| --- | --- | --- |
| retryable | 5xx, 429, network errors | item stays unseen and is retried next poll; after 24 hours of failures the subscription pauses |
| permanent for the subscription | Missing Access, Missing Permissions, Unknown Channel | the subscription pauses with the reason |
| permanent for the message | Invalid Form Body | the message is dropped and the item marked seen, so it can't block anything |

### Cursors

iNaturalist results are paged by increasing observation ID. Each query has a cursor that
**trails by one poll**: a poll fetches IDs above the maximum from two polls ago, so an
observation that wasn't verifiable yet when first seen (for example, its photo was still
uploading) gets a second chance. Seen keys absorb the overlap. At most five pages are read
per poll; anything beyond is summarised and skipped.

## Storage

All state lives in a small key-value store with TTLs:

| Key | Value |
| --- | --- |
| `sub/{id}` | subscription |
| `guild/{id}` | allowlist entry |
| `seen/{subId}/{key}` | "already posted", expires after 7 days |
| `cursor/{query}` | iNat cursor |
| `cache/...` | eBird taxonomy (30 days), checklist details (3 days) |

The SQLite implementation is one table in WAL mode with a single connection. `internal/subs`
serialises every change to subscriptions and allowlist entries behind a mutex and uses
read-modify-write updates, so a command and the poll loop can't overwrite each other, and
a subscription deleted mid-poll is never recreated.

Another backend (Firestore, DynamoDB…) only needs to implement `store.Store`; the
conformance tests in `internal/store/storetest` define the expected behaviour.

## Adding a source

Implement `source.Source` (`Type`, `Fetch`, `Format`, `Summary`), plus `source.Validator` to
check queries at `/subscribe`, and `source.Cursored` if results are paged by ID. Register it
in `cmd/naturalist-bots/wiring.go` and add a `/subscribe` subcommand in
`internal/discordbot/commands.go`.
