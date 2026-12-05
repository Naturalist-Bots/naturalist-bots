# Privacy

This describes what the Naturalist Bots software stores. If you use someone else's
instance (including the hosted one), its operator is responsible for running it as
described here.

## What is stored

- **Server (guild) and channel IDs** for every subscription, and the subscription's
  settings: the source (eBird or iNaturalist), the region, hotspot, place, project or
  taxon, and ignore-list choices.
- **The Discord user ID** of whoever created a subscription, and of the admin who
  enabled a server.
- **Health information** for each subscription: when it last succeeded, recent error
  messages, and whether it's paused and why.
- **"Already posted" keys** so the same sighting isn't posted twice. These are short
  identifiers such as an eBird species code, county code and date, or a checklist or
  observation ID. They expire after 7 days.
- A cached copy of the public eBird taxonomy.

The bot uses only the `Guilds` gateway intent. It does **not** read messages, member
lists or presence, and it stores nothing about server members other than the user IDs
above.

## What is posted

Posts contain public data from eBird and iNaturalist: species, counts, location and
hotspot names, dates, links, photos, and the observer's public display name, exactly
as those services publish them. Observers control what's public through their eBird
and iNaturalist settings.

## Removing your server's data

- **Remove the bot from your server.** Its subscriptions are paused immediately and
  deleted, along with their "already posted" keys, after 30 days. If you re-invite the
  bot within 30 days, they resume.
- **Or ask** the instance operator to delete them sooner. For the hosted instance, open
  an issue (don't include anything private) or contact a maintainer listed in the README.

Backups of the database (for the hosted instance, Litestream replicas in Google Cloud
Storage) keep superseded data for up to 30 days.
