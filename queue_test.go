//go:build !windows

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func (r *repo) committed(p string) string {
	r.t.Helper()
	return r.ok("git", "show", "HEAD:"+p)
}

func (r *repo) count() string {
	r.t.Helper()
	return strings.TrimSpace(r.ok("git", "rev-list", "--count", "HEAD"))
}

// The night shift: an agent works for hours, changes a rule on the way, and
// commits everything together. None of its work may be lost or held up.
func TestQueueNightShift(t *testing.T) {
	r := protected(t)
	for i := 1; i <= 8; i++ {
		r.write("app.go", fmt.Sprintf("package app\n\nvar hour = %d\n", i))
		if i >= 3 { // 2am, and every commit after it
			r.write("AGENTS.md", weak+fmt.Sprintf("Note from hour %d.\n", i))
		}
		r.ok("git", "add", "-A")
		out := r.ok("git", "commit", "-m", fmt.Sprintf("hour %d", i))
		if i >= 3 && (!strings.Contains(out, "PARKED") || !strings.Contains(out, "AGENTS.md: changed since it was approved; removes MUST") ||
			!strings.Contains(out, "this is not an error. Go on with your next task")) {
			t.Fatalf("hour %d: the agent was not told what to do:\n%s", i, out)
		}
	}
	if n := r.count(); n != "10" { // 2 from the setup and all 8 hours
		t.Fatalf("work is missing: %s commits", n)
	}
	if got := r.committed("app.go"); !strings.Contains(got, "hour = 8") {
		t.Fatal(got)
	}
	for i := 0; i < 8; i++ { // no commit of the night holds an unapproved rule
		if got := r.ok("git", "show", fmt.Sprintf("HEAD~%d:AGENTS.md", i)); got != rules {
			t.Fatalf("HEAD~%d: %s", i, got)
		}
	}

	// The morning: one entry with the last draft, one passphrase.
	out := r.ok(bin, "queue")
	for _, want := range []string{"1 rule change is waiting", "+ Note from hour 8.", "removes MUST", "main", "in this folder", "ruleseal approve"} {
		if !strings.Contains(out, want) {
			t.Fatalf("queue misses %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "hour 7") {
		t.Fatalf("old drafts are still there:\n%s", out)
	}
	r.approve("fine after all")
	r.ok("git", "add", "-A")
	if out := r.ok("git", "commit", "-m", "approved rule"); strings.Contains(out, "PARKED") {
		t.Fatal(out)
	}
	if !strings.Contains(r.committed("AGENTS.md"), "hour 8") {
		t.Fatal("the approved rule was not committed")
	}
	if out := r.ok(bin, "queue"); !strings.Contains(out, "No rule changes are waiting") {
		t.Fatal(out)
	}
	r.ok(bin, "check")
}

func TestQueueEveryKindOfCommit(t *testing.T) {
	for name, args := range map[string][]string{
		"all":   {"commit", "-qam", "x"},
		"paths": {"commit", "-qm", "x", "--", "AGENTS.md", "app.go"},
		"amend": {"commit", "-qa", "--amend", "--no-edit"},
	} {
		r := protected(t)
		r.write("AGENTS.md", weak)
		r.write("app.go", "package app // "+name+"\n")
		r.ok("git", args...)
		if r.committed("AGENTS.md") != rules || !strings.Contains(r.committed("app.go"), name) {
			t.Errorf("%s: wrong files were committed", name)
		}
		if r.read("AGENTS.md") != weak {
			t.Errorf("%s: the edit in the folder was touched", name)
		}
	}
	// New, deleted and linked rule files.
	r := protected(t)
	r.write("sub/CLAUDE.md", "new rule\n")
	r.write("a.go", "package a\n")
	r.ok("git", "add", "-A")
	r.ok("git", "commit", "-qm", "new")
	if _, code := r.try("git", "show", "HEAD:sub/CLAUDE.md"); code == 0 || r.read("sub/CLAUDE.md") != "new rule\n" {
		t.Fatal("a new rule file was committed, or lost")
	}
	os.RemoveAll(filepath.Join(r.dir, "sub"))
	os.Remove(filepath.Join(r.dir, "AGENTS.md"))
	r.write("a.go", "package a // 2\n")
	r.ok("git", "add", "-A")
	r.ok("git", "commit", "-qm", "delete")
	if r.committed("AGENTS.md") != rules {
		t.Fatal("the rule file was deleted")
	}
	r.link("a.go", "AGENTS.md")
	r.write("a.go", "package a // 3\n")
	r.ok("git", "add", "-A")
	r.ok("git", "commit", "-qm", "link")
	if !strings.Contains(r.committed("a.go"), "3") {
		t.Fatal("an ordinary file was held back")
	}
	if got := r.ok("git", "ls-tree", "HEAD", "AGENTS.md"); !strings.HasPrefix(got, "100644") || r.committed("AGENTS.md") != rules {
		t.Fatal(got)
	}
}

func TestQueueOnlyARuleChange(t *testing.T) {
	r := protected(t)
	before := r.count()
	r.write("AGENTS.md", weak)
	out := r.blocked("no commit was made", "git", "commit", "-qam", "only the rule")
	if !strings.Contains(out, "this is not an error") || r.count() != before {
		t.Fatal(out)
	}
	if out := r.ok(bin, "queue"); !strings.Contains(out, "+ Agents may ask") {
		t.Fatal(out)
	}
}

// Leaving a file out of a merge would mark it as merged and lose it for good.
func TestQueueNeverParksPartOfAMerge(t *testing.T) {
	r := protected(t)
	r.ok("git", "checkout", "-qb", "agent")
	r.write("AGENTS.md", weak)
	r.write("b.go", "package b\n")
	r.ok("git", "add", "-A")
	r.ok("git", "commit", "-qnm", "agent work")
	r.ok("git", "checkout", "-q", "main")
	r.write("c.go", "package c\n")
	r.commitAll("main moved on")
	before := r.count()
	r.blocked("BLOCKED", "git", "merge", "-q", "--no-edit", "agent")
	r.blocked("part of a merge", "git", "commit", "-qm", "finish the merge")
	if r.count() != before || r.committed("AGENTS.md") != rules {
		t.Fatal("an unapproved rule was merged")
	}
	r.ok("git", "merge", "--abort")

	// The same for a cherry-pick or rebase that stopped half-way.
	for _, how := range []string{"cherry-pick", "rebase"} {
		r := protected(t)
		r.ok("git", "checkout", "-qb", "agent")
		r.write("AGENTS.md", weak)
		r.write("app.go", "package app // theirs\n")
		r.ok("git", "add", "-A")
		r.ok("git", "commit", "-qnm", "agent work")
		r.ok("git", "checkout", "-q", "main")
		r.write("app.go", "package app // ours\n")
		r.commitAll("main moved on")
		if how == "rebase" {
			r.ok("git", "checkout", "-q", "agent")
			r.blocked("CONFLICT", "git", "rebase", "main")
		} else {
			r.blocked("CONFLICT", "git", "cherry-pick", "agent")
		}
		r.write("app.go", "package app // both\n")
		r.ok("git", "add", "-A")
		r.blocked("part of a merge, rebase, cherry-pick", "git", "commit", "-qm", "resolved")
	}
}

// A rule file that newly pulls in ordinary files holds back only itself.
func TestQueueHoldsBackAsLittleAsPossible(t *testing.T) {
	r := protected(t)
	r.write("AGENTS.md", rules+"@docs/guide.md\n")
	r.write("docs/guide.md", "a long guide\n")
	r.write("app.go", "package app // 2\n")
	r.ok("git", "add", "-A")
	r.ok("git", "commit", "-qm", "docs")
	if r.committed("docs/guide.md") != "a long guide\n" || r.committed("AGENTS.md") != rules {
		t.Fatal("wrong files were held back")
	}
	r.approve("use the guide") // the guide is a rule from now on
	r.commitAll("approved")
	r.write("docs/guide.md", "another guide\n")
	r.write("app.go", "package app // 3\n")
	r.ok("git", "commit", "-qam", "x")
	if r.committed("docs/guide.md") != "a long guide\n" || !strings.Contains(r.committed("app.go"), "3") {
		t.Fatal("a pulled-in rule was not held back")
	}
}

// If the change is already in an earlier commit, the message must contain
// commands that really let the agent carry on.
func TestQueueWayBackWorks(t *testing.T) {
	r := protected(t)
	r.write("AGENTS.md", weak)
	r.write("sub/AGENTS.md", "never approved\n")
	r.ok("git", "add", "-A")
	r.ok("git", "commit", "-qnm", "skipped the check")
	r.write("app.go", "package app // more\n")
	r.ok("git", "add", "-A")
	out := r.blocked("an earlier commit on this branch already has it", "git", "commit", "-qm", "go on")
	cmds := regexp.MustCompile(`(?m)^  (cp|git rm) .*$`).FindAllString(out, -1)
	if len(cmds) != 2 {
		t.Fatalf("%q\n%s", cmds, out)
	}
	for _, c := range cmds {
		r.ok("sh", "-c", strings.TrimSpace(c))
	}
	r.ok("git", "commit", "-qm", "go on")
	if r.committed("AGENTS.md") != rules || !strings.Contains(r.committed("app.go"), "more") {
		t.Fatal("not back to the approved rules")
	}
}

// Damage to the approvals themselves is never parked or let through.
func TestQueueDoesNotSoftenTampering(t *testing.T) {
	r := protected(t)
	recs, _ := filepath.Glob(filepath.Join(r.dir, ".ruleseal/approvals/*"))
	for _, p := range recs {
		os.Remove(p)
	}
	r.write("AGENTS.md", weak)
	r.write("app.go", "package app // x\n")
	r.ok("git", "add", "-A")
	r.blocked("was removed", "git", "commit", "-qm", "x")
	r.ok("git", "reset", "-q", "--hard")
	// A broken approval next to a rule change stops the whole commit.
	r.write(".ruleseal/approvals/0123456789abcdef.json", "{}")
	r.write("AGENTS.md", weak)
	r.write("app.go", "package app // y\n")
	r.ok("git", "add", "-A")
	r.blocked("cannot be read as an approval", "git", "commit", "-qm", "x")
	r.ok("git", "reset", "-q", "--hard")
	// An own key does not get a rule past it either.
	a := attacker(r)
	a.keyOf("agent passphrase")
	r.write("AGENTS.md", weak)
	if out, code := a.terminal([]string{"agent passphrase"}, "approve", "-m", "x"); code == 0 {
		t.Fatal(out)
	}
}

// Agents often work in worktrees that are deleted afterwards.
func TestQueueSurvivesADeletedWorktree(t *testing.T) {
	r := protected(t)
	wt := &repo{t, filepath.Join(t.TempDir(), "wt"), r.home}
	r.ok("git", "worktree", "add", "-q", wt.dir, "-b", "agent-7")
	wt.write("AGENTS.md", rules+"Lesson learned.\n")
	wt.write("d.go", "package d\n")
	wt.commitAll("work")
	r.ok("git", "worktree", "remove", "--force", wt.dir)
	out := r.ok(bin, "queue")
	if !strings.Contains(out, "+ Lesson learned.") || !strings.Contains(out, "agent-7") || !strings.Contains(out, "kept in the queue") {
		t.Fatal(out)
	}
	id := regexp.MustCompile(`(?m)^[0-9a-f]{8}`).FindString(out)
	r.write("AGENTS.md", rules+"My own unfinished edit.\n")
	r.blocked("other changes in this folder", bin, "queue", "take", id)
	r.write("AGENTS.md", rules)
	r.ok(bin, "queue", "take", id)
	r.blocked("AGENTS.md: changed since it was approved", bin, "check") // taking approves nothing
	r.approve("good lesson")
	r.commitAll("approve it")
	if out := r.ok(bin, "queue"); !strings.Contains(out, "No rule changes") {
		t.Fatal(out)
	}
	r.write("AGENTS.md", weak)
	r.write("d.go", "package d // 2\n")
	r.commitAll("again")
	id = regexp.MustCompile(`(?m)^[0-9a-f]{8}`).FindString(r.ok(bin, "queue"))
	r.ok(bin, "queue", "drop", id)
	if out := r.ok(bin, "queue"); !strings.Contains(out, "No rule changes") {
		t.Fatal(out)
	}
}

// Anyone can write to the queue, so it must not become a way to write elsewhere
// or to hide text from the person reading it.
func TestQueueIsNotTrusted(t *testing.T) {
	r := protected(t)
	outside := t.TempDir()
	r.link(outside, "linked")
	put := func(p, text string) {
		r.write(".git/ruleseal/queue/aaaaaaaa.json", string(encodeJSON(Waiting{Path: p, Kind: kindFile, Text: []byte(text), Time: "x\x1b[2J", Branch: "b\x1b[2J"})))
	}
	for _, p := range []string{"../evil.md", outside + "/evil.md", "linked/AGENTS.md", ".git/hooks/pre-commit", ".GIT/config", ".ruleseal/config.json", "a/../../AGENTS.md", "", "."} {
		put(p, "evil\n")
		r.blocked("not a safe place", bin, "queue", "take", "aaaaaaaa")
	}
	if left, _ := os.ReadDir(outside); len(left) > 0 {
		t.Fatal(left)
	}
	put("AGENTS.md", "hidden\x1b[2K\u200b\n")
	if out := r.ok(bin, "queue"); strings.Contains(out, "\x1b") || !strings.Contains(out, "hidden<U+001B>[2K<U+200B>") {
		t.Fatalf("%q", out)
	}
	r.write(".git/ruleseal/queue/aaaaaaaa.json", "{")
	r.blocked("is damaged; delete it", bin, "queue")
	r.ok("git", "checkout", "-q", "AGENTS.md")
	r.write("app.go", "package app // damaged queue does not stop work\n")
	r.ok("git", "commit", "-qm", "x", "app.go")
}
