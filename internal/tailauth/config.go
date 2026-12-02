// Package tailauth implements the locked optional Tailscale identity policy.
package tailauth

import (
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

type Config struct {
	AuthKey, Listen, Hostname, StateDir, ExpectedDevice, ControlURL string
	Allow                                                           []string
}

const prefix = "MATTERMOST_TSNET_"

var label = regexp.MustCompile(`^[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)
var tag = regexp.MustCompile(`^tag:[a-zA-Z0-9][a-zA-Z0-9-]*$`)
var port = regexp.MustCompile(`^:[0-9]+$`)

func hostname(s string) string { return strings.TrimSuffix(strings.ToLower(s), ".") }
func validHost(s string) bool {
	if len(s) > 253 {
		return false
	}
	for _, p := range strings.Split(s, ".") {
		if !label.MatchString(p) {
			return false
		}
	}
	return true
}
func ParseAllow(s string) ([]string, error) {
	rules := strings.Split(s, ",")
	for i, r := range rules {
		r = strings.TrimSpace(r)
		rules[i] = r
		user := strings.HasPrefix(r, "user:") && len(r) > 5 && !strings.ContainsAny(r[5:], ",:") && strings.IndexFunc(r[5:], unicode.IsSpace) < 0
		if r != "*" && !user && !tag.MatchString(r) && !(strings.HasPrefix(r, "device:") && validHost(r[7:])) {
			return nil, fmt.Errorf("invalid MATTERMOST_TSNET_ALLOW rule")
		}
	}
	return rules, nil
}
func ParseConfig(env map[string]string, stateDir, channel, mmURL string) (*Config, error) {
	names := map[string]bool{"AUTHKEY": true, "LISTEN": true, "ALLOW": true, "HOSTNAME": true, "STATE_DIR": true, "EXPECT_MM_DEVICE": true, "CONTROL_URL": true}
	values := map[string]string{}
	for k, v := range env {
		if strings.HasPrefix(k, prefix) {
			n := strings.TrimPrefix(k, prefix)
			if !names[n] {
				return nil, fmt.Errorf("unknown MATTERMOST_TSNET_ variable")
			}
			if strings.TrimSpace(v) == "" {
				return nil, fmt.Errorf("%s must not be empty", k)
			}
			values[n] = strings.TrimSpace(v)
		}
	}
	if len(values) == 0 {
		return nil, nil
	}
	c := &Config{AuthKey: values["AUTHKEY"], Listen: values["LISTEN"], ExpectedDevice: values["EXPECT_MM_DEVICE"], Hostname: values["HOSTNAME"], StateDir: values["STATE_DIR"], ControlURL: values["CONTROL_URL"]}
	if c.Listen == "" && c.ExpectedDevice == "" {
		return nil, fmt.Errorf("TSNET requires LISTEN or EXPECT_MM_DEVICE")
	}
	if !strings.HasPrefix(c.AuthKey, "tskey-") {
		return nil, fmt.Errorf("MATTERMOST_TSNET_AUTHKEY is required (tskey-...)")
	}
	if c.Listen != "" {
		if !port.MatchString(c.Listen) {
			return nil, fmt.Errorf("MATTERMOST_TSNET_LISTEN must be :1 through :65535")
		}
		n, err := strconv.Atoi(c.Listen[1:])
		if err != nil || n < 1 || n > 65535 {
			return nil, fmt.Errorf("MATTERMOST_TSNET_LISTEN must be :1 through :65535")
		}
		c.Listen = ":" + strconv.Itoa(n)
		if values["ALLOW"] == "" {
			return nil, fmt.Errorf("MATTERMOST_TSNET_ALLOW is required for LISTEN (deny by default)")
		}
	} else if values["ALLOW"] != "" {
		return nil, fmt.Errorf("MATTERMOST_TSNET_ALLOW requires LISTEN")
	}
	var err error
	if values["ALLOW"] != "" {
		c.Allow, err = ParseAllow(values["ALLOW"])
		if err != nil {
			return nil, err
		}
	}
	if c.Hostname == "" {
		c.Hostname = "mattermost-mcp-" + channel[:min(8, len(channel))]
	}
	if !validHost(c.Hostname) || strings.Contains(c.Hostname, ".") {
		return nil, fmt.Errorf("invalid MATTERMOST_TSNET_HOSTNAME")
	}
	if c.ExpectedDevice != "" {
		if !validHost(hostname(c.ExpectedDevice)) {
			return nil, fmt.Errorf("invalid MATTERMOST_TSNET_EXPECT_MM_DEVICE")
		}
		u, e := url.Parse(mmURL)
		if e != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
			return nil, fmt.Errorf("TSNET service auth requires an HTTPS Mattermost URL without credentials")
		}
	}
	if c.ControlURL != "" {
		u, e := url.Parse(c.ControlURL)
		if e != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil || u.Fragment != "" {
			return nil, fmt.Errorf("invalid MATTERMOST_TSNET_CONTROL_URL")
		}
	}
	if c.StateDir == "" {
		c.StateDir = filepath.Join(stateDir, "tsnet")
	}
	c.StateDir, err = filepath.Abs(c.StateDir)
	if err != nil {
		return nil, fmt.Errorf("invalid MATTERMOST_TSNET_STATE_DIR")
	}
	return c, nil
}
