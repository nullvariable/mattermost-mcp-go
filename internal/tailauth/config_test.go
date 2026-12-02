package tailauth

import (
	"path/filepath"
	"strings"
	"testing"
)

func baseEnv() map[string]string {
	return map[string]string{prefix + "AUTHKEY": "tskey-auth-PLACEHOLDER", prefix + "LISTEN": ":8443", prefix + "ALLOW": "user:agent@example.invalid"}
}
func parse(e map[string]string) (*Config, error) {
	return ParseConfig(e, "/state", "abcdefgh1234", "https://mm.example.invalid")
}
func TestConfig(t *testing.T) {
	for _, env := range []map[string]string{{}, {"MATTERMOST_URL": "https://mm.example.invalid"}} {
		c, e := parse(env)
		if c != nil || e != nil {
			t.Fatal(c, e)
		}
	}
	c, e := parse(baseEnv())
	if e != nil || c.Hostname != "mattermost-mcp-abcdefgh" || c.StateDir != "/state/tsnet" || c.Listen != ":8443" {
		t.Fatal(c, e)
	}
	for _, name := range []string{"AUTHKEY", "LISTEN", "ALLOW", "HOSTNAME", "STATE_DIR", "EXPECT_MM_DEVICE", "CONTROL_URL"} {
		t.Run("empty_"+name, func(t *testing.T) {
			env := baseEnv()
			env[prefix+name] = " \t"
			if _, e := parse(env); e == nil {
				t.Fatal("accepted empty")
			}
		})
	}
	bad := map[string][]string{
		"AUTHKEY": {"invalid"}, "LISTEN": {":0", ":65536", "0.0.0.0:8443", ":-1", ":1.5", ":99999999999999999999999", "https://:8443"},
		"ALLOW":            {"email:agent", "*,", "tag:tag:agents", "user:agent *", "device:*.invalid"},
		"HOSTNAME":         {"../bridge", "a.b", "-start", "end-", strings.Repeat("a", 64)},
		"EXPECT_MM_DEVICE": {"*.invalid", "device:port", "name.."},
		"CONTROL_URL":      {"file:///etc/hosts", "https://u:p@example.invalid", "https://example.invalid/#fragment", "https://"}, "TYPO": {"yes"},
	}
	for key, values := range bad {
		for _, v := range values {
			t.Run(key+"/"+v, func(t *testing.T) {
				env := baseEnv()
				env[prefix+key] = v
				if _, e := parse(env); e == nil {
					t.Fatal("accepted invalid")
				} else if strings.Contains(e.Error(), "tskey-auth-PLACEHOLDER") {
					t.Fatal("secret echoed")
				}
			})
		}
	}
	for _, key := range []string{"AUTHKEY", "ALLOW"} {
		env := baseEnv()
		delete(env, prefix+key)
		if _, e := parse(env); e == nil {
			t.Fatal("missing", key)
		}
	}
	for _, env := range []map[string]string{{prefix + "AUTHKEY": "tskey-auth-PLACEHOLDER"}, {prefix + "STATE_DIR": "/state"}, {prefix + "AUTHKEY": "tskey-auth-PLACEHOLDER", prefix + "EXPECT_MM_DEVICE": "mm-device", prefix + "ALLOW": "*"}} {
		if _, e := parse(env); e == nil {
			t.Fatal("orphan accepted")
		}
	}
	env := map[string]string{prefix + "AUTHKEY": " tskey-auth-PLACEHOLDER ", prefix + "EXPECT_MM_DEVICE": " MM-DEVICE. ", prefix + "STATE_DIR": "relative", prefix + "CONTROL_URL": "http://127.0.0.1:8080"}
	c, e = parse(env)
	abs, _ := filepath.Abs("relative")
	if e != nil || c.Listen != "" || c.StateDir != abs || c.AuthKey != "tskey-auth-PLACEHOLDER" {
		t.Fatal(c, e)
	}
	if _, e := ParseConfig(env, "/state", "fixture", "http://mm.example.invalid"); e == nil {
		t.Fatal("accepted HTTP service")
	}
	env = baseEnv()
	env[prefix+"EXPECT_MM_DEVICE"] = "mm-device"
	if _, e := parse(env); e != nil {
		t.Fatal(e)
	}
}
func TestAllow(t *testing.T) {
	i := Identity{ID: "node-fixture", Device: "mm-device", Login: "agent@example.invalid"}
	for _, rule := range []string{"*", "user:agent@example.invalid", "device:MM-DEVICE", " tag:other, device:mm-device "} {
		r, e := ParseAllow(rule)
		if e != nil || !Allowed(i, r) {
			t.Fatal(rule, e)
		}
	}
	for _, rule := range []string{"user:Agent@example.invalid", "user:agent", "device:mm", "tag:agents"} {
		r, e := ParseAllow(rule)
		if e != nil || Allowed(i, r) {
			t.Fatal(rule, e)
		}
	}
	i.Tags = []string{"tag:agents"}
	if !Allowed(i, []string{"tag:agents"}) || Allowed(i, []string{"user:agent@example.invalid"}) {
		t.Fatal("tag authority")
	}
	for _, i := range []Identity{{}, {ID: "node"}, {Device: "device"}} {
		if Allowed(i, []string{"*"}) {
			t.Fatal("missing identity allowed")
		}
	}
	for _, r := range []string{"", "user:", "tag:tag:agents", "device:", "*,", "user:agent *", "device:host:443", "device:https://host", "user:a\u00a0b"} {
		if _, e := ParseAllow(r); e == nil {
			t.Fatal("bad rule", r)
		}
	}
}
