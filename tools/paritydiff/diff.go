package main

import (
	"fmt"
	"io"
	"sort"
	"strings"
	"time"
)

// Message is the part of a Discord message the diff reads.
type Message struct {
	ID        string  `json:"id"`
	Content   string  `json:"content"`
	Timestamp string  `json:"timestamp"`
	Author    Author  `json:"author"`
	Embeds    []Embed `json:"embeds"`
}

// Author is a message's author.
type Author struct {
	ID  string `json:"id"`
	Bot bool   `json:"bot"`
}

// Embed is a Discord embed.
type Embed struct {
	Title       string  `json:"title"`
	Description string  `json:"description"`
	Color       int     `json:"color"`
	Fields      []Field `json:"fields"`
}

// Field is an embed field.
type Field struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// notableColor is the green both bots use for notable embeds.
const notableColor = 0x00ff00

// Alert is one notable embed, keyed the way both bots dedup: title ("ComName | X County")
// plus the observation date. The title carries species and county; the state is the same
// for both channels being compared.
type Alert struct {
	Key       string
	Title     string
	Date      string // observation date, YYYY-MM-DD
	Observer  string
	Location  string
	Confirmed string // normalised to Yes/No
	URL       string
	Posted    time.Time
}

// Summary is a new-bot "…and N more" overflow message.
type Summary struct {
	Names  map[string]bool
	Posted time.Time
}

// Parsed is one channel's alerts and summaries.
type Parsed struct {
	Alerts    []Alert
	Summaries []Summary
	// Blank counts counted messages with no content and no embeds. Discord blanks other
	// users' messages for an app without the Message Content intent, so a channel of blank
	// messages means the reading app can't see the alerts, not that there weren't any.
	Blank int
}

// Parse extracts notable alerts and overflow summaries. Messages from authors not in
// authors (when it is non-empty) are ignored, as are embeds that aren't notable alerts.
func Parse(msgs []Message, authors map[string]bool) Parsed {
	var p Parsed
	for _, m := range msgs {
		if len(authors) > 0 && !authors[m.Author.ID] {
			continue
		}
		if len(authors) == 0 && !m.Author.Bot {
			continue
		}
		posted, _ := time.Parse(time.RFC3339Nano, m.Timestamp)
		if m.Content == "" && len(m.Embeds) == 0 {
			p.Blank++
			continue
		}
		for _, e := range m.Embeds {
			if e.Color != notableColor {
				continue
			}
			if strings.HasPrefix(e.Title, "…and ") {
				p.Summaries = append(p.Summaries, Summary{Names: summaryNames(e.Description), Posted: posted})
				continue
			}
			a := Alert{Title: e.Title, Posted: posted}
			for _, f := range e.Fields {
				switch f.Name {
				case "Observer":
					a.Observer = f.Value
				case "Location":
					a.Location = f.Value
				case "Date":
					a.Date = f.Value
					if len(a.Date) > 10 {
						a.Date = a.Date[:10]
					}
				case "Confirmed?":
					a.Confirmed = yesNo(f.Value)
				case "Check it out on eBird":
					a.URL = f.Value
				}
			}
			if a.Date == "" {
				continue // not a notable alert
			}
			a.Key = a.Title + " @ " + a.Date
			p.Alerts = append(p.Alerts, a)
		}
	}
	return p
}

// yesNo maps Python's True/False (old bot) and Yes/No (new bot) to Yes/No.
func yesNo(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "true", "yes":
		return "Yes"
	case "false", "no":
		return "No"
	}
	return v
}

// summaryNames reads the species names out of a summary description.
func summaryNames(desc string) map[string]bool {
	names := map[string]bool{}
	for _, n := range strings.Split(desc, ", ") {
		n = strings.TrimSpace(n)
		if n == "" || strings.HasPrefix(n, "plus ") {
			continue
		}
		names[n] = true
	}
	return names
}

// species is the common name in a title ("ComName | X County").
func species(title string) string {
	name, _, _ := strings.Cut(title, " | ")
	return name
}

// Options bound the comparison window. Alerts posted in [Since, Until) are checked against
// everything fetched from the other channel, which should be fetched with some slack on
// either side so the two bots' different poll phases don't show up as differences.
type Options struct {
	Since, Until time.Time
	// SummarySlack is how far apart an old-bot alert and a new-bot summary naming its
	// species may be posted for the summary to explain the missing alert.
	SummarySlack time.Duration
}

// Report is the result of a comparison.
type Report struct {
	Matched          int
	MissingInNew     []Alert  // old-bot alerts with no new-bot alert
	CoveredBySummary []Alert  // old-bot alerts named in a new-bot overflow summary instead
	MissingInOld     []Alert  // new-bot alerts with no old-bot alert
	FieldDiffs       []string // same checklist, different fields
	OtherChecklist   []string // matched, but each bot picked a different checklist
	DuplicatesOld    []string
	DuplicatesNew    []string
	OldCount         int
	NewCount         int
}

// OK reports whether every difference is an intended one.
func (r Report) OK() bool {
	return len(r.MissingInNew) == 0 && len(r.MissingInOld) == 0 && len(r.FieldDiffs) == 0
}

func inWindow(t time.Time, o Options) bool {
	return !t.Before(o.Since) && t.Before(o.Until)
}

func index(alerts []Alert) (map[string]Alert, []string) {
	m := map[string]Alert{}
	var dups []string
	for _, a := range alerts {
		if prev, ok := m[a.Key]; ok {
			dups = append(dups, a.Key)
			if prev.Posted.Before(a.Posted) {
				continue
			}
		}
		m[a.Key] = a
	}
	sort.Strings(dups)
	return m, dups
}

// Compare diffs old against new in both directions.
func Compare(old, nu Parsed, o Options) Report {
	var r Report
	oldIdx, oldDups := index(old.Alerts)
	newIdx, newDups := index(nu.Alerts)

	for _, a := range sortedAlerts(oldIdx) {
		if !inWindow(a.Posted, o) {
			continue
		}
		r.OldCount++
		b, ok := newIdx[a.Key]
		if !ok {
			if coveredBySummary(a, nu.Summaries, o.SummarySlack) {
				r.CoveredBySummary = append(r.CoveredBySummary, a)
			} else {
				r.MissingInNew = append(r.MissingInNew, a)
			}
			continue
		}
		r.Matched++
		if a.URL != b.URL {
			// Both bots post the first sighting they see for a species, county and day, but
			// they poll at different times and order results differently, so they can pick
			// different checklists. Worth a look, not a failure.
			r.OtherChecklist = append(r.OtherChecklist, fmt.Sprintf("%s: old %s, new %s", a.Key, a.URL, b.URL))
			continue
		}
		r.FieldDiffs = append(r.FieldDiffs, fieldDiffs(a, b)...)
	}
	for _, b := range sortedAlerts(newIdx) {
		if !inWindow(b.Posted, o) {
			continue
		}
		r.NewCount++
		if _, ok := oldIdx[b.Key]; !ok {
			r.MissingInOld = append(r.MissingInOld, b)
		}
	}
	for _, k := range oldDups {
		if inWindow(oldIdx[k].Posted, o) {
			r.DuplicatesOld = append(r.DuplicatesOld, k)
		}
	}
	for _, k := range newDups {
		if inWindow(newIdx[k].Posted, o) {
			r.DuplicatesNew = append(r.DuplicatesNew, k)
		}
	}
	return r
}

func sortedAlerts(m map[string]Alert) []Alert {
	out := make([]Alert, 0, len(m))
	for _, a := range m {
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].Posted.Equal(out[j].Posted) {
			return out[i].Posted.Before(out[j].Posted)
		}
		return out[i].Key < out[j].Key
	})
	return out
}

func coveredBySummary(a Alert, sums []Summary, slack time.Duration) bool {
	name := species(a.Title)
	for _, s := range sums {
		d := s.Posted.Sub(a.Posted)
		if d < 0 {
			d = -d
		}
		if d <= slack && s.Names[name] {
			return true
		}
	}
	return false
}

// fieldDiffs compares a matched pair that names the same checklist. Empty values become
// "—" and long ones are truncated with "…" in the new bot, which is intended.
func fieldDiffs(a, b Alert) []string {
	var out []string
	cmp := func(name, x, y string) {
		switch {
		case x == y, x == "" && y == "—":
			return
		case strings.HasSuffix(y, "…") && strings.HasPrefix(x, strings.TrimSuffix(y, "…")):
			return
		}
		out = append(out, fmt.Sprintf("%s: %s: old %q, new %q", a.Key, name, x, y))
	}
	cmp("Observer", a.Observer, b.Observer)
	cmp("Location", a.Location, b.Location)
	cmp("Confirmed?", a.Confirmed, b.Confirmed)
	return out
}

// WriteMarkdown prints the report.
func (r Report) WriteMarkdown(w io.Writer, o Options) {
	fmt.Fprintf(w, "# Parity: %s to %s\n\n", o.Since.UTC().Format(time.RFC3339), o.Until.UTC().Format(time.RFC3339))
	verdict := "PASS: every difference is an intended one"
	if !r.OK() {
		verdict = "DIFFERENCES FOUND"
	}
	fmt.Fprintf(w, "**%s**\n\n", verdict)
	fmt.Fprintf(w, "| | Count |\n|---|---|\n")
	fmt.Fprintf(w, "| Old-bot alerts in window | %d |\n", r.OldCount)
	fmt.Fprintf(w, "| New-bot alerts in window | %d |\n", r.NewCount)
	fmt.Fprintf(w, "| Matched | %d |\n", r.Matched)
	fmt.Fprintf(w, "| Missing from new bot | %d |\n", len(r.MissingInNew))
	fmt.Fprintf(w, "| Missing from old bot | %d |\n", len(r.MissingInOld))
	fmt.Fprintf(w, "| Covered by a new-bot overflow summary (intended) | %d |\n", len(r.CoveredBySummary))
	fmt.Fprintf(w, "| Field differences in matched alerts | %d |\n", len(r.FieldDiffs))
	fmt.Fprintf(w, "| Duplicate posts, old bot | %d |\n", len(r.DuplicatesOld))
	fmt.Fprintf(w, "| Duplicate posts, new bot | %d |\n\n", len(r.DuplicatesNew))

	section := func(title string, alerts []Alert) {
		if len(alerts) == 0 {
			return
		}
		fmt.Fprintf(w, "## %s\n\n", title)
		for _, a := range alerts {
			fmt.Fprintf(w, "- %s (posted %s) %s\n", a.Key, a.Posted.UTC().Format("01-02 15:04"), a.URL)
		}
		fmt.Fprintln(w)
	}
	lines := func(title string, ls []string) {
		if len(ls) == 0 {
			return
		}
		fmt.Fprintf(w, "## %s\n\n", title)
		for _, l := range ls {
			fmt.Fprintf(w, "- %s\n", l)
		}
		fmt.Fprintln(w)
	}
	section("Missing from new bot", r.MissingInNew)
	section("Missing from old bot", r.MissingInOld)
	lines("Field differences", r.FieldDiffs)
	lines("Matched, but a different checklist picked (poll timing; check a few)", r.OtherChecklist)
	section("Covered by overflow summary (intended)", r.CoveredBySummary)
	lines("Duplicate posts, old bot (the old bot forgets what it posted when it restarts)", r.DuplicatesOld)
	lines("Duplicate posts, new bot", r.DuplicatesNew)
}
