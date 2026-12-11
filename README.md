# Naturalist Bots

A Discord bot that posts wildlife sightings to your server:

- **eBird notable sightings** for a state, county, hotspot or country: the rare-bird
  alerts eBird flags as notable, minus species on a regional ignore list.
- **eBird checklists**: every new checklist for a county or hotspot.
- **iNaturalist observations** for a place or project, optionally limited to a taxon,
  with photos.

Server admins set it up with slash commands. It's cheap to run (a free-tier VM is
plenty) and easy to self-host. A hosted instance is available on request.

<img src="docs/images/ebird-notable.png" width="440" alt="A rare-bird alert in Discord: Surf Scoter, St. Charles County, with the observer, location, date, whether it's confirmed, and a link to the eBird checklist">

*A rare-bird alert. The observer's name and checklist number are hidden here; real posts show them.*

<img src="docs/images/ebird-checklist.png" width="320" alt="A new eBird checklist in Discord: Montrose Point Bird Sanctuary, with every species and count, the observer, date and time, duration, whether it's complete, and the number of species">
<img src="docs/images/inat-observation.png" width="400" alt="An iNaturalist observation in Discord: Snow Goose at Winnemac Park, Chicago, with the observer, date observed, quality grade, the photo and its licence">

*A new checklist and an iNaturalist observation. Observer names and the photo are hidden here; real posts show them, with the photo's credit and licence.*

## Using the hosted bot

The hosted bot appears in Discord as **Naturalist Observations**.

1. [Invite the bot](https://discord.com/oauth2/authorize?client_id=1224898395253244014).
   It needs **View Channel**, **Send Messages** and **Embed Links** in the channels it
   posts to.
2. [Request access](../../issues/new?template=request-hosted-access.yml) for your server.
   Until it's enabled, commands reply with a link back here. The hosted instance is for
   **non-commercial** servers only: not run by or for a for-profit business, and not used to
   raise revenue (see [Data sources and terms](#data-sources-and-terms)).
3. In the channel where you want posts, run `/subscribe`.

### Commands

You need the **Manage Channels** permission. Replies are only visible to you.

| Command | What it does |
| --- | --- |
| `/subscribe ebird-notable region:US-IL [ignore-list:]` | Notable sightings. `region` is a country (`US`), state (`US-IL`), county (`US-IL-031`) or hotspot (`L123456`). The ignore list defaults to your state's list if there is one. |
| `/subscribe ebird-checklists location:US-IL-031` | Every new checklist for a county or hotspot. |
| `/subscribe inat place:35 taxon:3` | iNaturalist observations for a place and/or project (`project:`), optionally limited to a taxon. Big places need a taxon, and very busy feeds are refused. |
| `/list` | This server's subscriptions and whether they're healthy. |
| `/unsubscribe id:` | Remove a subscription (start typing to pick one). |
| `/ignore add\|remove\|show subscription: species:` | Skip a species, or post one that's on the regional list. |

When you subscribe, current results are recorded so only **new** sightings are posted;
you won't get a flood. Running `/subscribe` again with the same feed in the same channel
updates it (or resumes it if it was paused) rather than adding a duplicate.

If the bot loses permission to post in a channel, that subscription pauses. Fix the
permissions and run `/subscribe` again to resume it.

## Self-hosting

See [docs/self-hosting.md](docs/self-hosting.md) for Docker Compose (any host) and a
Google Cloud free-tier VM, and [docs/discord-setup.md](docs/discord-setup.md) to create
your own Discord application. You'll need an [eBird API key](https://ebird.org/api/keygen).

Images are published to `ghcr.io/naturalist-bots/naturalist-bots` for amd64 and arm64.

## Data sources and terms

- **eBird**: data from [eBird](https://ebird.org), the Cornell Lab of Ornithology. Use of the
  eBird API is subject to the [eBird API Terms of Use](https://www.birds.cornell.edu/home/ebird-api-terms-of-use/):
  non-commercial use only, with attribution and links back to eBird (every post is labelled
  "Data: eBird.org" and links to the checklist). Commercial use (by or for a for-profit
  business, or by a non-profit to raise revenue) needs written permission from the Cornell
  Lab, so the hosted instance is only enabled for non-commercial servers. If you self-host,
  use your own API key and keep to the same terms.
- **iNaturalist**: data from [iNaturalist](https://www.inaturalist.org). The bot follows the
  [API recommended practices](https://www.inaturalist.org/pages/api+recommended+practices):
  a descriptive User-Agent, no more than one request per second, 200 results per page, and
  paging by `id_above`. Photos remain under their owners' licenses: each post carries the
  photo's credit and license and links back to the observation.

Naturalist Bots is an independent project. It isn't affiliated with or endorsed by the
Cornell Lab of Ornithology, eBird or iNaturalist.

See [PRIVACY.md](PRIVACY.md) for what the bot stores.

## Contributing

Bug reports, regional ignore lists and pull requests are welcome: see
[CONTRIBUTING.md](CONTRIBUTING.md) and [docs/architecture.md](docs/architecture.md).

This project grew out of the eBird Rarities Bot for the Birding Illinois Discord.

## Maintainers

- [@mdjnewman](https://github.com/mdjnewman)

To reach a maintainer about your server's data or the hosted instance, open an issue
(don't include anything private). For security problems, see [SECURITY.md](SECURITY.md).

## License

[MIT](LICENSE)
