package discord

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/bwmarrin/discordgo"

	"github.com/Naturalist-Bots/naturalist-bots/internal/sink"
)

func restErr(status, code int) error {
	return &discordgo.RESTError{
		Response: &http.Response{StatusCode: status},
		Message:  &discordgo.APIErrorMessage{Code: code, Message: "x"},
	}
}

func TestClassify(t *testing.T) {
	cases := []struct {
		err  error
		want sink.Outcome
	}{
		{nil, sink.OK},
		{errors.New("dial tcp: timeout"), sink.Retryable},
		{restErr(500, 0), sink.Retryable},
		{restErr(502, 0), sink.Retryable},
		{restErr(429, 0), sink.Retryable},
		{restErr(403, CodeMissingAccess), sink.PermanentSubscription},
		{restErr(403, CodeMissingPermissions), sink.PermanentSubscription},
		{restErr(404, CodeUnknownChannel), sink.PermanentSubscription},
		{restErr(400, CodeInvalidFormBody), sink.PermanentMessage},
		{restErr(400, 0), sink.PermanentMessage},
		{restErr(401, 0), sink.Retryable},
	}
	for _, c := range cases {
		if got := Classify(c.err); got != c.want {
			t.Errorf("Classify(%v) = %v, want %v", c.err, got, c.want)
		}
	}
}

type fakeSender struct {
	errs  []error
	calls []*discordgo.MessageEmbed
}

func (f *fakeSender) ChannelMessageSendEmbed(_ string, e *discordgo.MessageEmbed, _ ...discordgo.RequestOption) (*discordgo.Message, error) {
	f.calls = append(f.calls, e)
	i := len(f.calls) - 1
	if i < len(f.errs) {
		return nil, f.errs[i]
	}
	return &discordgo.Message{}, nil
}

func TestPostStopsAfterPermanentSubscriptionError(t *testing.T) {
	fs := &fakeSender{errs: []error{nil, restErr(400, CodeInvalidFormBody), restErr(403, CodeMissingPermissions)}}
	s := New(fs)
	msgs := []sink.Message{{Title: "a"}, {Title: "b"}, {Title: "c"}, {Title: "d"}}
	res := s.Post(context.Background(), sink.Target{ChannelID: "1"}, msgs)
	want := []sink.Outcome{sink.OK, sink.PermanentMessage, sink.PermanentSubscription, sink.Skipped}
	for i := range want {
		if res[i].Outcome != want[i] {
			t.Fatalf("res[%d] = %v, want %v", i, res[i].Outcome, want[i])
		}
	}
	if len(fs.calls) != 3 {
		t.Fatalf("should not send after a permanent subscription error: %d calls", len(fs.calls))
	}
	if res[2].Err.Error() != "the bot lacks permission to post in the channel" {
		t.Fatalf("readable reason: %v", res[2].Err)
	}
	var re *discordgo.RESTError
	if !errors.As(res[2].Err, &re) {
		t.Fatal("underlying error should unwrap")
	}
}

func TestEmbedSanitises(t *testing.T) {
	e := Embed(sink.Message{Title: "t", Fields: []sink.Field{{Name: "Observer", Value: ""}}, ImageURL: "https://x/y.jpg"})
	if e.Fields[0].Value != sink.EmptyValue || e.Image == nil {
		t.Fatalf("%+v", e)
	}
}
