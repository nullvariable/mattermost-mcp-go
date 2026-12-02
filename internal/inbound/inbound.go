// Package inbound contains channel formatting and admission rules.
package inbound

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/nullvariable/mattermost-mcp-go/internal/mattermost"
)

type SystemAllowlist map[string]bool

func ParseSystemAllowlist(spec string) SystemAllowlist {
	if strings.EqualFold(strings.TrimSpace(spec), "all") {
		return SystemAllowlist{"*": true}
	}
	a := SystemAllowlist{}
	for _, s := range strings.Split(strings.ToLower(strings.TrimSpace(spec)), ",") {
		if s = strings.TrimSpace(s); s != "" {
			a[s] = true
		}
	}
	return a
}
func (a SystemAllowlist) Suppressed(kind string) bool {
	kind = strings.ToLower(strings.TrimSpace(kind))
	return strings.HasPrefix(kind, "system_") && !a["*"] && !a[kind]
}
func Prefix(message, prefix string) string {
	if p := strings.TrimSpace(prefix); p != "" {
		return p + "\n\n" + message
	}
	return message
}

var newlines = regexp.MustCompile(`\s*\n\s*`)

func FormatPosts(posts []mattermost.Post, names map[string]string) string {
	if len(posts) == 0 {
		return "(no messages found)"
	}
	lines := make([]string, 0, len(posts))
	for i := len(posts) - 1; i >= 0; i-- {
		p := posts[i]
		who := names[p.UserID]
		if who == "" {
			who = "user:" + string([]rune(p.UserID)[:min(8, len([]rune(p.UserID)))])
		}
		text := strings.TrimSpace(newlines.ReplaceAllString(p.Message, " "))
		if text == "" {
			text = "(no text / attachment)"
		}
		lines = append(lines, fmt.Sprintf("[%s] %s: %s", time.UnixMilli(p.CreateAt).UTC().Format("2006-01-02 15:04"), who, text))
	}
	return strings.Join(lines, "\n")
}

type Access struct {
	AllowFrom []string `json:"allowFrom"`
	Policy    string   `json:"policy"`
}

func LoadAccess(path string) Access {
	var a Access
	b, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(b, &a) != nil {
		return Access{Policy: "open"}
	}
	return a
}
func (a Access) Allowed(user string) bool {
	if a.Policy != "allowlist" {
		return true
	}
	for _, id := range a.AllowFrom {
		if id == user {
			return true
		}
	}
	return false
}

var verdict = regexp.MustCompile(`(?i)^\s*(y|yes|n|no)\s+([a-km-z]{5})\s*$`)

func Verdict(message string) (id, behavior string, ok bool) {
	m := verdict.FindStringSubmatch(message)
	if m == nil {
		return "", "", false
	}
	behavior = "deny"
	if strings.HasPrefix(strings.ToLower(m[1]), "y") {
		behavior = "allow"
	}
	return strings.ToLower(m[2]), behavior, true
}
