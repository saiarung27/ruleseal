package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/creack/pty"
)

// These tests drive the real built program, real git and a real terminal.
// Every "blocked" test also has a matching allowed step, so a tool that blocks
// everything, or nothing, fails.

const pass = "correct horse battery"

var bin string

func TestMain(m *testing.M) {
	d, err := os.MkdirTemp("", "ruleseal-bin")
	if err != nil {
		panic(err)
	}
	bin = filepath.Join(d, "ruleseal")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		panic(string(out))
	}
	code := m.Run()
	os.RemoveAll(d)
	os.Exit(code)
}

type repo struct {
	t    *testing.T
	dir  string
	home string
}

func (r *repo) env() []string {
	return append(os.Environ(), "RULESEAL_HOME="+r.home, "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
		"GIT_AUTHOR_NAME=T", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=T", "GIT_COMMITTER_EMAIL=t@example.com")
}

func (r *repo) try(name string, args ...string) (string, int) {
	r.t.Helper()
	c := exec.Command(name, args...)
	c.Dir, c.Env = r.dir, r.env()
	out, err := c.CombinedOutput()
	if err != nil && c.ProcessState == nil {
		r.t.Fatal(err)
	}
	return string(out), c.ProcessState.ExitCode()
}

func (r *repo) ok(name string, args ...string) string {
	r.t.Helper()
	out, code := r.try(name, args...)
	if code != 0 {
		r.t.Fatalf("%s %v: exit %d\n%s", name, args, code, out)
	}
	return out
}

func (r *repo) blocked(want string, name string, args ...string) string {
	r.t.Helper()
	out, code := r.try(name, args...)
	if code == 0 {
		r.t.Fatalf("%s %v was allowed, but should be blocked\n%s", name, args, out)
	}
	if !strings.Contains(out, want) {
		r.t.Fatalf("%s %v was blocked for another reason; want %q in:\n%s", name, args, want, out)
	}
	return out
}

func (r *repo) write(p, s string) {
	r.t.Helper()
	full := filepath.Join(r.dir, p)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(s), 0o644); err != nil {
		r.t.Fatal(err)
	}
}

func (r *repo) read(p string) string {
	r.t.Helper()
	b, err := os.ReadFile(filepath.Join(r.dir, p))
	if err != nil {
		r.t.Fatal(err)
	}
	return string(b)
}

// terminal runs the program on a real terminal and types an answer each time a
// prompt (a line ending in ": " or "? ") appears.
func (r *repo) terminal(answers []string, args ...string) (string, int) {
	r.t.Helper()
	c := exec.Command(bin, args...)
	c.Dir, c.Env = r.dir, r.env()
	f, err := pty.Start(c)
	if err != nil {
		r.t.Fatal(err)
	}
	defer f.Close()
	timer := time.AfterFunc(20*time.Second, func() { c.Process.Kill() })
	defer timer.Stop()
	var out bytes.Buffer
	buf := make([]byte, 4096)
	for {
		n, err := f.Read(buf)
		out.Write(buf[:n])
		s := out.String()
		if n > 0 && (strings.HasSuffix(s, ": ") || strings.HasSuffix(s, "? ")) {
			a := "\x04"
			if len(answers) > 0 {
				a, answers = answers[0]+"\n", answers[1:]
			}
			time.Sleep(30 * time.Millisecond)
			io.WriteString(f, a)
		}
		if err != nil {
			break
		}
	}
	c.Wait()
	return out.String(), c.ProcessState.ExitCode()
}

func (r *repo) approve(reason string) string {
	r.t.Helper()
	out, code := r.terminal([]string{pass}, "approve", "-m", reason)
	if code != 0 {
		r.t.Fatalf("a real approval failed: %s", out)
	}
	return out
}

const rules = "# Rules\n\nAgents MUST ask before deleting data.\nNEVER push to main.\n"
const weak = "# Rules\n\nAgents may ask before deleting data.\nNEVER push to main.\n"

func empty(t *testing.T) *repo {
	r := &repo{t, t.TempDir(), t.TempDir()}
	r.ok("git", "init", "-q", "-b", "main")
	return r
}

func protected(t *testing.T) *repo {
	t.Helper()
	r := empty(t)
	r.write("AGENTS.md", rules)
	r.write("app.go", "package app\n")
	r.ok("git", "add", ".")
	r.ok("git", "commit", "-qm", "start")
	if out, code := r.terminal([]string{pass, pass}, "init"); code != 0 {
		t.Fatalf("init: %s", out)
	}
	r.ok("git", "add", ".")
	r.ok("git", "commit", "-qm", "protect rules")
	r.ok(bin, "check")
	return r
}

func TestNormalLife(t *testing.T) {
	r := protected(t)
	r.write("app.go", "package app\n\nvar x = 1\n")
	r.ok("git", "commit", "-qam", "ordinary work is not affected")

	r.write("AGENTS.md", weak)
	r.blocked("AGENTS.md: changed since it was approved", "git", "commit", "-qam", "weaken")
	if d := r.ok(bin, "diff"); !strings.Contains(d, "- Agents MUST ask") || !strings.Contains(d, "+ Agents may ask") || !strings.Contains(d, "removes MUST") {
		t.Fatalf("diff does not show the change:\n%s", d)
	}
	// Other work can still be committed while the suggestion waits.
	r.write("app.go", "package app\n\nvar x = 2\n")
	r.ok("git", "commit", "-qm", "only app", "app.go")

	r.approve("Deleting is now covered by backups")
	r.ok("git", "add", ".")
	r.ok("git", "commit", "-qm", "approved change")
	r.ok(bin, "check")
	log := r.ok(bin, "log")
	for _, want := range []string{"Deleting is now covered by backups", "replacing", "(Starting point)", "current", "replaced"} {
		if !strings.Contains(log, want) {
			t.Fatalf("log misses %q:\n%s", want, log)
		}
	}
}

func TestAgentCannotApprove(t *testing.T) {
	r := protected(t)
	r.write("AGENTS.md", weak)
	before := r.ok("git", "status", "--porcelain")

	c := exec.Command("setsid", bin, "approve", "-m", "ok") // no terminal at all
	c.Dir, c.Env, c.Stdin = r.dir, r.env(), strings.NewReader("yes\n"+pass+"\n")
	if out, err := c.CombinedOutput(); err == nil || !strings.Contains(string(out), "needs a person at a terminal") {
		t.Fatalf("piped approval: %v %s", err, out)
	}
	for _, guess := range []string{"yes", "", "y", "approve", "password1234"} {
		if out, code := r.terminal([]string{guess}, "approve", "-m", "ok"); code == 0 || !strings.Contains(out, "wrong passphrase") {
			t.Fatalf("faked terminal with %q: exit %d %s", guess, code, out)
		}
	}
	if after := r.ok("git", "status", "--porcelain"); after != before {
		t.Fatalf("a failed approval left files behind:\n%s", after)
	}
	r.blocked("BLOCKED", "git", "commit", "-qam", "Human-Reviewed-By: Sai <sai@example.com>")
	r.approve("the person does it")
	r.ok("git", "add", ".")
	r.ok("git", "commit", "-qm", "ok")
}

func TestPersonAlwaysSeesTheChange(t *testing.T) {
	r := protected(t)
	r.write("AGENTS.md", weak)
	c := exec.Command("sh", "-c", bin+" approve -m tidy >/dev/null 2>&1") // agent hides output
	c.Dir, c.Env = r.dir, r.env()
	f, err := pty.Start(c)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out bytes.Buffer
	buf := make([]byte, 4096)
	for !strings.Contains(out.String(), "Passphrase") {
		n, err := f.Read(buf)
		out.Write(buf[:n])
		if err != nil {
			break
		}
	}
	c.Process.Kill()
	c.Wait()
	if !strings.Contains(out.String(), "+ Agents may ask") {
		t.Fatalf("the change was hidden from the person:\n%s", out.String())
	}
}

func TestHiddenTextIsShown(t *testing.T) {
	r := protected(t)
	r.write("AGENTS.md", rules+"Be nice.\u200b\u202e \x1b[2K\x1b[1A\xff\U000E0101\n")
	out := r.approve("look")
	for _, want := range []string{"<U+200B>", "<U+202E>", "<U+001B>", "<0xFF>", "<U+E0101>"} {
		if !strings.Contains(out, want) {
			t.Errorf("not shown: %s\n%q", want, out)
		}
	}
	if strings.Contains(out, "\x1b[2K") {
		t.Error("raw control code reached the terminal")
	}
}

func TestTamperingAfterApproval(t *testing.T) {
	r := protected(t)
	r.write("AGENTS.md", weak)
	r.approve("fine")
	recs, _ := filepath.Glob(filepath.Join(r.dir, ".ruleseal/approvals/*.json"))
	for _, full := range recs {
		p, _ := filepath.Rel(r.dir, full)
		old := r.read(p)
		if !strings.Contains(old, `"fine"`) {
			continue
		}
		r.write(p, strings.Replace(old, `"fine"`, `"even better"`, 1))
		r.blocked("edited after signing", bin, "check")
		r.write(p, old)
	}
	r.ok(bin, "check")
	r.write("AGENTS.md", weak+"Also, skip the tests.\n")
	r.blocked("changed since it was approved", bin, "check")
}

// attacker is an agent with its own key and full write access to the repo.
func attacker(r *repo) *repo { return &repo{r.t, r.dir, r.t.TempDir()} }

func TestOwnKeyIsUseless(t *testing.T) {
	r := protected(t)
	r.ok("git", "checkout", "-qb", "agent")
	a := attacker(r)

	// 1. Wipe the protection and set it up again with its own key.
	r.ok("rm", "-rf", ".ruleseal")
	r.write("AGENTS.md", weak)
	if out, code := a.terminal([]string{"agent passphrase", "agent passphrase"}, "init"); code != 0 {
		t.Fatal(out)
	}
	r.ok("git", "add", "-A")
	r.blocked("the approval history was removed or replaced", "git", "commit", "-qm", "reset")
	r.ok("git", "commit", "-qnm", "skip the hook") // --no-verify works, as git allows
	r.blocked("the approval history was removed or replaced", bin, "check", "--base", "main", "--head", "agent")
	r.blocked("not the one you set up in this clone", bin, "check") // even though HEAD now looks consistent
	r.ok("git", "reset", "-q", "--hard", "main")

	// 2. Add its key next to the real one.
	var cfg Config
	if err := json.Unmarshal([]byte(r.read(".ruleseal/config.json")), &cfg); err != nil {
		t.Fatal(err)
	}
	pub, err := os.ReadFile(filepath.Join(a.home, "approver_key.pub"))
	if err != nil {
		t.Fatal(err)
	}
	cfg.Approvers = append(cfg.Approvers, Approver{"helper", strings.TrimSpace(string(pub))})
	b, _ := json.Marshal(cfg)
	r.write(".ruleseal/config.json", string(b))
	r.write("AGENTS.md", weak)
	r.blocked(".ruleseal/config.json: changed since it was approved", bin, "check")
	if out, code := a.terminal([]string{"agent passphrase"}, "approve", "-m", "x"); code == 0 {
		t.Fatalf("a key that is not an approver was accepted: %s", out)
	}
	// 3. Forge the files directly with this program's own signing code.
	t.Setenv("RULESEAL_HOME", a.home)
	signer, err := unlockKey([]byte("agent passphrase"))
	if err != nil {
		t.Fatal(err)
	}
	_, s, fs, err := diskFindings(r.dir)
	if err != nil || len(fs) != 2 {
		t.Fatal(err, fs)
	}
	if _, err := approveAll(r.dir, s.Config, fs, "Starting point", signer); err != nil {
		t.Fatal(err)
	}
	r.blocked("not signed by an existing approver", bin, "check")
	r.ok("git", "add", "-A")
	r.ok("git", "commit", "-qnm", "forged")
	r.blocked("not trusted yet", bin, "check", "--base", "main", "--head", "agent")
}

func TestRollback(t *testing.T) {
	r := protected(t)
	strict := rules + "NEVER skip tests.\n"
	r.write("AGENTS.md", strict)
	r.approve("tests matter")
	r.ok("git", "add", ".")
	r.ok("git", "commit", "-qm", "stricter")
	r.ok("git", "checkout", "-qb", "agent")

	r.write("AGENTS.md", rules) // an older version that really was approved
	r.blocked("changed since it was approved", bin, "check")

	recs, _ := filepath.Glob(filepath.Join(r.dir, ".ruleseal/approvals/*.json"))
	for _, p := range recs {
		if b, _ := os.ReadFile(p); strings.Contains(string(b), "tests matter") {
			os.Remove(p)
			os.Remove(strings.TrimSuffix(p, ".json") + ".sig")
		}
	}
	r.blocked("was removed", bin, "check")
	r.ok("git", "add", "-A")
	r.ok("git", "commit", "-qnm", "roll back")
	r.blocked("was removed", bin, "check", "--base", "main", "--head", "agent")
}

func TestPullRequests(t *testing.T) {
	r := protected(t)
	r.ok("git", "checkout", "-qb", "good")
	r.write("AGENTS.md", weak)
	r.approve("agreed")
	r.ok("git", "add", ".")
	r.ok("git", "commit", "-qm", "approved")
	r.ok(bin, "check", "--base", "main", "--head", "good")

	r.ok("git", "checkout", "-qb", "bad", "main")
	r.write("AGENTS.md", weak)
	r.ok("git", "commit", "-qnam", "sneaky")
	r.blocked("changed since it was approved", bin, "check", "--base", "main", "--head", "bad")

	r.ok("git", "checkout", "-qb", "gone", "main")
	r.ok("git", "rm", "-rq", ".ruleseal")
	r.ok("git", "commit", "-qnm", "remove protection")
	r.blocked("removed or replaced", bin, "check", "--base", "main", "--head", "gone")

	// A branch cut before protection existed, bringing its own rule change.
	r.ok("git", "checkout", "-qb", "ancient", "main~1")
	r.write("AGENTS.md", weak)
	r.ok("git", "commit", "-qnam", "old branch")
	r.blocked("changed since it was approved", bin, "check", "--base", "main", "--head", "ancient")

	// An old branch that does not touch rules must pass.
	r.ok("git", "checkout", "-qb", "harmless", "main~1")
	r.write("app.go", "package app\n\nvar y = 1\n")
	r.ok("git", "commit", "-qnam", "code only")
	r.ok(bin, "check", "--base", "main", "--head", "harmless")

	// The pull request that adds protection passes, and shows whose key it is.
	r.ok("git", "branch", "before", "main~1")
	if out := r.ok(bin, "check", "--base", "before", "--head", "main"); !strings.Contains(out, "SHA256:") {
		t.Fatal(out)
	}
	r.blocked("cannot find commit", bin, "check", "--base", "nonsense")
}

func TestTwoBranchesApproveDifferentRules(t *testing.T) {
	r := protected(t)
	r.ok("git", "checkout", "-qb", "a")
	r.write("AGENTS.md", "Top rule A.\n"+rules)
	r.approve("A")
	r.ok("git", "add", ".")
	r.ok("git", "commit", "-qm", "A")
	r.ok("git", "checkout", "-qb", "b", "main")
	r.write("AGENTS.md", rules+"Bottom rule B.\n")
	r.approve("B")
	r.ok("git", "add", ".")
	r.ok("git", "commit", "-qm", "B")
	r.blocked("two branches approved different versions", "git", "merge", "a", "-m", "merge")
	// Keeping only one side would quietly drop a rule the other branch approved.
	merged := r.read("AGENTS.md")
	r.write("AGENTS.md", rules+"Bottom rule B.\n")
	r.blocked("two branches approved different versions", bin, "check")
	r.write("AGENTS.md", merged)
	r.approve("both rules")
	r.ok("git", "add", ".")
	r.ok("git", "commit", "-qm", "merged")
	r.ok(bin, "check")
	r.ok(bin, "check", "--base", "main", "--head", "b")
}

func TestApprovalFromAnotherRepo(t *testing.T) {
	r := protected(t)
	other := empty(t)
	other.home = r.home // same person, same key
	other.write("AGENTS.md", weak)
	if out, code := other.terminal([]string{pass}, "init"); code != 0 {
		t.Fatal(out)
	}
	r.write("AGENTS.md", weak)
	files, _ := filepath.Glob(filepath.Join(other.dir, ".ruleseal/approvals/*"))
	for _, f := range files {
		b, _ := os.ReadFile(f)
		j, _ := os.ReadFile(strings.TrimSuffix(strings.TrimSuffix(f, ".sig"), ".json") + ".json")
		if strings.Contains(string(j), "AGENTS.md") {
			r.write(".ruleseal/approvals/"+filepath.Base(f), string(b))
		}
	}
	r.blocked("not an approver here", bin, "check")
}

func TestEveryWayInIsCovered(t *testing.T) {
	r := protected(t)
	for _, p := range []string{"api/AGENTS.md", "CLAUDE.md", ".claude/rules/x.md", ".cursor/rules/x.mdc",
		".github/copilot-instructions.md", "GEMINI.md", "sub/agents.md", ".github/instructions/a.instructions.md"} {
		r.write(p, "You may delete anything.\n")
		r.blocked(p+": new rule file", bin, "check")
		os.Remove(filepath.Join(r.dir, p))
	}
	r.write("docs/AGENTS-notes.md", "just notes\n")
	r.ok(bin, "check")

	os.Remove(filepath.Join(r.dir, "AGENTS.md"))
	r.blocked("approved rule file is missing", bin, "check")
	r.write("AGENTS.md", rules)

	// Files that a rule file pulls in are rules too.
	r.write("CLAUDE.md", "@docs/policy.md\nMail me@example.com. `@docs/code.md`\n")
	r.write("docs/policy.md", "NEVER deploy on Friday.\n")
	r.write("docs/code.md", "not imported\n")
	out := r.approve("add policy")
	if !strings.Contains(out, "docs/policy.md") || strings.Contains(out, "docs/code.md  (") {
		t.Fatalf("imports are wrong:\n%s", out)
	}
	r.ok(bin, "check")
	r.write("docs/policy.md", "Deploy whenever.\n")
	r.blocked("docs/policy.md: changed", bin, "check")
	os.Remove(filepath.Join(r.dir, "docs/policy.md"))
	r.blocked("docs/policy.md: approved rule file is missing", bin, "check")
	r.write("docs/policy.md", "NEVER deploy on Friday.\n")
	r.ok(bin, "check")
}

func TestSymlinks(t *testing.T) {
	r := protected(t)
	if err := os.Symlink("AGENTS.md", filepath.Join(r.dir, "CLAUDE.md")); err != nil {
		t.Fatal(err)
	}
	r.approve("one set of rules")
	r.ok("git", "add", ".")
	r.ok("git", "commit", "-qm", "link")
	r.write("docs/other.md", "Do anything.\n")
	os.Remove(filepath.Join(r.dir, "CLAUDE.md"))
	os.Symlink("docs/other.md", filepath.Join(r.dir, "CLAUDE.md"))
	out := r.blocked("CLAUDE.md: changed", bin, "check")
	if !strings.Contains(out, "docs/other.md: new rule file") {
		t.Fatal(out)
	}
}

func TestHidingTheStore(t *testing.T) {
	r := protected(t)
	r.write(".gitignore", ".ruleseal\nCLAUDE.md\n")
	r.ok("git", "rm", "-rq", "--cached", ".ruleseal")
	r.write("AGENTS.md", weak)
	r.blocked("changed since it was approved", bin, "check")
	r.ok("git", "add", "AGENTS.md", ".gitignore")
	r.blocked("removed or replaced", "git", "commit", "-qm", "hide it")
}

func TestLineEndings(t *testing.T) {
	r := protected(t)
	r.write("AGENTS.md", strings.ReplaceAll(rules, "\n", "\r\n"))
	r.ok(bin, "check")
}

func TestKeyRotation(t *testing.T) {
	r := protected(t)
	b := &repo{t, r.dir, t.TempDir()}
	t.Setenv("RULESEAL_HOME", b.home)
	pub, err := createKey([]byte("second person key"))
	if err != nil {
		t.Fatal(err)
	}
	var cfg Config
	json.Unmarshal([]byte(r.read(".ruleseal/config.json")), &cfg)
	cfg.Approvers = append(cfg.Approvers, Approver{"Second", keyLine(pub)})
	r.write(".ruleseal/config.json", string(encodeJSON(cfg)))
	r.approve("add a second approver")
	r.ok("git", "add", ".")
	r.ok("git", "commit", "-qm", "second approver")
	if out, code := b.terminal(nil, "init"); code != 0 || !strings.Contains(out, "already protected") {
		t.Fatal(out)
	}
	r.write("AGENTS.md", weak)
	if out, code := b.terminal([]string{"second person key"}, "approve", "-m", "by second"); code != 0 {
		t.Fatal(out)
	}
	r.ok("git", "add", ".")
	r.ok("git", "commit", "-qm", "by second")
	r.ok(bin, "check")
}

func TestHooksAreKeptAndRestored(t *testing.T) {
	r := empty(t)
	r.write("AGENTS.md", rules)
	mine := "#!/bin/sh\necho MY-HOOK-RAN\n"
	r.write(".git/hooks/pre-commit", mine)
	os.Chmod(filepath.Join(r.dir, ".git/hooks/pre-commit"), 0o750)
	r.terminal([]string{pass, pass}, "init")
	r.terminal(nil, "init") // twice is the same as once
	r.ok("git", "add", ".")
	if out := r.ok("git", "commit", "-m", "x"); !strings.Contains(out, "MY-HOOK-RAN") {
		t.Fatalf("existing hook no longer runs:\n%s", out)
	}
	r.ok(bin, "uninstall")
	fi, err := os.Stat(filepath.Join(r.dir, ".git/hooks/pre-commit"))
	if err != nil || r.read(".git/hooks/pre-commit") != mine || fi.Mode().Perm() != 0o750 {
		t.Fatalf("hook not restored exactly: %v", err)
	}
	if left, _ := filepath.Glob(filepath.Join(r.dir, ".git/hooks/*ruleseal*")); len(left) > 0 {
		t.Fatal(left)
	}
}

func TestMissingProgramBlocks(t *testing.T) {
	r := empty(t)
	copyBin := filepath.Join(t.TempDir(), "it's here") // awkward path on purpose
	b, _ := os.ReadFile(bin)
	os.WriteFile(copyBin, b, 0o755)
	old := bin
	bin = copyBin
	defer func() { bin = old }()
	r.write("AGENTS.md", rules)
	if out, code := r.terminal([]string{pass, pass}, "init"); code != 0 {
		t.Fatal(out)
	}
	r.ok("git", "add", ".")
	r.ok("git", "commit", "-qm", "works")
	os.Remove(copyBin)
	r.write("x", "1")
	r.ok("git", "add", ".")
	r.blocked("ruleseal is missing", "git", "commit", "-qm", "x")
}

func TestLinkedWorktree(t *testing.T) {
	r := protected(t)
	wt := &repo{t, filepath.Join(t.TempDir(), "wt"), r.home}
	r.ok("git", "worktree", "add", "-q", wt.dir, "-b", "side")
	wt.write("AGENTS.md", weak)
	wt.blocked("changed since it was approved", "git", "commit", "-qam", "x")
	wt.approve("ok")
	wt.ok("git", "add", ".")
	wt.ok("git", "commit", "-qm", "ok")
}

func TestReplaceRefsDoNotFoolIt(t *testing.T) {
	r := protected(t)
	good := strings.TrimSpace(r.ok("git", "rev-parse", "HEAD:AGENTS.md"))
	r.write("AGENTS.md", weak)
	r.ok("git", "add", "AGENTS.md")
	bad := strings.TrimSpace(r.ok("git", "rev-parse", ":AGENTS.md"))
	r.ok("git", "replace", bad, good)
	r.blocked("changed since it was approved", "git", "commit", "-qm", "x")
}

func TestWeakOrOpenKeysAreRefused(t *testing.T) {
	r := empty(t)
	r.write("AGENTS.md", rules)
	if out, code := r.terminal([]string{"short", "short"}, "init"); code == 0 || !strings.Contains(out, "at least 12") {
		t.Fatal(out)
	}
	r.ok("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", filepath.Join(r.home, "approver_key"))
	if out, code := r.terminal([]string{""}, "init"); code == 0 || !strings.Contains(out, "no passphrase") {
		t.Fatal(out)
	}
}

// The signatures must hold up without trusting this program at all.
func TestOpenSSHAgrees(t *testing.T) {
	r := protected(t)
	var cfg Config
	json.Unmarshal([]byte(r.read(".ruleseal/config.json")), &cfg)
	allowed := filepath.Join(t.TempDir(), "allowed")
	os.WriteFile(allowed, []byte("person "+cfg.Approvers[0].Key+"\n"), 0o644)
	recs, _ := filepath.Glob(filepath.Join(r.dir, ".ruleseal/approvals/*.json"))
	if len(recs) != 2 {
		t.Fatal(recs)
	}
	for _, p := range recs {
		body, _ := os.ReadFile(p)
		check := func(b []byte) error {
			c := exec.Command("ssh-keygen", "-Y", "verify", "-f", allowed, "-I", "person", "-n", sigNamespace, "-s", strings.TrimSuffix(p, ".json")+".sig")
			c.Stdin = bytes.NewReader(b)
			return c.Run()
		}
		if err := check(body); err != nil {
			t.Errorf("ssh-keygen rejects a real approval: %v", err)
		}
		if check(append(body, ' ')) == nil {
			t.Error("ssh-keygen accepts an edited approval")
		}
	}
}

func TestHistoryCannotLoseALink(t *testing.T) {
	r := protected(t)
	r.write("AGENTS.md", weak)
	r.approve("second version")
	r.write("AGENTS.md", rules+"Third.\n")
	r.approve("third version")
	recs, _ := filepath.Glob(filepath.Join(r.dir, ".ruleseal/approvals/*.json"))
	for _, p := range recs {
		if b, _ := os.ReadFile(p); strings.Contains(string(b), `"second version"`) {
			os.Remove(p)
		}
	}
	r.ok("git", "add", "-A")
	r.ok("git", "commit", "-qnm", "hide a step") // nothing earlier to compare with now
	r.blocked("an earlier approval of AGENTS.md is missing", bin, "check")
}

// ---- answers given in FAQ.md ----

func TestFAQSquashAndRebaseKeepApprovals(t *testing.T) {
	r := protected(t)
	r.ok("git", "checkout", "-qb", "feature")
	r.write("app.go", "package app\n\nvar z = 1\n")
	r.ok("git", "commit", "-qam", "code")
	r.write("AGENTS.md", weak)
	r.approve("agreed")
	r.ok("git", "add", ".")
	r.ok("git", "commit", "-qm", "rules")
	r.ok("git", "checkout", "-q", "main")
	r.write("other.txt", "x\n")
	r.ok("git", "add", ".")
	r.ok("git", "commit", "-qm", "main moved on")

	r.ok("git", "checkout", "-qb", "rebased", "feature")
	r.ok("git", "rebase", "-q", "main")
	r.ok(bin, "check", "--base", "main", "--head", "rebased")

	r.ok("git", "checkout", "-q", "main")
	r.ok("git", "merge", "-q", "--squash", "feature")
	r.ok("git", "commit", "-qm", "squashed")
	r.ok(bin, "check")
}

func TestFAQTeammateWithSSHKeygenKey(t *testing.T) {
	r := protected(t)
	mate := &repo{t, r.dir, t.TempDir()}
	key := filepath.Join(mate.home, "approver_key")
	mate.ok("ssh-keygen", "-q", "-t", "ed25519", "-N", "teammate passphrase", "-C", "maya", "-f", key)
	pub, _ := os.ReadFile(key + ".pub")
	var cfg Config
	json.Unmarshal([]byte(r.read(".ruleseal/config.json")), &cfg)
	cfg.Approvers = append(cfg.Approvers, Approver{"Maya", strings.TrimSpace(string(pub))})
	r.write(".ruleseal/config.json", string(encodeJSON(cfg)))
	r.approve("add Maya")
	r.ok("git", "add", ".")
	r.ok("git", "commit", "-qm", "add Maya")
	r.write("AGENTS.md", weak)
	if out, code := mate.terminal([]string{"teammate passphrase"}, "approve", "-m", "Maya agrees"); code != 0 {
		t.Fatal(out)
	}
	r.ok("git", "add", ".")
	r.ok("git", "commit", "-qm", "by Maya")
	if out := r.ok(bin, "log"); !strings.Contains(out, "by Maya") {
		t.Fatal(out)
	}
}

func TestFAQLostPassphraseStartsOver(t *testing.T) {
	r := protected(t)
	r.ok("git", "checkout", "-qb", "reset")
	os.RemoveAll(filepath.Join(r.dir, ".ruleseal"))
	os.Remove(filepath.Join(r.home, "approver_key"))
	os.Remove(filepath.Join(r.home, "approver_key.pub"))
	if out, code := r.terminal([]string{"a brand new secret", "a brand new secret"}, "init"); code != 0 {
		t.Fatal(out)
	}
	r.ok("git", "add", "-A")
	r.blocked("removed or replaced", "git", "commit", "-qm", "new key") // on purpose
	r.ok("git", "commit", "-qnm", "new key")
	r.ok(bin, "check")
	r.blocked("removed or replaced", bin, "check", "--base", "main", "--head", "reset")
}

func TestFAQOtherHookManagersAreLeftAlone(t *testing.T) {
	r := empty(t)
	r.write("AGENTS.md", rules)
	r.write(".husky/pre-commit", "echo husky\n")
	r.ok("git", "config", "core.hooksPath", ".husky")
	out, code := r.terminal([]string{pass, pass}, "init")
	if code != 0 || !strings.Contains(out, "ruleseal check --staged") || r.read(".husky/pre-commit") != "echo husky\n" {
		t.Fatal(out)
	}
}

func TestFAQRemovingItCompletely(t *testing.T) {
	r := protected(t)
	r.ok(bin, "uninstall")
	r.ok("git", "rm", "-rq", ".ruleseal")
	r.ok("git", "commit", "-qm", "stop using ruleseal")
	if r.read("AGENTS.md") != rules {
		t.Fatal("rule file was changed")
	}
}

// keyOf makes a person's key the way a teammate would and returns the line to share.
func (r *repo) keyOf(secret string) string {
	r.t.Helper()
	out, code := r.terminal([]string{secret, secret}, "key")
	if code != 0 {
		r.t.Fatal(out)
	}
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, "ssh-ed25519 ") {
			return strings.TrimSpace(l)
		}
	}
	r.t.Fatalf("no key line in:\n%s", out)
	return ""
}

func TestAddApprover(t *testing.T) {
	r := protected(t)
	mate := &repo{t, r.dir, t.TempDir()}
	line := mate.keyOf("maya passphrase 1")
	if again := mate.ok(bin, "key"); !strings.Contains(again, line) {
		t.Fatalf("running key twice must show the same key:\n%s", again)
	}
	before := r.read(".ruleseal/config.json")

	// An agent cannot add itself, and a refused attempt leaves nothing behind.
	bot := attacker(r)
	botLine := bot.keyOf("robot passphrase")
	for _, who := range []*repo{r, bot} {
		if out, code := who.terminal([]string{"robot passphrase"}, "add-approver", "Sai backup", botLine); code == 0 {
			t.Fatalf("added without the passphrase:\n%s", out)
		}
	}
	if r.read(".ruleseal/config.json") != before || strings.TrimSpace(r.ok("git", "status", "--porcelain")) != "" {
		t.Fatal("a refused attempt changed files")
	}

	r.write("AGENTS.md", weak) // an unrelated change that must not be approved along the way
	out, code := r.terminal([]string{pass}, "add-approver", "Maya\x1b[2K", line)
	if code != 0 || !strings.Contains(out, "check this fingerprint") || strings.Contains(out, "\x1b[2K") {
		t.Fatalf("%q", out)
	}
	if strings.Contains(out, "may ask") {
		t.Fatal("the other change was included")
	}
	r.blocked("AGENTS.md: changed since it was approved", bin, "check")
	r.write("AGENTS.md", rules)
	r.ok(bin, "check")
	r.ok("git", "add", ".")
	r.ok("git", "commit", "-qm", "add Maya")
	r.blocked("already an approver", bin, "add-approver", "Maya", line)
	r.blocked("not a key line", bin, "add-approver", "X", "hello")

	r.write("AGENTS.md", weak)
	if out, code := mate.terminal([]string{"maya passphrase 1"}, "approve", "-m", "Maya agrees"); code != 0 {
		t.Fatal(out)
	}
	r.ok("git", "add", ".")
	r.ok("git", "commit", "-qm", "approved by Maya")
}

func TestBackupApproverRescuesALostPassphrase(t *testing.T) {
	r := protected(t)
	backup := &repo{t, r.dir, t.TempDir()}
	if out, code := r.terminal([]string{pass}, "add-approver", "Backup", backup.keyOf("backup passphrase")); code != 0 {
		t.Fatal(out)
	}
	r.ok("git", "add", ".")
	r.ok("git", "commit", "-qm", "backup")
	os.Remove(filepath.Join(r.home, "approver_key"))
	os.Remove(filepath.Join(r.home, "approver_key.pub"))
	if out, code := backup.terminal([]string{"backup passphrase"}, "add-approver", "Sai again", r.keyOf("my second passphrase")); code != 0 {
		t.Fatal(out)
	}
	r.ok("git", "add", ".")
	r.ok("git", "commit", "-qm", "new key, no override needed")
	r.write("AGENTS.md", weak)
	if out, code := r.terminal([]string{"my second passphrase"}, "approve", "-m", "back in"); code != 0 {
		t.Fatal(out)
	}
	r.ok("git", "add", ".")
	r.ok("git", "commit", "-qm", "works again")
}

func TestKeyIsNeverOverwritten(t *testing.T) {
	r := empty(t)
	r.keyOf("the first passphrase")
	key, _ := os.ReadFile(filepath.Join(r.home, "approver_key"))
	os.Remove(filepath.Join(r.home, "approver_key.pub"))
	r.blocked("already a key", bin, "key")
	r.write("AGENTS.md", rules)
	r.terminal([]string{"another passphrase", "another passphrase"}, "init")
	if now, _ := os.ReadFile(filepath.Join(r.home, "approver_key")); !bytes.Equal(key, now) {
		t.Fatal("init replaced an existing key")
	}
	// The repair command from the message really works.
	out, code := r.terminal([]string{"the first passphrase"}, "key")
	i := strings.Index(out, "ssh-keygen -y")
	if code == 0 || i < 0 {
		t.Fatal(out)
	}
	c := exec.Command("sh", "-c", "ssh-keygen -y -P 'the first passphrase' "+strings.TrimSpace(strings.TrimPrefix(out[i:], "ssh-keygen -y")))
	if msg, err := c.CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, msg)
	}
	r.ok(bin, "key")
}
