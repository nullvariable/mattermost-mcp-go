package inbound

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nullvariable/mattermost-mcp-go/internal/mattermost"
)

func TestSystemEvents(t *testing.T) {
	for _, tc := range []struct {
		spec, kind string
		suppress   bool
	}{
		{"", "system_join_channel", true}, {"", "system_leave_channel", true}, {"", "system_add_to_channel", true}, {"", "system_header_change", true},
		{"", "", false}, {"", "custom_matterpoll", false}, {"all", "system_join_channel", false}, {"all", "system_channel_deleted", false}, {" ALL ", " SYSTEM_JOIN_CHANNEL ", false},
		{"system_join_channel, System_Leave_Channel", "SYSTEM_LEAVE_CHANNEL", false}, {"system_join_channel, System_Leave_Channel", "system_add_to_channel", true}, {"  ", "system_join_channel", true}, {",,", "system_join_channel", true},
	} {
		if got := ParseSystemAllowlist(tc.spec).Suppressed(tc.kind); got != tc.suppress {
			t.Errorf("%q %q: %v", tc.spec, tc.kind, got)
		}
	}
}
func TestPrefix(t *testing.T) {
	for _, prefix := range []string{"", " ", "\n\t"} {
		for _, msg := range []string{"", "  body\ntext  "} {
			if Prefix(msg, prefix) != msg {
				t.Fatal("blank prefix altered bytes")
			}
		}
	}
	if got := Prefix("  body  ", "  Follow spec.  "); got != "Follow spec.\n\n  body  " {
		t.Fatal(got)
	}
}
func TestFormatChannelPosts(t *testing.T) {
	posts := []mattermost.Post{{UserID: "unknown-user", Message: " \t\n ", CreateAt: 1751558400000}, {UserID: "user", Message: " first \r\n  second\n\nthird ", CreateAt: 1751554800000}}
	want := "[2025-07-03 15:00] alice: first second third\n[2025-07-03 16:00] user:unknown-: (no text / attachment)"
	if got := FormatPosts(posts, map[string]string{"user": "alice"}); got != want {
		t.Fatalf("got %q want %q", got, want)
	}
	if posts[0].UserID != "unknown-user" {
		t.Fatal("input mutated")
	}
	if FormatPosts(nil, nil) != "(no messages found)" {
		t.Fatal("empty format")
	}
}
func TestSenderGating(t *testing.T) {
	path := filepath.Join(t.TempDir(), "access.json")
	for _, content := range []string{"missing", "broken", `{"policy":"open","allowFrom":[]}`, `{"policy":"other"}`} {
		if content != "missing" {
			_ = os.WriteFile(path, []byte(content), 0600)
		}
		if !LoadAccess(path).Allowed("any") {
			t.Fatalf("%s should be open", content)
		}
	}
	_ = os.WriteFile(path, []byte(`{"policy":"allowlist","allowFrom":["allowed"]}`), 0600)
	a := LoadAccess(path)
	if !a.Allowed("allowed") || a.Allowed("denied") {
		t.Fatal("allowlist broken")
	}
}
func TestPermissionVerdict(t *testing.T) {
	for _, tc := range []struct{ text, id, behavior string }{{" YES AbCdE \n", "abcde", "allow"}, {"y abcde", "abcde", "allow"}, {"N ZYXWV", "zyxwv", "deny"}, {"no abcde", "abcde", "deny"}} {
		id, b, ok := Verdict(tc.text)
		if !ok || id != tc.id || b != tc.behavior {
			t.Fatal(tc)
		}
	}
	for _, text := range []string{"yes abc l", "yes abcle", "yes abcd", "yes abcdef", "yes abcde trailing", "please yes abcde"} {
		if _, _, ok := Verdict(text); ok {
			t.Fatalf("accepted %q", text)
		}
	}
}
func TestClaimHelper(t *testing.T) {
	dir := os.Getenv("MM_TEST_CLAIM_DIR")
	if dir == "" {
		return
	}
	if Claim(dir, "same-post") {
		fmt.Print("won")
	}
	os.Exit(0)
}
func TestCrossProcessClaimAndPruning(t *testing.T) {
	dir := t.TempDir()
	cmds := []*exec.Cmd{}
	for i := 0; i < 8; i++ {
		cmd := exec.Command(os.Args[0], "-test.run=^TestClaimHelper$")
		cmd.Env = append(os.Environ(), "MM_TEST_CLAIM_DIR="+dir)
		cmds = append(cmds, cmd)
	}
	out := make(chan string, 8)
	for _, cmd := range cmds {
		go func() {
			b, err := cmd.Output()
			if err != nil {
				out <- "error"
				return
			}
			out <- string(b)
		}()
	}
	wins := 0
	for range cmds {
		s := <-out
		if s == "error" {
			t.Fatal("child failed")
		}
		if strings.Contains(s, "won") {
			wins++
		}
	}
	if wins != 1 {
		t.Fatalf("%d claim winners", wins)
	}
	for i := 0; i < 505; i++ {
		if !Claim(dir, fmt.Sprintf("post-%04d", i)) {
			t.Fatal("new claim failed")
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 500 {
		t.Fatalf("entries=%d err=%v", len(entries), err)
	}
	if !Claim(dir, "same-post") {
		t.Fatal("old claim not evicted")
	}
	if Claim(dir, "../escape") {
		t.Fatal("unsafe id claimed")
	}
}

func TestAllOnlySpecialAsWholeSpec(t *testing.T) {
	if !ParseSystemAllowlist("all,system_join_channel").Suppressed("system_leave_channel") {
		t.Fatal("all inside a list became wildcard")
	}
}
