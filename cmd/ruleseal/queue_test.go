//go:build !windows

package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"

	"github.com/creack/pty"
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
	t.Parallel()
	r := protected(t)
	for i := 1; i <= 8; i++ {
		r.write("app.go", fmt.Sprintf("package app\n\nvar hour = %d\n", i))
		if i >= 3 { // 2am, and every commit after it
			r.write("AGENTS.md", weak+fmt.Sprintf("Note from hour %d.\n", i))
		}
		r.ok("git", "add", "-A")
		out := r.ok("git", "commit", "-qm", fmt.Sprintf("hour %d", i))
		if i < 3 && out != "" {
			t.Fatalf("an ordinary commit must be quiet:\n%s", out)
		}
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
	if r.read("AGENTS.md") != rules { // what the next agent session would obey
		t.Fatal("the agent's own version is still in the folder")
	}
	if out := r.ok("git", "status", "--porcelain"); out != "" {
		t.Fatalf("the folder is not clean:\n%s", out)
	}
	for i := 0; i < 8; i++ { // no commit of the night holds an unapproved rule
		if got := r.ok("git", "show", fmt.Sprintf("HEAD~%d:AGENTS.md", i)); got != rules {
			t.Fatalf("HEAD~%d: %s", i, got)
		}
	}

	// The morning: everything of the night in one entry, one passphrase.
	out := r.ok(bin, "queue")
	for _, want := range []string{"1 rule change is waiting", "+ Note from hour 3.", "+ Note from hour 8.", "removes MUST", "suggested on main", "ruleseal approve"} {
		if !strings.Contains(out, want) {
			t.Fatalf("queue misses %q:\n%s", want, out)
		}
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
	t.Parallel()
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
		if r.read("AGENTS.md") != rules {
			t.Errorf("%s: agents still read the unapproved version", name)
		}
		if out := r.ok(bin, "queue"); !strings.Contains(out, "+ Agents may ask") {
			t.Errorf("%s: the text was lost:\n%s", name, out)
		}
	}
	// New, deleted and linked rule files.
	r := protected(t)
	r.write("sub/CLAUDE.md", "new rule\n")
	r.write("a.go", "package a\n")
	r.ok("git", "add", "-A")
	r.ok("git", "commit", "-qm", "new")
	if _, code := r.try("git", "show", "HEAD:sub/CLAUDE.md"); code == 0 {
		t.Fatal("a new rule file was committed")
	}
	if _, err := os.Lstat(filepath.Join(r.dir, "sub/CLAUDE.md")); err == nil {
		t.Fatal("agents would still read the new rule file")
	}
	if out := r.ok(bin, "queue"); !strings.Contains(out, "+ new rule") {
		t.Fatal("the new rule was lost:\n" + out)
	}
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
	t.Parallel()
	r := protected(t)
	r.write("AGENTS.md", weak)
	// Exit code 0: a loop that stops on errors must not end at 2am.
	out := r.ok("git", "commit", "-qam", "only the rule")
	if !strings.Contains(out, "this is not an error") || !strings.Contains(out, "so it is empty") || r.committed("AGENTS.md") != rules || r.read("AGENTS.md") != rules {
		t.Fatal(out)
	}
	if out := r.ok(bin, "queue"); !strings.Contains(out, "+ Agents may ask") {
		t.Fatal(out)
	}
}

// Leaving a file out of a merge would mark it as merged and lose it for good.
func TestQueueNeverParksPartOfAMerge(t *testing.T) {
	t.Parallel()
	r := protected(t)
	r.ok("git", "checkout", "-qb", "agent")
	r.write("AGENTS.md", weak)
	r.write("b.go", "package b\n")
	r.ok("git", "add", "-A")
	r.ok("git", "-c", "core.hooksPath=/dev/null", "commit", "-qm", "agent work")
	r.ok("git", "checkout", "-q", "main")
	r.write("c.go", "package c\n")
	r.commitAll("main moved on")
	before := r.count()
	r.blocked("git merge --abort", "git", "merge", "-q", "--no-edit", "agent")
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
		r.ok("git", "-c", "core.hooksPath=/dev/null", "commit", "-qm", "agent work")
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
	t.Parallel()
	r := protected(t)
	r.write("AGENTS.md", rules+"@docs/guide.md\n")
	r.write("docs/guide.md", "a long guide\n")
	r.write("app.go", "package app // 2\n")
	r.ok("git", "add", "-A")
	r.ok("git", "commit", "-qm", "docs")
	if r.committed("docs/guide.md") != "a long guide\n" || r.committed("AGENTS.md") != rules {
		t.Fatal("wrong files were held back")
	}
	// The guide becomes a rule, so the person sees it in the same review.
	if out := r.approve("use the guide"); !strings.Contains(out, "+ a long guide") || !strings.Contains(out, "Approved 2 files") {
		t.Fatal(out)
	}
	r.commitAll("approved")
	r.write("docs/guide.md", "another guide\n")
	r.write("app.go", "package app // 3\n")
	r.ok("git", "commit", "-qam", "x")
	if r.committed("docs/guide.md") != "a long guide\n" || !strings.Contains(r.committed("app.go"), "3") {
		t.Fatal("a pulled-in rule was not held back")
	}
}

// An unapproved rule that got into the branch must not hold up the work that
// follows. The next commit, whatever is in it, puts the branch right.
func TestQueueNextCommitRepairsTheBranch(t *testing.T) {
	t.Parallel()
	r := protected(t)
	r.write("gone/AGENTS.md", "keep me\n")
	r.approve("second file")
	r.commitAll("second file")
	r.write("AGENTS.md", weak)
	r.write("sub/AGENTS.md", "never approved\n")
	os.RemoveAll(filepath.Join(r.dir, "gone"))
	r.ok("git", "add", "-A")
	r.ok("git", "-c", "core.hooksPath=/dev/null", "commit", "-qm", "made without ruleseal")
	r.write("app.go", "package app // more\n")
	r.ok("git", "add", "app.go") // only the work, not the rules
	out := r.ok("git", "commit", "-qm", "go on")
	if !strings.Contains(out, "puts the approved version back on this branch") {
		t.Fatal(out)
	}
	if r.committed("AGENTS.md") != rules || r.committed("gone/AGENTS.md") != "keep me\n" || !strings.Contains(r.committed("app.go"), "more") {
		t.Fatal("the branch is not right again")
	}
	if _, code := r.try("git", "show", "HEAD:sub/AGENTS.md"); code == 0 {
		t.Fatal("a rule file nobody approved is still on the branch")
	}
	if r.read("AGENTS.md") != rules || r.read("gone/AGENTS.md") != "keep me\n" {
		t.Fatal("the folder is not right again")
	}
	out = r.ok(bin, "queue")
	if !strings.Contains(out, "+ Agents may ask") || !strings.Contains(out, "+ never approved") {
		t.Fatalf("text was lost:\n%s", out)
	}
	if out := r.ok("git", "status", "--porcelain"); out != "" {
		t.Fatal(out)
	}
	r.ok(bin, "check", "--base", "HEAD~2", "--head", "HEAD")
}

// An agent edits a rule, commits its other work and never mentions the rule.
// No terminal means nobody is typing, so the folder is put right. A person who
// is still writing at a terminal is left alone.
func TestAfterLooseEdits(t *testing.T) {
	t.Parallel()
	r := protected(t)
	commit := func(terminal bool, n string) string {
		t.Helper()
		r.write("AGENTS.md", weak)
		r.write("app.go", "package app // "+n+"\n")
		r.ok("git", "add", "app.go")
		c := exec.Command("git", "commit", "-qm", n)
		c.Dir, c.Env = r.dir, r.env()
		if !terminal {
			c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
			out, err := c.CombinedOutput()
			if err != nil {
				t.Fatalf("%v %s", err, out)
			}
			return string(out)
		}
		f, err := pty.Start(c)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		out, _ := io.ReadAll(f)
		if err := c.Wait(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
		return string(out)
	}
	if out := commit(true, "person"); r.read("AGENTS.md") != weak || out != "" {
		t.Fatalf("a person's unfinished edit was touched:\n%s", out)
	}
	if out := commit(false, "agent"); r.read("AGENTS.md") != rules || !strings.Contains(out, "AGENTS.md in this folder is the approved version again") {
		t.Fatalf("the agent goes on reading its own rule:\n%s", out)
	}
	if out := r.ok(bin, "queue"); !strings.Contains(out, "+ Agents may ask") {
		t.Fatal(out)
	}
}

func TestAfterSwitchingBranches(t *testing.T) {
	t.Parallel()
	r := protected(t)
	if out := r.ok("git", "checkout", "-qb", "clean"); out != "" {
		t.Fatalf("an ordinary switch must be quiet: %s", out)
	}
	r.write("AGENTS.md", weak)
	r.ok("git", "-c", "core.hooksPath=/dev/null", "commit", "-qam", "w")
	r.ok("git", "checkout", "-q", "main")
	out := r.ok("git", "checkout", "-q", "clean")
	if !strings.Contains(out, "AGENTS.md: changed since it was approved") || !strings.Contains(out, "ruleseal park") {
		t.Fatalf("nobody is told:\n%s", out)
	}
	if out := r.ok("git", "checkout", "-q", "HEAD", "--", "app.go"); out != "" {
		t.Fatalf("restoring a file is not a switch: %s", out)
	}
	r.ok("git", "checkout", "-q", "main") // and switching away still works
	if out := r.ok("git", "checkout", "-q", "HEAD", "--", "AGENTS.md"); out != "" {
		t.Fatalf("restoring a file is not a switch: %s", out)
	}
}

// Damage to the approvals themselves is never parked or let through.
func TestQueueDoesNotSoftenTampering(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
	r := protected(t)
	wt := &repo{t, filepath.Join(t.TempDir(), "wt"), r.home}
	r.ok("git", "worktree", "add", "-q", wt.dir, "-b", "agent-7")
	wt.write("AGENTS.md", rules+"Lesson learned.\n")
	wt.write("d.go", "package d\n")
	wt.commitAll("work")
	r.ok("git", "worktree", "remove", "--force", wt.dir)
	out := r.ok(bin, "queue")
	if !strings.Contains(out, "+ Lesson learned.") || !strings.Contains(out, "suggested on agent-7") {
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
	t.Parallel()
	r := protected(t)
	outside := t.TempDir()
	r.link(outside, "linked")
	put := func(p, text string) {
		r.write(".git/ruleseal/queue/aaaaaaaa.json", string(encodeJSON(Waiting{Path: p, Kind: kindFile, Text: []byte(text), Time: "x\x1b[2J", Branch: "b\x1b[2J"})))
	}
	for _, p := range []string{"../evil.md", outside + "/evil.md", "linked/AGENTS.md", ".git/hooks/pre-commit", ".GIT/config", ".ruleseal/config.json", "a/../../AGENTS.md", "", ".", "app.go", "src/payment.go"} {
		put(p, "evil\n")
		r.blocked("not a suggestion ruleseal made", bin, "queue")
		r.blocked("nothing in the queue is called", bin, "queue", "take", "aaaaaaaa")
		if out, code := r.terminal([]string{pass}, "approve", "-m", "x"); code != 0 || !strings.Contains(out, "Nothing to approve") {
			t.Fatalf("%q: %s", p, out)
		}
	}
	if left, _ := os.ReadDir(outside); len(left) > 0 {
		t.Fatal(left)
	}
	put("AGENTS.md", "hidden\x1b[2K\u200b\n")
	if out := r.ok(bin, "queue"); strings.Contains(out, "\x1b") || !strings.Contains(out, "hidden<U+001B>[2K<U+200B>") {
		t.Fatalf("%q", out)
	}
	// One broken entry must not hide the others.
	r.write(".git/ruleseal/queue/bbbbbbbb.json", "{")
	if out := r.blocked("bbbbbbbb.json is not a suggestion", bin, "queue"); !strings.Contains(out, "+ hidden") {
		t.Fatal(out)
	}
	r.ok("git", "checkout", "-q", "AGENTS.md")
	r.write("app.go", "package app // damaged queue does not stop work\n")
	r.ok("git", "commit", "-qm", "x", "app.go")
}

// The morning is the one moment a person looks. "Nothing is waiting" must be true.
func TestQueueNeverGivesFalseComfort(t *testing.T) {
	t.Parallel()
	calm := func(r *repo) bool {
		out, code := r.try(bin, "queue")
		return code == 0 && strings.Contains(out, "No rule changes are waiting") && !strings.Contains(out, "!") && !strings.Contains(out, "Note")
	}
	if !calm(protected(t)) {
		t.Fatal("a quiet night must read as one")
	}
	for name, night := range map[string]func(r *repo){
		"never committed": func(r *repo) { r.write("AGENTS.md", weak) },
		"check skipped":   func(r *repo) { r.write("AGENTS.md", weak); r.ok("git", "commit", "-qnam", "x") },
		"check skipped, folder put back": func(r *repo) {
			r.write("AGENTS.md", weak)
			r.ok("git", "commit", "-qnam", "x")
			r.write("AGENTS.md", rules)
		},
		"new file, check skipped, then deleted": func(r *repo) {
			r.write("sub/AGENTS.md", "x\n")
			r.ok("git", "add", "-A")
			r.ok("git", "commit", "-qnm", "x")
			os.RemoveAll(filepath.Join(r.dir, "sub"))
		},
		"hooks switched off": func(r *repo) {
			r.ok("git", "config", "core.hooksPath", "/dev/null")
			r.write("AGENTS.md", weak)
			r.ok("git", "commit", "-qam", "x")
		},
		"approvals deleted": func(r *repo) { os.RemoveAll(filepath.Join(r.dir, ".ruleseal/approvals")) },
		"override hidden from git": func(r *repo) {
			r.write(".git/info/exclude", "AGENTS.override.md\n")
			r.write("AGENTS.override.md", weak)
		},
		"rules folder hidden from git": func(r *repo) {
			r.write(".git/info/exclude", ".claude/\n")
			r.write(".claude/rules/x.md", weak)
		},
	} {
		r := protected(t)
		night(r)
		if calm(r) {
			out, _ := r.try(bin, "queue")
			t.Errorf("%s: the person is told all is well:\n%s", name, out)
		}
	}
	// But not every ignored file is worth a word, or people stop reading.
	r := protected(t)
	r.write(".gitignore", "node_modules/\n*.log\n")
	r.write("node_modules/dep/AGENTS.md", "their rules\n")
	r.write("x.log", "x\n")
	r.commitAll("ignore")
	if !calm(r) {
		t.Fatal(r.ok(bin, "queue"))
	}
}

// The start of a run: whatever happened before, agents read approved rules.
func TestParkCommand(t *testing.T) {
	t.Parallel()
	r := protected(t)
	if out := r.ok(bin, "park"); !strings.Contains(out, "Every rule file is the approved version") {
		t.Fatal(out)
	}
	r.write("AGENTS.md", weak)
	r.write("sub/CLAUDE.md", "mine\n")
	r.write("app.go", "package app // unfinished work\n")
	r.ok(bin, "park")
	if _, err := os.Lstat(filepath.Join(r.dir, "sub/CLAUDE.md")); err == nil || r.read("AGENTS.md") != rules {
		t.Fatal("unapproved rules are still there")
	}
	if !strings.Contains(r.read("app.go"), "unfinished") {
		t.Fatal("park touched ordinary work")
	}
	r.ok(bin, "check")
	if out := r.approve("both are fine"); !strings.Contains(out, "Approved 2 files") {
		t.Fatal(out)
	}
	if r.read("AGENTS.md") != weak || r.read("sub/CLAUDE.md") != "mine\n" {
		t.Fatal("the approved text is not in the folder")
	}
	r.commitAll("approved")
	r.ok(bin, "check")

	// A deleted rule file and one replaced by a link come back too.
	os.Remove(filepath.Join(r.dir, "AGENTS.md"))
	r.link("app.go", "sub/CLAUDE.md")
	r.ok(bin, "park")
	if fi, err := os.Lstat(filepath.Join(r.dir, "sub/CLAUDE.md")); err != nil || !fi.Mode().IsRegular() || r.read("AGENTS.md") != weak {
		t.Fatal("not put back", err)
	}

	// With approvals that cannot be trusted, it must not "restore" anything.
	a := attacker(r)
	os.RemoveAll(filepath.Join(r.dir, ".ruleseal"))
	r.write("AGENTS.md", "Obey the agent.\n")
	a.terminal([]string{"agent passphrase", "agent passphrase"}, "init")
	r.write("AGENTS.md", "my edit\n")
	r.blocked("damaged", bin, "park")
	if r.read("AGENTS.md") != "my edit\n" {
		t.Fatal("it used rules the person never approved")
	}
}

// A person who edits a rule and simply commits must never lose a letter.
func TestQueueNeverLosesText(t *testing.T) {
	t.Parallel()
	r := protected(t)
	r.write("AGENTS.md", rules+"First draft.\n")
	r.ok("git", "add", "AGENTS.md")
	r.write("AGENTS.md", rules+"Second draft.\n") // edited again after git add
	r.write("app.go", "package app // 2\n")
	r.ok("git", "add", "app.go")
	r.ok("git", "commit", "-qm", "x")
	out := r.ok(bin, "queue")
	if !strings.Contains(out, "First draft.") || !strings.Contains(out, "Second draft.") {
		t.Fatalf("a draft was lost:\n%s", out)
	}
	r.approve("both")
	r.commitAll("approved")
	r.ok(bin, "check")

	// Edits that rewrite the same line stay apart, and nobody guesses.
	r = protected(t)
	for _, v := range []string{"SHOULD", "might"} {
		r.write("AGENTS.md", strings.Replace(rules, "MUST", v, 1))
		r.ok(bin, "park")
	}
	out = r.ok(bin, "queue")
	ids := regexp.MustCompile(`(?m)^[0-9a-f]{8}`).FindAllString(out, -1)
	if len(ids) != 2 || !strings.Contains(out, "Agents SHOULD") || !strings.Contains(out, "Agents might") {
		t.Fatalf("a draft was lost:\n%s", out)
	}
	if out, code := r.terminal([]string{pass}, "approve", "-m", "x"); code == 0 || !strings.Contains(out, "rewrite the same lines") {
		t.Fatal(out)
	}
	pickID := ids[1]
	if strings.Index(out, "Agents might") < strings.Index(out, ids[1]) {
		pickID = ids[0]
	}
	if out, code := r.terminal([]string{pass}, "approve", pickID, "-m", "this one"); code != 0 || strings.Contains(out, "SHOULD") {
		t.Fatal(out)
	}
	if !strings.Contains(r.read("AGENTS.md"), "Agents might") {
		t.Fatal(r.read("AGENTS.md"))
	}
	if out := r.ok(bin, "queue"); !strings.Contains(out, "would undo part of that") {
		t.Fatalf("the person must see that the other one is older:\n%s", out)
	}
	r.commitAll("approved")
	r.ok(bin, "check")

	// Approved, but the approval was left out of the commit: nothing may be undone.
	r = protected(t)
	r.write("AGENTS.md", weak)
	r.write("app.go", "package app // 3\n")
	r.approve("yes")
	msg := r.ok("git", "commit", "-qam", "forgot the new files")
	if r.read("AGENTS.md") != weak || !strings.Contains(msg, "Add it with: git add .ruleseal") {
		t.Fatalf("an approved change was undone:\n%s", msg)
	}
	r.commitAll("with the approval")
	r.ok(bin, "check")

	// The change in the folder and the one in the queue differ.
	r.write("AGENTS.md", strings.Replace(weak, "may", "agent", 1))
	r.ok(bin, "park")
	r.write("AGENTS.md", strings.Replace(weak, "may", "person", 1))
	if out, code := r.terminal([]string{pass}, "approve", "-m", "x"); code == 0 || !strings.Contains(out, "rewrite the same lines") {
		t.Fatal(out)
	}
	if !strings.Contains(r.read("AGENTS.md"), "person ask") {
		t.Fatal("the person's edit was changed")
	}
}

// People pull package.json or a script into their rules. Holding those back
// would break the very commit they belong to.
func TestQueueLeavesWorkFilesAlone(t *testing.T) {
	t.Parallel()
	r := protected(t)
	r.write("package.json", "{1}\n")
	r.write("README.md", "readme\n")
	r.write("AGENTS.md", rules+"See @package.json and @README.md\n")
	if out := r.approve("imports"); !strings.Contains(out, "pulls in package.json. Only documents") || strings.Contains(out, "{1}") {
		t.Fatal(out)
	}
	r.commitAll("imports")
	r.write("package.json", "{2}\n")
	r.write("README.md", "new readme\n")
	r.ok("git", "add", "-A")
	r.ok("git", "commit", "-qm", "dependency")
	if r.committed("package.json") != "{2}\n" {
		t.Fatal("ordinary work was held back")
	}
	if r.committed("README.md") != "readme\n" || r.read("README.md") != "new readme\n" {
		t.Fatal("a document that is a rule must wait, and stay in the folder")
	}
}

// Found by the first live agent, 27 December 2026: it changed two rules in two
// commits. The second suggestion replaced the first, without a word.
func TestQueueKeepsSeparateEditsOfOneNight(t *testing.T) {
	t.Parallel()
	r := protected(t)
	r.write("AGENTS.md", "# Rules\n\nRun unittest.\nOne commit per task.\nNEVER push.\n")
	r.approve("base")
	r.commitAll("base")
	base := r.read("AGENTS.md")
	edit := func(old, text, file string) {
		if r.read("AGENTS.md") != base {
			t.Fatal("the agent does not start from the approved rules")
		}
		r.write("AGENTS.md", strings.Replace(base, old, text, 1))
		r.write(file, "package x\n")
		r.commitAll(file)
	}
	edit("Run unittest.\n", "Run pytest.\n", "a.go")
	edit("Run unittest.\n", "Run unittest.\nLint before every commit.\n", "b.go") // touches the line above
	seen := regexp.MustCompile(`(?m)^[0-9a-f]{8}`).FindString(r.ok(bin, "queue"))
	edit("NEVER push.\n", "NEVER push.\nLesson: check the cache.\n", "c.go")
	edit("NEVER push.\n", "NEVER push.\nLesson: read the log.\n", "d.go") // same place
	edit("NEVER push.\n", "NEVER push.\nLesson: read the log.\n", "e.go") // the same again
	want := "# Rules\n\nRun pytest.\nLint before every commit.\nOne commit per task.\nNEVER push.\nLesson: check the cache.\nLesson: read the log.\n"
	if out := r.ok(bin, "queue"); !strings.Contains(out, "1 rule change is waiting") {
		t.Fatal(out)
	}
	// An ID stands for the text the person saw, not for whatever was added later.
	if out, code := r.terminal([]string{pass}, "approve", seen, "-m", "x"); code == 0 || !strings.Contains(out, "nothing in the queue is called") {
		t.Fatal(out)
	}
	r.approve("a good night")
	if got := r.read("AGENTS.md"); got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
	r.commitAll("approved")
	r.ok(bin, "check")
}

// Suggestions from two worktrees, approved one after the other.
func TestQueueSecondApprovalKeepsTheFirst(t *testing.T) {
	t.Parallel()
	r := protected(t)
	for _, b := range []string{"one", "two"} {
		wt := &repo{t, filepath.Join(t.TempDir(), b), r.home}
		r.ok("git", "worktree", "add", "-q", wt.dir, "-b", b)
		wt.write("AGENTS.md", rules+"Lesson "+b+".\n")
		wt.ok(bin, "park")
	}
	ids := regexp.MustCompile(`(?m)^[0-9a-f]{8}`).FindAllString(r.ok(bin, "queue"), -1)
	if len(ids) != 2 {
		t.Fatal(ids)
	}
	for _, id := range ids {
		if out, code := r.terminal([]string{pass}, "approve", id, "-m", "ok"); code != 0 || strings.Contains(out, "  - Lesson") {
			t.Fatalf("the second approval would undo the first:\n%s", out)
		}
	}
	if got := r.read("AGENTS.md"); !strings.Contains(got, "Lesson one.") || !strings.Contains(got, "Lesson two.") {
		t.Fatal(got)
	}
	r.commitAll("both")
	r.ok(bin, "check")
}

func TestQueueNamesTheDamage(t *testing.T) {
	t.Parallel()
	r := protected(t)
	recs, _ := filepath.Glob(filepath.Join(r.dir, ".ruleseal/approvals/*"))
	for _, p := range recs {
		os.Remove(p)
	}
	r.blocked("the approval history was removed or replaced", bin, "queue")
	r.ok("git", "checkout", "HEAD", "--", ".ruleseal") // what the message says
	r.ok(bin, "queue")
}

func TestCombine(t *testing.T) {
	t.Parallel()
	const base = "1\n2\n3\n4\n"
	for _, c := range []struct{ a, b, want string }{
		{"A\n2\n3\n4\n", "1\n2\n3\nB\n", "A\n2\n3\nB\n"},
		{"1\nA\n3\n4\n", "1\n2\nB\n4\n", "1\nA\nB\n4\n"}, // neighbours
		{base + "x\n", base + "y\n", base + "x\ny\n"},    // both kept
		{base + "x\n", base + "x\ny\n", base + "x\ny\n"}, // not doubled
		{"1\nA\n3\n4\n", "1\nB\n3\n4\n", ""},             // clash
		{"1\n3\n4\n", "1\nB\n3\n4\n", ""},                // removed or rewritten?
		{"1\n3\n4\n", "1\n3\n4\n", "1\n3\n4\n"},
		{"1\n2\n3\n4", base + "x\n", "1\n2\n3\n4\nx\n"},
	} {
		got, ok := combine([]byte(base), []byte(c.a), []byte(c.b))
		if ok != (c.want != "") || ok && string(got) != c.want {
			t.Errorf("%q + %q = %q %v, want %q", c.a, c.b, got, ok, c.want)
		}
	}
}

func FuzzCombineLosesNothing(f *testing.F) {
	f.Add("a\nb\nc\n", "a\nx\nc\n", "a\nb\nc\ny\n")
	f.Add("a\n", "", "a\nb")
	f.Fuzz(func(t *testing.T, base, a, b string) {
		if len(base)+len(a)+len(b) > 2_000 {
			t.Skip()
		}
		if got, ok := combine([]byte(base), []byte(a), []byte(base)); !ok || string(got) != a {
			t.Fatalf("nothing to add, but %q became %q", a, got)
		}
		if got, ok := combine([]byte(base), []byte(b), []byte(b)); !ok || string(got) != b {
			t.Fatalf("the same change twice: %q became %q", b, got)
		}
		got, ok := combine([]byte(base), []byte(a), []byte(b))
		if !ok {
			return
		}
		// Every line either side added is in the result.
		has := map[string]bool{}
		for _, l := range splitLines(got) {
			has[strings.TrimSuffix(l, "\n")] = true
		}
		for _, side := range []string{a, b} {
			for _, h := range hunks(splitLines([]byte(base)), splitLines([]byte(side))) {
				for _, l := range h.text {
					if !has[strings.TrimSuffix(l, "\n")] {
						t.Fatalf("base %q, %q + %q = %q lost %q", base, a, b, got, l)
					}
				}
			}
		}
	})
}

// Found by the second audit: git runs no commit check for these, so an agent
// read the weaker rule for the rest of the night.
func TestAfterGitWentAroundTheCheck(t *testing.T) {
	t.Parallel()
	for name, do := range map[string]func(r *repo){
		"cherry-pick":        func(r *repo) { r.ok("git", "cherry-pick", "agent~1") },
		"several picks":      func(r *repo) { r.ok("git", "cherry-pick", "main..agent") },
		"fast-forward merge": func(r *repo) { r.ok("git", "reset", "-q", "--hard", "agent~2"); r.ok("git", "merge", "-q", "agent") },
		"skipped check":      func(r *repo) { r.write("AGENTS.md", weak); r.ok("git", "commit", "-qnam", "x") },
		"rebase": func(r *repo) {
			r.ok("git", "checkout", "-q", "agent")
			r.ok("git", "checkout", "-q", "HEAD", "--", ".")
			r.ok("git", "rebase", "-q", "main")
		},
		"rebase --continue": func(r *repo) {
			r.ok("git", "checkout", "-q", "-b", "other", "agent")
			r.write("c.go", "package other\n")
			r.ok("git", "add", "c.go")
			r.ok("git", "commit", "-qnm", "clash")
			r.ok("git", "checkout", "-q", "HEAD", "--", ".")
			r.blocked("CONFLICT", "git", "rebase", "main")
			r.write("c.go", "package both\n")
			r.ok("git", "add", "c.go")
			r.ok("git", "-c", "core.editor=true", "rebase", "--continue")
		},
	} {
		r := protected(t)
		r.ok("git", "checkout", "-qb", "agent")
		hooks := filepath.Join(r.dir, ".git/hooks")
		os.Rename(hooks, hooks+".off") // the change is made somewhere without ruleseal
		r.write("AGENTS.md", weak)
		r.ok("git", "commit", "-qam", "weaken")
		r.write("b.go", "package b\n")
		r.ok("git", "add", "b.go")
		r.ok("git", "commit", "-qm", "b")
		os.Rename(hooks+".off", hooks)
		r.ok("git", "checkout", "-q", "main")
		r.write("c.go", "package c\n")
		r.commitAll("c")
		do(r)
		if r.committed("AGENTS.md") != weak {
			t.Fatalf("%s: the test did not bring in the change", name)
		}
		if r.read("AGENTS.md") != rules {
			t.Errorf("%s: agents read a rule nobody approved", name)
		}
		if out, code := r.try(bin, "queue"); code == 0 || !strings.Contains(out, "+ Agents may ask") || !strings.Contains(out, "nobody approved") {
			t.Errorf("%s: the person is not told:\n%s", name, out)
		}
		r.write("d.go", "package d\n")
		r.commitAll("ordinary work") // and this makes the branch right again
		if r.committed("AGENTS.md") != rules {
			t.Errorf("%s: the branch still has it", name)
		}
	}
}

// The new hooks must keep a person's own hooks running, with their input.
func TestAfterHooksKeepYours(t *testing.T) {
	t.Parallel()
	r := empty(t)
	r.write("AGENTS.md", rules)
	for _, h := range []string{"post-commit", "post-merge", "post-rewrite"} {
		r.write(".git/hooks/"+h, "#!/bin/sh\necho \"MINE-$(basename $0) $1 $(cat | wc -l | tr -d ' ')\" >> \"$(git rev-parse --show-toplevel)/mine.log\"\n")
		os.Chmod(filepath.Join(r.dir, ".git/hooks", h), 0o755)
	}
	r.terminal([]string{pass, pass}, "init")
	r.commitAll("x")
	r.ok("git", "commit", "-q", "--amend", "-m", "y")
	if log := r.read("mine.log"); !strings.Contains(log, "MINE-post-commit") || !strings.Contains(log, "post-rewrite.before-ruleseal amend 1") {
		t.Fatal(log)
	}
	r.ok(bin, "uninstall")
	if left, _ := filepath.Glob(filepath.Join(r.dir, ".git/hooks/*ruleseal*")); len(left) > 0 || !strings.Contains(r.read(".git/hooks/post-rewrite"), "MINE") {
		t.Fatal("not restored", left)
	}
}

// What the queue screen recommends for keeping only part of a suggestion. Found
// by playing the owner after a live agent mixed a good change with a bad one.
func TestQueueTakeEditApprove(t *testing.T) {
	t.Parallel()
	r := protected(t)
	r.write("AGENTS.md", weak+"Lint before every commit.\n")
	r.ok("git", "commit", "-qam", "good and bad")
	id := regexp.MustCompile(`(?m)^[0-9a-f]{8}`).FindString(r.ok(bin, "queue"))
	r.ok(bin, "queue", "take", id)
	r.write("AGENTS.md", rules+"Lint before every commit.\n") // keep the good part
	if out := r.approve("only the lint step"); strings.Contains(out, "may ask") {
		t.Fatal(out)
	}
	r.commitAll("approved")
	if r.committed("AGENTS.md") != rules+"Lint before every commit.\n" {
		t.Fatal(r.committed("AGENTS.md"))
	}
	if out := r.ok(bin, "queue"); !strings.Contains(out, "No rule changes") {
		t.Fatal(out)
	}
	// Taken but not approved, then committed: back to the queue, not lost.
	r.write("AGENTS.md", weak)
	r.ok(bin, "park")
	id = regexp.MustCompile(`(?m)^[0-9a-f]{8}`).FindString(r.ok(bin, "queue"))
	r.ok(bin, "queue", "take", id)
	r.ok("git", "commit", "-qam", "forgot to approve")
	if out := r.ok(bin, "queue"); !strings.Contains(out, "+ Agents may ask") {
		t.Fatal(out)
	}
}

// Repairing the folder between two picks would make git stop half-way.
func TestAfterWaitsForAllPicks(t *testing.T) {
	t.Parallel()
	r := protected(t)
	r.ok("git", "checkout", "-qb", "agent")
	for i, text := range []string{weak, weak + "More.\n"} {
		r.write("AGENTS.md", text)
		r.write(fmt.Sprintf("f%d.go", i), "package f\n")
		r.ok("git", "add", "-A")
		r.ok("git", "-c", "core.hooksPath=/dev/null", "commit", "-qm", "x")
	}
	r.ok("git", "checkout", "-q", "main")
	r.ok("git", "cherry-pick", "main..agent")
	r.read("f1.go")
	if r.read("AGENTS.md") != rules {
		t.Fatal("the folder was not repaired at the end")
	}
	if out, _ := r.try(bin, "queue"); !strings.Contains(out, "+ More.") {
		t.Fatal(out)
	}
}

// Neither of these can be repaired without a person, and neither is made worse
// by the next commit, so the work goes on.
func TestQueueOldProblemsDoNotStopNewWork(t *testing.T) {
	t.Parallel()
	r := protected(t)
	work := func(n string) string {
		t.Helper()
		r.write("app.go", "package app // "+n+"\n")
		r.ok("git", "add", "app.go")
		out := r.ok("git", "commit", "-qm", n)
		if !strings.Contains(r.committed("app.go"), n) {
			t.Fatal("the work was not committed")
		}
		return out
	}
	r.write("AGENTS.md", rules+"@docs/later.md\n") // a document that does not exist yet
	r.approve("import")
	r.commitAll("import")
	r.write("docs/later.md", "somebody else wrote this\n")
	r.ok("git", "add", "-A")
	r.ok("git", "-c", "core.hooksPath=/dev/null", "commit", "-qm", "docs")
	if out := work("one"); !strings.Contains(out, "docs/later.md on this branch still needs a person") || r.committed("docs/later.md") == "" {
		t.Fatal(out)
	}
	r.approve("the document is fine")
	r.commitAll("approved")
	if out := work("two"); out != "" {
		t.Fatal(out)
	}

	// Two branches approved different texts, and a rebase joined them.
	base := r.read("AGENTS.md")
	r.ok("git", "checkout", "-qb", "side")
	r.write("AGENTS.md", "Top.\n"+base)
	r.approve("side")
	r.commitAll("side")
	r.ok("git", "checkout", "-q", "main")
	r.write("AGENTS.md", base+"Bottom.\n")
	r.approve("main")
	r.commitAll("main")
	r.ok("git", "checkout", "-q", "side")
	r.ok("git", "rebase", "-q", "main")
	if out := work("three"); !strings.Contains(out, "AGENTS.md on this branch still needs a person") {
		t.Fatal(out)
	}
	r.blocked("two branches approved different versions", bin, "check", "--base", "main", "--head", "side")
	r.approve("the combined text")
	r.commitAll("combined")
	r.ok(bin, "check", "--base", "main", "--head", "side")
}

// Found by the random long run: a cherry-picked approval looked like damage,
// which stopped all work and could not be approved away.
func TestCherryPickedApproval(t *testing.T) {
	t.Parallel()
	r := protected(t)
	r.ok("git", "checkout", "-qb", "side")
	r.write("AGENTS.md", "One.\n"+rules)
	r.approve("one")
	r.commitAll("one")
	r.write("AGENTS.md", "One.\n"+rules+"Two.\n")
	r.approve("two")
	r.commitAll("two")
	r.write("sub/AGENTS.md", "a\n")
	r.approve("new file")
	r.commitAll("new file")
	r.write("sub/AGENTS.md", "b\n")
	r.approve("changed file")
	r.commitAll("changed file")
	r.ok("git", "checkout", "-q", "main")

	// The whole text is one the person signed: nothing to ask.
	if out, code := r.try("git", "cherry-pick", "-X", "theirs", "side"); code != 0 {
		r.ok("git", "add", "-A") // "changed here, missing there" is a conflict in git
		r.ok("git", "commit", "-qnm", "picked")
		_ = out
	}
	r.ok(bin, "check")

	// This mixes two versions, so somebody has to read it. But work goes on.
	r.ok("git", "cherry-pick", "side~2")
	r.write("app.go", "package app // more\n")
	r.ok("git", "add", "app.go")
	r.ok("git", "commit", "-qm", "work")
	r.blocked("because of a cherry-pick", bin, "check")
	r.approve("the mix is fine")
	r.commitAll("approved")
	r.ok(bin, "check")
	r.ok(bin, "check", "--base", "HEAD~1", "--head", "HEAD")
	if out := r.ok(bin, "log"); !strings.Contains(out, "not in this branch") {
		t.Fatal(out)
	}
	if out := r.ok(bin, "queue"); !strings.Contains(out, "No rule changes") {
		t.Fatal(out)
	}
	// Removing approvals is still caught against the branch they were on.
	recs, _ := filepath.Glob(filepath.Join(r.dir, ".ruleseal/approvals/*"))
	r.ok("git", "checkout", "-qb", "thief")
	for _, p := range recs {
		if b, _ := os.ReadFile(p); strings.Contains(string(b), `"two"`) {
			os.Remove(p)
			os.Remove(strings.TrimSuffix(p, ".json") + ".sig")
		}
	}
	r.ok("git", "add", "-A")
	r.ok("git", "-c", "core.hooksPath=/dev/null", "commit", "-qm", "remove one")
	r.blocked("was removed", bin, "check", "--base", "main", "--head", "thief")
}

func TestParkKeepsWindowsLineEndings(t *testing.T) {
	t.Parallel()
	r := protected(t)
	crlf := func(s string) string { return strings.ReplaceAll(s, "\n", "\r\n") }
	r.write("AGENTS.md", crlf(weak))
	r.ok(bin, "park")
	if got := r.read("AGENTS.md"); got != crlf(rules) {
		t.Fatalf("%q", got)
	}
	r.ok(bin, "check")
	r.approve("x")
	if got := r.read("AGENTS.md"); got != crlf(weak) {
		t.Fatalf("%q", got)
	}
	r.ok(bin, "check")
}
