// Package config loads the environment-only server configuration.
package config

import (
	"bufio"
	"fmt"
	"github.com/nullvariable/mattermost-mcp-go/internal/tailauth"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	TSNET                                                 *tailauth.Config
	URL, Token, ChannelID, StateDir, Prefix, SystemEvents string
	PingInterval                                          time.Duration
}

var envLine = regexp.MustCompile(`^(\w+)=(.*)$`)
var safeID = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

func ValidID(id string) bool { return safeID.MatchString(id) }

func Load() (Config, error) {
	dir, ok := os.LookupEnv("MATTERMOST_STATE_DIR")
	if !ok {
		home, err := os.UserHomeDir()
		if err != nil {
			return Config{}, err
		}
		dir = filepath.Join(home, ".claude", "channels", "mattermost")
	}
	values := map[string]string{}
	if f, err := os.Open(filepath.Join(dir, ".env")); err == nil {
		defer f.Close()
		s := bufio.NewScanner(f)
		for s.Scan() {
			if m := envLine.FindStringSubmatch(s.Text()); m != nil {
				values[m[1]] = m[2]
			}
		}
		if err := s.Err(); err != nil {
			return Config{}, fmt.Errorf("read .env: %w", err)
		}
	}
	get := func(k string) string {
		if v, ok := os.LookupEnv(k); ok {
			return v
		}
		return values[k]
	}
	c := Config{URL: strings.TrimRight(get("MATTERMOST_URL"), "/"), Token: get("MATTERMOST_BOT_TOKEN"), ChannelID: get("MATTERMOST_CHANNEL_ID"), StateDir: dir, Prefix: get("MATTERMOST_INBOUND_PREFIX"), SystemEvents: get("MATTERMOST_ALLOW_SYSTEM_EVENTS"), PingInterval: 30 * time.Second}
	for k, v := range map[string]string{"MATTERMOST_URL": c.URL, "MATTERMOST_BOT_TOKEN": c.Token, "MATTERMOST_CHANNEL_ID": c.ChannelID} {
		if v == "" {
			return c, fmt.Errorf("missing required config: %s", k)
		}
	}
	u, err := url.Parse(c.URL)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return c, fmt.Errorf("MATTERMOST_URL must be an http(s) base URL")
	}
	if !ValidID(c.ChannelID) {
		return c, fmt.Errorf("MATTERMOST_CHANNEL_ID must contain only letters, digits, underscores or hyphens")
	}
	if v := get("MATTERMOST_PING_INTERVAL_MS"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 || n > int64((1<<63-1)/time.Millisecond) {
			return c, fmt.Errorf("MATTERMOST_PING_INTERVAL_MS must be a non-negative millisecond count")
		}
		c.PingInterval = time.Duration(n) * time.Millisecond
	}
	for _, entry := range os.Environ() {
		k, v, _ := strings.Cut(entry, "=")
		values[k] = v
	}
	c.TSNET, err = tailauth.ParseConfig(values, c.StateDir, c.ChannelID, c.URL)
	if err != nil {
		return c, err
	}
	return c, nil
}
