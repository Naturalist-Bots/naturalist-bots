package sink

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSanitizeEmptyAndLimits(t *testing.T) {
	m := Sanitize(Message{
		Title:       strings.Repeat("t", 300),
		Description: strings.Repeat("d", 5000),
		Fields: []Field{
			{Name: "Observer", Value: ""},
			{Name: "Location", Value: strings.Repeat("l", 2000)},
		},
	})
	if utf8.RuneCountInString(m.Title) != MaxTitle || !strings.HasSuffix(m.Title, "…") {
		t.Fatalf("title %d", utf8.RuneCountInString(m.Title))
	}
	if m.Fields[0].Value != EmptyValue {
		t.Fatalf("empty value: %q", m.Fields[0].Value)
	}
	if utf8.RuneCountInString(m.Fields[1].Value) != MaxFieldValue {
		t.Fatalf("field value %d", utf8.RuneCountInString(m.Fields[1].Value))
	}
	if total(m) > MaxTotal {
		t.Fatalf("total %d", total(m))
	}
}

func TestSanitizeTotalWithManyFields(t *testing.T) {
	var fields []Field
	for i := 0; i < 30; i++ {
		fields = append(fields, Field{Name: "n", Value: strings.Repeat("v", 1000)})
	}
	m := Sanitize(Message{Title: "x", Fields: fields})
	if len(m.Fields) != MaxFields || total(m) > MaxTotal {
		t.Fatalf("fields %d total %d", len(m.Fields), total(m))
	}
}

func TestTruncateRunes(t *testing.T) {
	if got := Truncate("héllo wörld", 5); got != "héll…" {
		t.Fatalf("got %q", got)
	}
	if got := Truncate("short", 10); got != "short" {
		t.Fatal(got)
	}
}
