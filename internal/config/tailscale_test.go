package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTSNETEnvFilePrecedence(t *testing.T) {
	for _, e := range os.Environ() {
		k, _, _ := strings.Cut(e, "=")
		if strings.HasPrefix(k, "MATTERMOST_TSNET_") {
			unset(t, k)
		}
	}
	dir := t.TempDir()
	t.Setenv("MATTERMOST_STATE_DIR", dir)
	t.Setenv("MATTERMOST_URL", "https://mm.example.invalid")
	t.Setenv("MATTERMOST_BOT_TOKEN", "placeholder-token")
	t.Setenv("MATTERMOST_CHANNEL_ID", "channel")
	path := filepath.Join(dir, ".env")
	if e := os.WriteFile(path, []byte("MATTERMOST_TSNET_AUTHKEY=tskey-auth-PLACEHOLDER\nMATTERMOST_TSNET_LISTEN=:8443\nMATTERMOST_TSNET_ALLOW=*\n"), 0600); e != nil {
		t.Fatal(e)
	}
	c, e := Load()
	if e != nil || c.TSNET == nil || c.TSNET.Listen != ":8443" {
		t.Fatal(c, e)
	}
	t.Setenv("MATTERMOST_TSNET_LISTEN", ":9443")
	c, e = Load()
	if e != nil || c.TSNET.Listen != ":9443" {
		t.Fatal(c, e)
	}
	t.Setenv("MATTERMOST_TSNET_ALLOW", "")
	if _, e = Load(); e == nil {
		t.Fatal("empty process value must override file and fail")
	}
	t.Setenv("MATTERMOST_TSNET_ALLOW", "*")
	if e = os.WriteFile(path, []byte("MATTERMOST_TSNET_MISSPELLED=yes\n"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = Load(); e == nil {
		t.Fatal("unknown file setting accepted")
	}
}
