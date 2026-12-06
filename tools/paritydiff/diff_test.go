package main

import (
	"strings"
	"testing"
	"time"
)

func notable(id, ts, title, date, observer, loc, confirmed, url string) Message {
	return Message{ID: id, Timestamp: ts, Author: Author{ID: "bot", Bot: true}, Embeds: []Embed{{
		Title: title, Color: notableColor,
		Fields: []Field{
			{Name: "Observer", Value: observer},
			{Name: "Location", Value: loc},
			{Name: "Date", Value: date},
			{Name: "Confirmed?", Value: confirmed},
			{Name: "Check it out on eBird", Value: url},
		},
	}}}
}

func window() Options {
	return Options{
		Since:        time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC),
		Until:        time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC),
		SummarySlack: 2 * time.Hour,
	}
}

func TestCompareMatchesAcrossFormats(t *testing.T) {
	old := Parse([]Message{
		notable("1", "2026-12-06T20:27:00Z", "Limpkin | McHenry County", "2026-12-06 13:10", "A B", "Pond", "False", "https://ebird.org/checklist/S1"),
		notable("2", "2026-12-06T20:27:01Z", "Black Vulture | Montgomery County", "2026-12-06", "C D", "", "True", "https://ebird.org/checklist/S2"),
	}, nil)
	nu := Parse([]Message{
		notable("3", "2026-12-06T20:55:00Z", "Limpkin | McHenry County", "2026-12-06 13:10", "A B", "Pond", "No", "https://ebird.org/checklist/S1"),
		notable("4", "2026-12-06T20:55:01Z", "Black Vulture | Montgomery County", "2026-12-06", "C D", "—", "Yes", "https://ebird.org/checklist/S2"),
	}, nil)
	r := Compare(old, nu, window())
	if !r.OK() || r.Matched != 2 {
		t.Fatalf("want 2 clean matches, got %+v", r)
	}
}

func TestCompareBothDirections(t *testing.T) {
	old := Parse([]Message{
		notable("1", "2026-12-06T10:00:00Z", "Limpkin | McHenry County", "2026-12-06", "A", "L", "False", "u1"),
	}, nil)
	nu := Parse([]Message{
		notable("2", "2026-12-06T10:30:00Z", "Snowy Owl | Cook County", "2026-12-06", "B", "L", "No", "u2"),
	}, nil)
	r := Compare(old, nu, window())
	if r.OK() || len(r.MissingInNew) != 1 || len(r.MissingInOld) != 1 {
		t.Fatalf("got %+v", r)
	}
}

func TestSummaryExplainsMissingAlert(t *testing.T) {
	old := Parse([]Message{
		notable("1", "2026-12-06T10:00:00Z", "Limpkin | McHenry County", "2026-12-06", "A", "L", "False", "u1"),
	}, nil)
	nu := Parse([]Message{{ID: "2", Timestamp: "2026-12-06T10:40:00Z", Author: Author{ID: "bot", Bot: true},
		Embeds: []Embed{{Title: "…and 3 more notable sightings", Color: notableColor, Description: "Limpkin, Snowy Owl, plus 1 not fetched this time"}}}}, nil)
	r := Compare(old, nu, window())
	if !r.OK() || len(r.CoveredBySummary) != 1 {
		t.Fatalf("got %+v", r)
	}
}

func TestDifferentChecklistIsInformational(t *testing.T) {
	old := Parse([]Message{notable("1", "2026-12-06T10:00:00Z", "Limpkin | McHenry County", "2026-12-06", "A", "L", "False", "u1")}, nil)
	nu := Parse([]Message{notable("2", "2026-12-06T10:30:00Z", "Limpkin | McHenry County", "2026-12-06", "B", "M", "No", "u2")}, nil)
	r := Compare(old, nu, window())
	if !r.OK() || len(r.OtherChecklist) != 1 {
		t.Fatalf("got %+v", r)
	}
}

func TestFieldDiffOnSameChecklist(t *testing.T) {
	old := Parse([]Message{notable("1", "2026-12-06T10:00:00Z", "Limpkin | McHenry County", "2026-12-06", "A", "L", "True", "u1")}, nil)
	nu := Parse([]Message{notable("2", "2026-12-06T10:30:00Z", "Limpkin | McHenry County", "2026-12-06", "A", "L", "No", "u1")}, nil)
	r := Compare(old, nu, window())
	if r.OK() || len(r.FieldDiffs) != 1 || !strings.Contains(r.FieldDiffs[0], "Confirmed?") {
		t.Fatalf("got %+v", r)
	}
}

func TestOutsideWindowIgnoredButStillMatches(t *testing.T) {
	// The old bot posted just before the window; the new bot inside it. Not a difference.
	old := Parse([]Message{notable("1", "2026-12-05T23:50:00Z", "Limpkin | McHenry County", "2026-12-05", "A", "L", "False", "u1")}, nil)
	nu := Parse([]Message{notable("2", "2026-12-06T00:20:00Z", "Limpkin | McHenry County", "2026-12-05", "A", "L", "No", "u1")}, nil)
	r := Compare(old, nu, window())
	if !r.OK() || r.NewCount != 1 || r.OldCount != 0 {
		t.Fatalf("got %+v", r)
	}
}

func TestDuplicatesAndAuthorFilter(t *testing.T) {
	msgs := []Message{
		notable("1", "2026-12-06T10:00:00Z", "Limpkin | McHenry County", "2026-12-06", "A", "L", "False", "u1"),
		notable("2", "2026-12-06T12:00:00Z", "Limpkin | McHenry County", "2026-12-06", "A", "L", "False", "u1"),
	}
	human := notable("3", "2026-12-06T12:00:00Z", "Snowy Owl | Cook County", "2026-12-06", "A", "L", "False", "u3")
	human.Author = Author{ID: "person"}
	msgs = append(msgs, human)
	p := Parse(msgs, nil)
	if len(p.Alerts) != 2 {
		t.Fatalf("human post should be skipped: %+v", p.Alerts)
	}
	r := Compare(p, p, window())
	if len(r.DuplicatesOld) != 1 || r.Matched != 1 {
		t.Fatalf("got %+v", r)
	}
}

func TestBlankMessagesCounted(t *testing.T) {
	p := Parse([]Message{{ID: "1", Timestamp: "2026-12-06T20:27:45Z", Author: Author{ID: "bot", Bot: true}}}, nil)
	if p.Blank != 1 || len(p.Alerts) != 0 {
		t.Fatalf("got %+v", p)
	}
}
