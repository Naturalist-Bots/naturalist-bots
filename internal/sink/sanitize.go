package sink

import (
	"strings"
	"unicode/utf8"
)

// Discord embed limits.
const (
	MaxTitle       = 256
	MaxDescription = 4096
	MaxFieldName   = 256
	MaxFieldValue  = 1024
	MaxFields      = 25
	MaxFooter      = 2048
	MaxTotal       = 6000
	// EmptyValue replaces empty field values (Discord rejects them).
	EmptyValue = "—"
)

// Truncate shortens s to at most max characters (runes), ending with "…" if cut.
func Truncate(s string, max int) string {
	if max <= 0 {
		return ""
	}
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	r := []rune(s)
	return string(r[:max-1]) + "…"
}

func nonEmpty(s string) string {
	if strings.TrimSpace(s) == "" {
		return EmptyValue
	}
	return s
}

// Sanitize fills empty field values with "—" and truncates every part to Discord's
// embed limits, including the 6000-character total, so posts don't fail with 400s.
func Sanitize(m Message) Message {
	out := m
	out.Title = Truncate(m.Title, MaxTitle)
	out.Description = Truncate(m.Description, MaxDescription)
	out.Footer = Truncate(m.Footer, MaxFooter)
	fields := m.Fields
	if len(fields) > MaxFields {
		fields = fields[:MaxFields]
	}
	out.Fields = make([]Field, len(fields))
	for i, f := range fields {
		out.Fields[i] = Field{
			Name:   Truncate(nonEmpty(f.Name), MaxFieldName),
			Value:  Truncate(nonEmpty(f.Value), MaxFieldValue),
			Inline: f.Inline,
		}
	}
	// Enforce the total by trimming the description first, then field values from the end.
	over := total(out) - MaxTotal
	if over > 0 && out.Description != "" {
		n := utf8.RuneCountInString(out.Description)
		keep := n - over
		if keep < 1 {
			keep = 1
		}
		out.Description = Truncate(out.Description, keep)
		over = total(out) - MaxTotal
	}
	for i := len(out.Fields) - 1; over > 0 && i >= 0; i-- {
		n := utf8.RuneCountInString(out.Fields[i].Value)
		keep := n - over
		if keep < 1 {
			keep = 1
		}
		out.Fields[i].Value = Truncate(out.Fields[i].Value, keep)
		over = total(out) - MaxTotal
	}
	return out
}

func total(m Message) int {
	n := utf8.RuneCountInString(m.Title) + utf8.RuneCountInString(m.Description) + utf8.RuneCountInString(m.Footer)
	for _, f := range m.Fields {
		n += utf8.RuneCountInString(f.Name) + utf8.RuneCountInString(f.Value)
	}
	return n
}
