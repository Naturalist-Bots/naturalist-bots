package main

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Naturalist-Bots/naturalist-bots/internal/config"
	"github.com/Naturalist-Bots/naturalist-bots/internal/model"
	"github.com/Naturalist-Bots/naturalist-bots/internal/secrets"
	"github.com/Naturalist-Bots/naturalist-bots/internal/sink"
	"github.com/Naturalist-Bots/naturalist-bots/internal/source"
	"github.com/Naturalist-Bots/naturalist-bots/internal/store"
)

type fakeSource struct{}

func (fakeSource) Type() string { return "fake" }
func (fakeSource) Fetch(_ context.Context, q model.Query, _ int64) (source.Result, error) {
	return source.Result{Observations: []model.Observation{
		{CommonName: "Snowy Owl", DedupKey: "snoowl1|" + q.Region},
		{CommonName: "Ivory Gull", DedupKey: "ivogul|" + q.Region},
	}}, nil
}
func (fakeSource) Format(o model.Observation) sink.Message {
	return sink.Message{Title: o.CommonName + " | Test County"}
}
func (fakeSource) Summary(names []string, more int) sink.Message {
	return sink.Message{Title: fmt.Sprintf("…and %d more", more)}
}

func testDeps() deps {
	return deps{sources: func(context.Context, config.Config, *secrets.Resolver, store.Store, *slog.Logger) (source.Registry, error) {
		return source.Registry{"fake": fakeSource{}}, nil
	}}
}

func setup(t *testing.T) (dir string, cfgPath string) {
	t.Helper()
	dir = t.TempDir()
	cfgPath = filepath.Join(dir, "config.yaml")
	os.WriteFile(cfgPath, []byte("store:\n  path: "+filepath.Join(dir, "nb.db")+"\n"), 0o600)
	os.WriteFile(filepath.Join(dir, "subs.yaml"), []byte(`
subscriptions:
  - {guild: "1", channel: "10", source: fake, query: {region: US-IL}, ignore: {list: none}}
`), 0o600)
	return dir, cfgPath
}

func runCmd(t *testing.T, args ...string) (string, string, int) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := run(context.Background(), args, &out, &errOut, testDeps())
	return out.String(), errOut.String(), code
}

func TestPollOnceDryRunWithSubscriptionsFile(t *testing.T) {
	dir, cfg := setup(t)
	out, errOut, code := runCmd(t, "poll-once", "--dry-run", "--config", cfg, "--subscriptions", filepath.Join(dir, "subs.yaml"))
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	if !strings.Contains(out, "Snowy Owl | Test County") || !strings.Contains(out, "Ivory Gull") {
		t.Fatalf("expected embeds in output:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(dir, "nb.db")); err == nil {
		t.Fatal("dry run must not create the store")
	}
}

func TestImportThenPollOnceDryRunUsesStore(t *testing.T) {
	dir, cfg := setup(t)
	if _, e, code := runCmd(t, "import", filepath.Join(dir, "subs.yaml"), "--config", cfg); code != 0 {
		t.Fatal(e)
	}
	out, e, code := runCmd(t, "poll-once", "--dry-run", "--config", cfg)
	if code != 0 {
		t.Fatal(e)
	}
	// Guild 1 isn't allowlisted in the store, so nothing is polled.
	if strings.Contains(out, "Snowy Owl") {
		t.Fatalf("non-allowlisted guild polled:\n%s", out)
	}
}

func TestImportDiffAndPruneNeedsYes(t *testing.T) {
	dir, cfg := setup(t)
	out, _, code := runCmd(t, "import", filepath.Join(dir, "subs.yaml"), "--dry-run", "--config", cfg)
	if code != 0 || !strings.Contains(out, "create") {
		t.Fatalf("diff: %s", out)
	}
	runCmd(t, "import", filepath.Join(dir, "subs.yaml"), "--config", cfg)
	empty := filepath.Join(dir, "empty.yaml")
	os.WriteFile(empty, []byte("subscriptions: []\n"), 0o600)
	_, e, code := runCmd(t, "import", empty, "--prune", "--config", cfg)
	if code == 0 || !strings.Contains(e, "--yes") {
		t.Fatalf("prune without --yes must fail: %d %s", code, e)
	}
	out, _, _ = runCmd(t, "export", "--config", cfg)
	if !strings.Contains(out, "US-IL") {
		t.Fatalf("subscription should survive: %s", out)
	}
	if _, e, code := runCmd(t, "import", empty, "--prune", "--yes", "--config", cfg); code != 0 {
		t.Fatal(e)
	}
	out, _, _ = runCmd(t, "export", "--config", cfg)
	if strings.Contains(out, "US-IL") {
		t.Fatalf("prune --yes should delete: %s", out)
	}
}

func TestVersionAndUnknown(t *testing.T) {
	if out, _, code := runCmd(t, "version"); code != 0 || !strings.Contains(out, "naturalist-bots") {
		t.Fatal(out)
	}
	if _, _, code := runCmd(t, "bogus"); code != 2 {
		t.Fatal("unknown command should exit 2")
	}
}

func TestExampleFilesAreValid(t *testing.T) {
	if _, err := config.Load("../../config.example.yaml"); err != nil {
		t.Fatalf("config.example.yaml: %v", err)
	}
	if _, err := readPortable("../../subscriptions.example.yaml"); err != nil {
		t.Fatalf("subscriptions.example.yaml: %v", err)
	}
}
