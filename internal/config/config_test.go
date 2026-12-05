package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLoadFileAndEnv(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "c.yaml")
	if err := os.WriteFile(p, []byte(`
discord:
  token: gcpsm:projects/p/secrets/discord/versions/latest
  home_guild_id: "123"
poll:
  interval: 30m
  per_type:
    inat: 2h
store:
  path: /data/nb.db
`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NB_STORE_PATH", "/tmp/x.db")
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if c.Discord.Token != "gcpsm:projects/p/secrets/discord/versions/latest" || c.Discord.HomeGuildID != "123" {
		t.Fatalf("discord: %+v", c.Discord)
	}
	if time.Duration(c.Poll.Interval) != 30*time.Minute || c.PerTypeIntervals()["inat"] != 2*time.Hour {
		t.Fatalf("poll: %+v", c.Poll)
	}
	if c.Store.Path != "/tmp/x.db" {
		t.Fatalf("env override not applied: %s", c.Store.Path)
	}
	if c.EBird.APIKey != "env:NB_EBIRD_API_KEY" {
		t.Fatalf("default api key ref: %s", c.EBird.APIKey)
	}
}

func TestUnknownFieldRejected(t *testing.T) {
	p := filepath.Join(t.TempDir(), "c.yaml")
	os.WriteFile(p, []byte("discrod:\n  token: x\n"), 0o600)
	if _, err := Load(p); err == nil {
		t.Fatal("expected unknown-field error")
	}
}

func TestNoFile(t *testing.T) {
	c, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if time.Duration(c.Poll.Interval) != time.Hour {
		t.Fatal("default interval")
	}
}

func TestValidateInterval(t *testing.T) {
	c := Default()
	c.Poll.Interval = Duration(time.Second)
	if c.Validate() == nil {
		t.Fatal("expected error")
	}
}
