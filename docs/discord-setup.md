# Discord application setup

1. Optional but recommended: create a **Developer Team** at
   <https://discord.com/developers/teams> so more than one person can manage the bot.
   Team members can use `/admin`.
2. Create an application at <https://discord.com/developers/applications> (owned by the
   team, if you made one).
3. **Installation**:
   - Installation contexts: **Guild Install** only. Turn **User Install off**: the bot
     only works in servers.
   - Install link: Discord Provided Link, scopes `bot` and `applications.commands`.
   - Bot permissions: **View Channels**, **Send Messages**, **Embed Links**.
4. **Bot**:
   - Reset the token and store it as a secret (`NB_DISCORD_TOKEN`, or Secret Manager).
   - **Public Bot**: on if other people should be able to invite it (access is still
     controlled by the allowlist), off for a private bot.
   - Privileged Gateway Intents: leave all **off**. The bot only uses the `Guilds` intent.
5. Invite the bot to your home server with the install link, and set
   `discord.home_guild_id` to that server's ID (Developer Mode on → right-click the server
   → Copy Server ID).
6. Start the bot. It registers its commands on startup (global commands can take a few
   minutes to appear the first time). In your home server, run
   `/admin allow guild:<your server id>`, then `/subscribe` in a channel.

## A separate app for testing

To try changes without touching your production bot, create a second application the same
way, with **Public Bot** off, and invite it only to a test server. Run it with its own
token and database.

## Channel permissions

The bot needs **View Channel**, **Send Messages** and **Embed Links** in each channel it
posts to. `/subscribe` checks this and refuses with a clear message if one is missing. If
permissions are removed later, the subscription pauses (with the reason shown in `/list`);
fix them and run `/subscribe` again.

## Who can use the commands

- `/subscribe`, `/unsubscribe`, `/list` and `/ignore` default to members with **Manage
  Channels**. Server admins can change this under Server Settings → Integrations; the bot
  also checks Manage Channels itself.
- `/admin` exists only in the home server and only works for members of the
  application's team (or its owner, if there's no team).
