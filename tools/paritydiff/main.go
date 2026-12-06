// Command paritydiff compares the notable alerts two bots posted to two Discord channels
// over a time window, in both directions, and prints a Markdown report. It exits 1 if
// there are differences other than the intended ones (see docs in the infra repo's cutover
// runbook): overflow summaries, Yes/No instead of True/False, "—" for empty fields and
// truncation.
//
//	OLD_DISCORD_TOKEN=... NEW_DISCORD_TOKEN=... go run ./tools/paritydiff \
//	  -old-channel 1136054663674867912 -new-channel 1287747875731669024 -since 24h
//
// Each token only needs View Channel and Read Message History in its channel. Instead of
// fetching, -old-file and -new-file read saved JSON arrays of Discord messages.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

func main() {
	oldCh := flag.String("old-channel", "", "channel the old bot posts to")
	newCh := flag.String("new-channel", "", "channel the new bot posts to")
	oldFile := flag.String("old-file", "", "read the old channel's messages from this JSON file")
	newFile := flag.String("new-file", "", "read the new channel's messages from this JSON file")
	oldAuthor := flag.String("old-author", "", "only count messages from this user ID (default: any bot)")
	newAuthor := flag.String("new-author", "", "only count messages from this user ID (default: any bot)")
	since := flag.String("since", "24h", "window start: RFC 3339 time, or a duration back from -until")
	until := flag.String("until", "", "window end: RFC 3339 time (default: now minus -slack)")
	slack := flag.Duration("slack", 2*time.Hour, "extra history fetched on either side so poll phases don't show as differences")
	flag.Parse()

	end := time.Now().Add(-*slack)
	if *until != "" {
		t, err := time.Parse(time.RFC3339, *until)
		if err != nil {
			fail(err)
		}
		end = t
	}
	start, err := parseSince(*since, end)
	if err != nil {
		fail(err)
	}
	o := Options{Since: start, Until: end, SummarySlack: *slack}

	oldMsgs, err := load(*oldFile, *oldCh, os.Getenv("OLD_DISCORD_TOKEN"), start.Add(-*slack))
	if err != nil {
		fail(fmt.Errorf("old channel: %w", err))
	}
	newMsgs, err := load(*newFile, *newCh, os.Getenv("NEW_DISCORD_TOKEN"), start.Add(-*slack))
	if err != nil {
		fail(fmt.Errorf("new channel: %w", err))
	}
	oldP, newP := Parse(oldMsgs, authors(*oldAuthor)), Parse(newMsgs, authors(*newAuthor))
	for _, c := range []struct {
		name string
		p    Parsed
	}{{"old", oldP}, {"new", newP}} {
		if c.p.Blank > 0 && len(c.p.Alerts) == 0 {
			fail(fmt.Errorf("%s channel: %d bot messages came back blank and none parsed; the reading "+
				"app needs the Message Content intent (Developer Portal > Bot > Privileged Gateway Intents)",
				c.name, c.p.Blank))
		}
	}
	r := Compare(oldP, newP, o)
	r.WriteMarkdown(os.Stdout, o)
	if !r.OK() {
		os.Exit(1)
	}
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, err)
	os.Exit(2)
}

func authors(id string) map[string]bool {
	if id == "" {
		return nil
	}
	return map[string]bool{id: true}
}

func parseSince(s string, end time.Time) (time.Time, error) {
	if d, err := time.ParseDuration(s); err == nil {
		return end.Add(-d), nil
	}
	return time.Parse(time.RFC3339, s)
}

func load(file, channel, token string, after time.Time) ([]Message, error) {
	if file != "" {
		b, err := os.ReadFile(file)
		if err != nil {
			return nil, err
		}
		var msgs []Message
		return msgs, json.Unmarshal(b, &msgs)
	}
	if channel == "" || token == "" {
		return nil, fmt.Errorf("need a file, or a channel ID and token")
	}
	return fetch(channel, token, after)
}

// discordEpoch is the start of Discord snowflake time, in ms.
const discordEpoch = 1420070400000

func snowflake(t time.Time) string {
	return strconv.FormatInt((t.UnixMilli()-discordEpoch)<<22, 10)
}

// fetch pages forward through a channel's messages from after until now.
func fetch(channel, token string, after time.Time) ([]Message, error) {
	var all []Message
	cursor := snowflake(after)
	client := &http.Client{Timeout: 30 * time.Second}
	for {
		u := fmt.Sprintf("https://discord.com/api/v10/channels/%s/messages?limit=100&after=%s",
			url.PathEscape(channel), cursor)
		req, _ := http.NewRequest(http.MethodGet, u, nil)
		req.Header.Set("Authorization", "Bot "+strings.TrimSpace(token))
		req.Header.Set("User-Agent", "DiscordBot (https://github.com/Naturalist-Bots/naturalist-bots, paritydiff)")
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			return nil, err
		}
		if resp.StatusCode == http.StatusTooManyRequests {
			var rl struct {
				RetryAfter float64 `json:"retry_after"`
			}
			_ = json.Unmarshal(body, &rl)
			time.Sleep(time.Duration((rl.RetryAfter + 0.1) * float64(time.Second)))
			continue
		}
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("GET messages: %s: %s", resp.Status, body)
		}
		var page []Message
		if err := json.Unmarshal(body, &page); err != nil {
			return nil, err
		}
		if len(page) == 0 {
			return all, nil
		}
		// With after=, Discord returns the newest-first slice just after the cursor.
		newest := page[0].ID
		for _, m := range page {
			if idLess(newest, m.ID) {
				newest = m.ID
			}
		}
		all = append(all, page...)
		cursor = newest
		if len(page) < 100 {
			return all, nil
		}
	}
}

func idLess(a, b string) bool {
	x, _ := strconv.ParseUint(a, 10, 64)
	y, _ := strconv.ParseUint(b, 10, 64)
	return x < y
}
