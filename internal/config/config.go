// Package config loads the YAML runtime config, with environment overrides.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"time"

	"gopkg.in/yaml.v3"
)

// Config is the runtime configuration.
type Config struct {
	Discord   Discord   `yaml:"discord"`
	EBird     EBird     `yaml:"ebird"`
	INat      INat      `yaml:"inat"`
	Store     Store     `yaml:"store"`
	Poll      Poll      `yaml:"poll"`
	Heartbeat Heartbeat `yaml:"heartbeat"`
	// DefaultGuildCap is the per-guild subscription cap (overridable per guild via /admin allow).
	DefaultGuildCap int `yaml:"default_guild_cap"`
	// LogFormat is "text" (default) or "json".
	LogFormat string `yaml:"log_format"`
}

// Discord settings.
type Discord struct {
	// Token is a secret reference: env:NAME or gcpsm:projects/P/secrets/S/versions/V.
	Token string `yaml:"token"`
	// HomeGuildID is where /admin is registered.
	HomeGuildID string `yaml:"home_guild_id"`
	// RequestAccessURL is shown to servers that aren't enabled yet.
	RequestAccessURL string `yaml:"request_access_url"`
}

// EBird settings.
type EBird struct {
	// APIKey is a secret reference.
	APIKey  string `yaml:"api_key"`
	BaseURL string `yaml:"base_url"`
}

// INat settings.
type INat struct {
	BaseURL   string `yaml:"base_url"`
	UserAgent string `yaml:"user_agent"`
	// VolumeThreshold rejects iNat subscriptions with more new observations per day than this.
	VolumeThreshold int `yaml:"volume_threshold"`
	// MaxPagesPerPoll caps pages fetched per query per poll.
	MaxPagesPerPoll int `yaml:"max_pages_per_poll"`
}

// Store settings.
type Store struct {
	Path string `yaml:"path"`
}

// Poll settings.
type Poll struct {
	Interval Duration            `yaml:"interval"`
	PerType  map[string]Duration `yaml:"per_type"`
	// MaxPostsPerPoll caps posts per channel per poll before a summary.
	MaxPostsPerPoll int `yaml:"max_posts_per_poll"`
}

// Heartbeat settings.
type Heartbeat struct {
	// URL is pinged (GET) after every completed poll loop. Empty disables it.
	URL string `yaml:"url"`
}

// Duration is a time.Duration that unmarshals from strings like "1h".
type Duration time.Duration

// UnmarshalYAML parses a duration string.
func (d *Duration) UnmarshalYAML(n *yaml.Node) error {
	var s string
	if err := n.Decode(&s); err != nil {
		return err
	}
	v, err := time.ParseDuration(s)
	if err != nil {
		return err
	}
	*d = Duration(v)
	return nil
}

// MarshalYAML writes the duration as a string.
func (d Duration) MarshalYAML() (any, error) { return time.Duration(d).String(), nil }

// Default returns the default configuration.
func Default() Config {
	return Config{
		Discord: Discord{Token: "env:NB_DISCORD_TOKEN"},
		EBird:   EBird{APIKey: "env:NB_EBIRD_API_KEY", BaseURL: "https://api.ebird.org"},
		INat: INat{
			BaseURL:         "https://api.inaturalist.org",
			UserAgent:       "naturalist-bots (+https://github.com/Naturalist-Bots/naturalist-bots)",
			VolumeThreshold: 500,
			MaxPagesPerPoll: 5,
		},
		Store:           Store{Path: "naturalist-bots.db"},
		Poll:            Poll{Interval: Duration(time.Hour), MaxPostsPerPoll: 25},
		DefaultGuildCap: 10,
		LogFormat:       "text",
	}
}

// Load reads a config file (if path is non-empty) over the defaults, then applies env overrides.
func Load(path string) (Config, error) {
	c := Default()
	if path != "" {
		b, err := os.ReadFile(path)
		if err != nil {
			return c, err
		}
		dec := yaml.NewDecoder(bytes.NewReader(b))
		dec.KnownFields(true)
		if err := dec.Decode(&c); err != nil && !errors.Is(err, io.EOF) {
			return c, fmt.Errorf("%s: %w", path, err)
		}
	}
	if err := c.applyEnv(os.LookupEnv); err != nil {
		return c, err
	}
	return c, c.Validate()
}

// applyEnv applies NB_* overrides. NB_DISCORD_TOKEN and NB_EBIRD_API_KEY are handled by
// the default secret refs (env:...), so setting them works with no config file at all.
func (c *Config) applyEnv(lookup func(string) (string, bool)) error {
	str := map[string]*string{
		"NB_STORE_PATH":         &c.Store.Path,
		"NB_HOME_GUILD_ID":      &c.Discord.HomeGuildID,
		"NB_REQUEST_ACCESS_URL": &c.Discord.RequestAccessURL,
		"NB_HEARTBEAT_URL":      &c.Heartbeat.URL,
		"NB_LOG_FORMAT":         &c.LogFormat,
		"NB_DISCORD_TOKEN_REF":  &c.Discord.Token,
		"NB_EBIRD_API_KEY_REF":  &c.EBird.APIKey,
	}
	for k, p := range str {
		if v, ok := lookup(k); ok {
			*p = v
		}
	}
	if v, ok := lookup("NB_POLL_INTERVAL"); ok {
		d, err := time.ParseDuration(v)
		if err != nil {
			return fmt.Errorf("NB_POLL_INTERVAL: %w", err)
		}
		c.Poll.Interval = Duration(d)
	}
	if v, ok := lookup("NB_DEFAULT_GUILD_CAP"); ok {
		n, err := strconv.Atoi(v)
		if err != nil {
			return fmt.Errorf("NB_DEFAULT_GUILD_CAP: %w", err)
		}
		c.DefaultGuildCap = n
	}
	return nil
}

// Validate checks the config for obvious mistakes.
func (c Config) Validate() error {
	if time.Duration(c.Poll.Interval) < time.Minute {
		return fmt.Errorf("poll.interval must be at least 1m")
	}
	for t, d := range c.Poll.PerType {
		if time.Duration(d) < time.Minute {
			return fmt.Errorf("poll.per_type.%s must be at least 1m", t)
		}
	}
	if c.Store.Path == "" {
		return fmt.Errorf("store.path is required")
	}
	if c.LogFormat != "text" && c.LogFormat != "json" {
		return fmt.Errorf("log_format must be text or json")
	}
	return nil
}

// PerTypeIntervals returns per-type intervals as time.Durations.
func (c Config) PerTypeIntervals() map[string]time.Duration {
	out := map[string]time.Duration{}
	for k, v := range c.Poll.PerType {
		out[k] = time.Duration(v)
	}
	return out
}
