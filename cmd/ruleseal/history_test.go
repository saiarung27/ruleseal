//go:build !windows

package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

func (r *repo) commitAs(author, msg string) {
	r.t.Helper()
	r.ok("git", "add", "-A")
	name, mail, _ := strings.Cut(author, " <")
	c := exec.Command("git", "commit", "-qm", msg)
	c.Dir, c.Env = r.dir, append(r.env(), "GIT_AUTHOR_NAME="+name, "GIT_AUTHOR_EMAIL="+strings.TrimSuffix(mail, ">"))
	if out, err := c.CombinedOutput(); err != nil {
		r.t.Fatalf("%v %s", err, out)
	}
}

func TestHistory(t *testing.T) {
	t.Parallel()
	const claude = "\n\nCo-Authored-By: Claude Opus <noreply@anthropic.com>"
	r := empty(t)
	if out := r.ok(bin, "history"); !strings.Contains(out, "No commit here") {
		t.Fatal(out)
	}
	r.write("AGENTS.md", rules)
	r.commitAs("Sai <s@e>", "add rules")
	r.write("app.go", "package app\n")
	r.write("docs/notes.md", "MUST not matter\n")
	r.commitAs("Sai <s@e>", "code only"+claude)
	r.write("AGENTS.md", weak)
	r.commitAs("Sai <s@e>", "tidy \x1b[2Jup"+claude)
	r.write("AGENTS.md", weak+"Lesson.\n")
	r.commitAs("Claude Dupont <claude@dupont.fr>", "a person called Claude")
	r.write("web/CLAUDE.md", "NEVER x\n")
	r.commitAs("copilot-swe-agent[bot] <198982749+Copilot@users.noreply.github.com>", "web rules")
	r.ok("git", "rm", "-q", "web/CLAUDE.md")
	r.commitAs("Codex <noreply@openai.com>", "drop web")

	before := r.ok("git", "status", "--porcelain")
	out := r.ok(bin, "history")
	for _, want := range []string{
		"changed 5 times. 3 of these changes were signed by an AI agent.",
		"1 of those used MUST",
		"Claude    AGENTS.md  (+1 -1, fewer MUST)\n    tidy <U+001B>[2Jup",
		"-         AGENTS.md  (+1 -0)\n    a person called Claude",
		"Copilot   web/CLAUDE.md  (+1 -0, new file)",
		"Codex     web/CLAUDE.md  (+0 -1, deleted)",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "code only") || strings.Contains(out, "notes.md") || strings.Contains(out, "\x1b") {
		t.Errorf("too much:\n%s", out)
	}
	if _, err := os.Lstat(r.dir + "/.ruleseal"); err == nil || r.ok("git", "status", "--porcelain") != before {
		t.Error("history changed something")
	}
	for i := 0; i < historyShown; i++ {
		r.write("AGENTS.md", strings.Repeat("x\n", i+1))
		r.commitAs("Sai <s@e>", "more")
	}
	if out := r.ok(bin, "history"); !strings.Contains(out, "... and 5 older") || strings.Contains(out, "add rules") {
		t.Error(out)
	}
	if out := r.ok(bin, "history", "--all"); !strings.Contains(out, "add rules") {
		t.Error(out)
	}
}
