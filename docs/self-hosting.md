# Self-hosting

The bot is one binary (or container) with a SQLite database. It needs outbound HTTPS
only: no inbound ports, no web server.

You'll need:

- a Discord application and bot token: see [discord-setup.md](discord-setup.md)
- an [eBird API key](https://ebird.org/api/keygen) (or set `ebird.api_key: ""` for an
  iNaturalist-only bot)
- somewhere to run a container with about 256 MB of memory

## Configuration

Copy [`config.example.yaml`](../config.example.yaml). Every value has a default, and these
environment variables override the file:

| Variable | Overrides |
| --- | --- |
| `NB_CONFIG` | path to the config file |
| `NB_DISCORD_TOKEN` | the bot token (read via the default `discord.token: env:NB_DISCORD_TOKEN`) |
| `NB_EBIRD_API_KEY` | the eBird key (read via the default `ebird.api_key: env:NB_EBIRD_API_KEY`) |
| `NB_DISCORD_TOKEN_REF`, `NB_EBIRD_API_KEY_REF` | the secret references themselves |
| `NB_STORE_PATH` | `store.path` |
| `NB_HOME_GUILD_ID` | `discord.home_guild_id` |
| `NB_REQUEST_ACCESS_URL` | `discord.request_access_url` |
| `NB_HEARTBEAT_URL` | `heartbeat.url` |
| `NB_POLL_INTERVAL` | `poll.interval` |
| `NB_DEFAULT_GUILD_CAP` | `default_guild_cap` |
| `NB_LOG_FORMAT` | `log_format` (`text` or `json`) |

Secrets are never written in the config file. A secret setting is a reference:

- `env:NAME` reads an environment variable.
- `gcpsm:projects/PROJECT/secrets/NAME[/versions/VERSION]` reads Google Secret Manager
  (version defaults to `latest`) using the machine's default credentials.

On other clouds, put secrets in environment variables with your platform's tooling
(for example ECS task secrets or a systemd `EnvironmentFile`).

### Enabling servers

The bot only works in servers on its allowlist. Set `discord.home_guild_id` to your own
server: `/admin` is registered there, for members of the application's Discord Developer
Team (or its owner). Then `/admin allow guild:<server id>` enables a server, including
your own.

## Docker Compose (any host)

[`deploy/docker-compose.yml`](../deploy/docker-compose.yml) runs the bot with a
[Litestream](https://litestream.io) sidecar that backs the database up to object storage
continuously and restores it automatically on a fresh machine.

```sh
cd deploy
cp ../config.example.yaml config.yaml          # set home_guild_id, request_access_url
cp litestream.example.yml litestream.yml       # set your bucket
cat > .env <<'EOF'
NB_DISCORD_TOKEN=...
NB_EBIRD_API_KEY=...
# Litestream credentials, e.g. for S3:
# AWS_ACCESS_KEY_ID=...
# AWS_SECRET_ACCESS_KEY=...
EOF
docker compose up -d
docker compose logs -f bot
```

No bucket? Delete the `restore` and `litestream` services and the `depends_on` blocks.
You can also back up with `naturalist-bots export` (see below).

## Google Cloud free tier

An `e2-micro` VM in `us-central1`, `us-west1` or `us-east1` with a standard persistent
disk is within the [free tier](https://cloud.google.com/free/docs/free-cloud-features#compute),
and so is a small regional Cloud Storage bucket in the same region for Litestream.

The hosted instance uses:

- Container-Optimized OS, with cloud-init writing systemd units for Litestream (restore if
  missing, then replicate) and the bot. `/etc` is reset on every boot on COS, so the units
  are re-applied each boot.
- An ephemeral STANDARD-tier external IP for egress (no Cloud NAT) and a firewall with no
  inbound rules.
- A service account with Secret Manager accessor on just the bot's secrets, log writer,
  and object admin on the backup bucket. The config uses `gcpsm:` references.
- `google-logging-enabled=true` so container logs reach Cloud Logging.
- Deploys that set the image digest in instance metadata and stop/start the VM.

It's ordinary Terraform; the important part is the cloud-init, which looks roughly like this:

```yaml
#cloud-config
write_files:
- path: /etc/systemd/system/litestream.service
  content: |
    [Unit]
    Wants=network-online.target
    After=network-online.target
    [Service]
    ExecStartPre=/usr/bin/docker run --rm -v /mnt/stateful_partition/nb:/data -v /etc/litestream.yml:/etc/litestream.yml litestream/litestream:0.3.13 restore -if-db-not-exists -if-replica-exists /data/naturalist-bots.db
    ExecStart=/usr/bin/docker run --rm --name litestream -m 128m -v /mnt/stateful_partition/nb:/data -v /etc/litestream.yml:/etc/litestream.yml litestream/litestream:0.3.13 replicate
    Restart=always
- path: /etc/systemd/system/naturalist-bots.service
  content: |
    [Unit]
    Requires=litestream.service
    After=litestream.service
    [Service]
    ExecStart=/usr/bin/docker run --rm --name nb -m 256m -v /mnt/stateful_partition/nb:/data -v /etc/nb:/etc/nb ghcr.io/naturalist-bots/naturalist-bots@DIGEST run --config /etc/nb/config.yaml
    Restart=always
```

## Other clouds

AWS has no permanent free compute tier, so expect about $3–5 a month for a Lightsail
instance or a `t4g.nano` (the image is multi-arch, so Graviton works) running the
Compose setup above with an S3 bucket for Litestream.

## Operations

```sh
naturalist-bots poll-once --dry-run                     # preview what would post, writes nothing
naturalist-bots poll-once --dry-run --subscriptions subs.yaml   # preview a file of subscriptions
naturalist-bots export > subscriptions.yaml            # back up subscriptions and the allowlist
naturalist-bots import subscriptions.yaml --dry-run    # show what an import would change
naturalist-bots import subscriptions.yaml              # upsert; new subscriptions are baselined first
naturalist-bots import subscriptions.yaml --prune --yes  # also delete subscriptions not in the file
```

`import` matches subscriptions by channel, feed type and query. It keeps "already posted"
history, so importing never re-posts old sightings.

For monitoring, set `heartbeat.url` to a dead-man's-switch service (such as
healthchecks.io). It's pinged after every completed poll, so a missed ping means the bot
is down or stuck. Individual subscription problems show in `/list` and `/admin status`
and in the logs.
