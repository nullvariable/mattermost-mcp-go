package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func unset(t *testing.T, key string) {
	t.Helper()
	v, ok := os.LookupEnv(key)
	_ = os.Unsetenv(key)
	t.Cleanup(func() {
		if ok {
			_ = os.Setenv(key, v)
		} else {
			_ = os.Unsetenv(key)
		}
	})
}
func TestConfigEnvFilePrecedenceAndDefaults(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("MATTERMOST_STATE_DIR", dir)
	for _, key := range []string{"MATTERMOST_URL", "MATTERMOST_BOT_TOKEN", "MATTERMOST_CHANNEL_ID", "MATTERMOST_PING_INTERVAL_MS", "MATTERMOST_INBOUND_PREFIX", "MATTERMOST_ALLOW_SYSTEM_EVENTS"} {
		unset(t, key)
	}
	_ = os.WriteFile(filepath.Join(dir, ".env"), []byte("# comment\nMATTERMOST_URL=https://mattermost.example.invalid/\nMATTERMOST_BOT_TOKEN=placeholder-token\nMATTERMOST_CHANNEL_ID=channel\nMATTERMOST_INBOUND_PREFIX=file prefix\n"), 0600)
	t.Setenv("MATTERMOST_INBOUND_PREFIX", "")
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.URL != "https://mattermost.example.invalid" || c.Prefix != "" || c.PingInterval != 30*time.Second {
		t.Fatalf("unexpected config defaults")
	}
	t.Setenv("MATTERMOST_PING_INTERVAL_MS", "0")
	c, err = Load()
	if err != nil || c.PingInterval != 0 {
		t.Fatal("zero ping not honored")
	}
}
func TestMissingAndInvalidConfig(t *testing.T) {
	t.Setenv("MATTERMOST_STATE_DIR", t.TempDir())
	t.Setenv("MATTERMOST_URL", "https://mattermost.example.invalid")
	t.Setenv("MATTERMOST_BOT_TOKEN", "placeholder-token")
	t.Setenv("MATTERMOST_CHANNEL_ID", "channel")
	for _, key := range []string{"MATTERMOST_URL", "MATTERMOST_BOT_TOKEN", "MATTERMOST_CHANNEL_ID"} {
		t.Run(key, func(t *testing.T) {
			t.Setenv(key, "")
			if _, err := Load(); err == nil {
				t.Fatal("missing value accepted")
			}
		})
	}
	for _, v := range []string{"-1", "nan", "999999999999999999999"} {
		t.Run(v, func(t *testing.T) {
			t.Setenv("MATTERMOST_PING_INTERVAL_MS", v)
			if _, err := Load(); err == nil {
				t.Fatal("invalid ping accepted")
			}
		})
	}
	t.Setenv("MATTERMOST_CHANNEL_ID", "../escape")
	if _, err := Load(); err == nil {
		t.Fatal("unsafe channel accepted")
	}
}
