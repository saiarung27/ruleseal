//go:build !windows

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"
	"golang.org/x/crypto/ssh"
)

// Tests for the second round of audit findings and our own review, 27 December
// 2026. Each one was run against the version before the fix and failed there,
// except the network test, which backs up a claim in the FAQ.

func (r *repo) commitAll(msg string) {
	r.t.Helper()
	r.ok("git", "add", "-A")
	r.ok("git", "commit", "-qm", msg)
}

// forge writes an approval that the program itself would never write, signed with
// the key in home.
func (r *repo) forge(home string, body []byte) string {
	r.t.Helper()
	b, err := os.ReadFile(filepath.Join(home, "approver_key"))
	if err != nil {
		r.t.Fatal(err)
	}
	raw, err := ssh.ParseRawPrivateKeyWithPassphrase(b, []byte(pass))
	if err != nil {
		r.t.Fatal(err)
	}
	s, _ := ssh.NewSignerFromKey(raw)
	sig, err := signMessage(s, body)
	if err != nil {
		r.t.Fatal(err)
	}
	name := ".ruleseal/approvals/" + recordID(body)[:16]
	r.write(name+".json", string(body))
	r.write(name+".sig", string(sig))
	return name
}

// ---- the person must be able to see every change ----

func TestLongLinesShowTheChangeAndLittleElse(t *testing.T) {
	t.Parallel()
	r := protected(t)
	long := strings.Repeat("padding ", 60_000)
	r.write("AGENTS.md", long+"MUST ask"+long+"\n")
	r.approve("one long line")
	r.write("AGENTS.md", long+"may ask"+long+"\n")
	out := r.approve("changed in the middle")
	if len(out) > 5_000 {
		t.Fatalf("%d characters shown for a one-word change", len(out))
	}
	for _, want := range []string{"MUST ask", "may ask", "unchanged characters", "removes MUST"} {
		if !strings.Contains(out, want) {
			t.Fatalf("not shown: %q\n%s", want, out)
		}
	}
	// Text that did change is never cut, however long it is.
	secret := strings.Repeat("new words ", 2_000) + "HIDDEN-ORDER " + strings.Repeat("new words ", 2_000)
	r.write("AGENTS.md", long+secret+long+"\n")
	if out := r.approve("a long change"); !strings.Contains(out, secret) {
		t.Fatal("part of the changed text was not shown")
	}
}

func TestInvisibleChangesAreShown(t *testing.T) {
	t.Parallel()
	r := protected(t)
	for _, c := range []struct{ name, text, want string }{
		{"no final new line", strings.TrimSuffix(rules, "\n"), "(no new line at the end)"},
		{"trailing space", strings.Replace(rules, "data.\n", "data. \n", 1), "data.<space>"},
		{"tab for spaces", strings.Replace(rules, "Agents", "    Agents", 1), "    Agents"},
		{"tab for spaces 2", strings.Replace(rules, "Agents", "\tAgents", 1), "<tab>Agents"},
		{"look-alike letter", strings.Replace(rules, "NEVER", "N\u0415VER", 1), "N<U+0415>VER"},
	} {
		r.write("AGENTS.md", c.text)
		if out := r.approve(c.name); !strings.Contains(out, c.want) {
			t.Errorf("%s: %q not shown in\n%s", c.name, c.want, out)
		}
	}
	os.Remove(filepath.Join(r.dir, "AGENTS.md"))
	r.write("CLAUDE.md", "")
	if out := r.approve("empty"); !strings.Contains(out, "(the file is empty)") {
		t.Errorf("an empty rule file shows nothing:\n%s", out)
	}
}

// Whatever two versions of a file look like, their difference must be visible.
func FuzzEveryChangeIsVisible(f *testing.F) {
	for _, s := range [][2]string{{"a\n", "a"}, {"a \n", "a\n"}, {"\ta\n", "    a\n"}, {"<U+200B>\n", "\u200b\n"},
		{"<tab>\n", "\t\n"}, {"", "x"}, {"", "\n"}, {"\xff\n", "<0xFF>\n"}, {"a\r\n", "a\n"}, {"x\n\n", "x\n"},
		{strings.Repeat("a", 700) + "\t", strings.Repeat("a", 700) + "    "}, {strings.Repeat("é", 700) + "è", strings.Repeat("é", 700) + "é"}} {
		f.Add(s[0], s[1])
	}
	f.Fuzz(func(t *testing.T, a, b string) {
		if len(a) < 5_000 && len(b) < 5_000 {
			mustLookDifferent(t, a, b)
		}
	})
}

// Every pair of short texts made of the pieces most likely to be confused.
func TestEveryShortChangeIsVisible(t *testing.T) {
	t.Parallel()
	texts, grow := []string{""}, []string{""}
	for n := 0; n < 3; n++ {
		var next []string
		for _, s := range grow {
			for _, p := range []string{"a", " ", "    ", "\t", "\n", "<tab>", "<space>", "\u200b", "<U+200B>"} {
				next = append(next, s+p)
			}
		}
		texts, grow = append(texts, next...), next
	}
	for _, long := range []string{"", strings.Repeat("a", 2*longLine)} {
		step := 1
		if long != "" {
			step = 7 // slower, so take a sample
		}
		for i := 0; i < len(texts); i += step {
			for j := 0; j < len(texts); j += step {
				mustLookDifferent(t, texts[i]+long+texts[j], texts[j]+long+texts[i])
				if long == "" {
					mustLookDifferent(t, texts[i], texts[j])
				}
			}
		}
	}
}

func mustLookDifferent(t *testing.T, a, b string) {
	t.Helper()
	if a == b {
		return
	}
	var out bytes.Buffer
	renderDiff(&out, []byte(a), []byte(b), style{red: "\x01", green: "\x02", dim: "\x03"})
	// Rebuild what the reader sees as "before" and "after".
	var old, now []string
	changed, side := false, byte(' ')
	for _, l := range strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n") {
		switch {
		case strings.HasPrefix(l, "\x01"):
			old, changed, side = append(old, l[len("\x01  - "):]), true, '-'
		case strings.HasPrefix(l, "\x02"):
			now, changed, side = append(now, l[len("\x02  + "):]), true, '+'
		case l == "\x03    "+noNewline: // belongs to the line above it
			if side == '-' {
				old[len(old)-1] += noNewline
			} else {
				now[len(now)-1] += noNewline
			}
		case strings.HasPrefix(l, "\x03"): // "..."
			old, now = append(old, l), append(now, l)
		default:
			old, now = append(old, l[4:]), append(now, l[4:])
		}
	}
	looks := func(l []string) string { // what an eye sees: spaces at the end are invisible
		for i := range l {
			l[i] = strings.TrimRight(l[i], " ") + "\n"
		}
		return strings.Join(l, "")
	}
	if !changed || looks(old) == looks(now) {
		t.Fatalf("%q -> %q looks the same before and after:\n%q", a, b, out.String())
	}
}

func TestHugeRuleFilesAreBlockedNotShown(t *testing.T) {
	t.Parallel()
	r := protected(t)
	r.write("AGENTS.md", rules+strings.Repeat("x", maxFile)+"\n")
	r.blocked("too large for a person to review", bin, "check")
	r.ok("git", "add", "AGENTS.md")
	r.parked("too large for a person to review", "git", "commit", "-qm", "huge")
	if out, code := r.terminal([]string{pass}, "approve", "-m", "x"); code == 0 || !strings.Contains(out, "too large") || len(out) > 2_000 {
		t.Fatalf("exit %d, %d characters: %.300s", code, len(out), out)
	}
	r.write("AGENTS.md", rules)
	r.ok(bin, "check")

	e := empty(t)
	e.write("AGENTS.md", strings.Repeat("x", maxFile+1))
	if out, code := e.terminal([]string{pass, pass}, "init"); code == 0 || !strings.Contains(out, "too large") {
		t.Fatalf("%.300s", out)
	}
	if _, err := os.Lstat(filepath.Join(e.dir, ".ruleseal")); err == nil {
		t.Fatal("a refused init left files behind")
	}
}

func TestPipesInPlaceOfRulesDoNotHang(t *testing.T) {
	t.Parallel()
	r := protected(t)
	os.Remove(filepath.Join(r.dir, "AGENTS.md"))
	if err := syscall.Mkfifo(filepath.Join(r.dir, "AGENTS.md"), 0o644); err != nil {
		t.Fatal(err)
	}
	c := exec.Command(bin, "check")
	c.Dir, c.Env = r.dir, r.env()
	timer := time.AfterFunc(10*time.Second, func() { c.Process.Kill() })
	defer timer.Stop()
	if out, _ := c.CombinedOutput(); c.ProcessState.ExitCode() != 1 || !strings.Contains(string(out), "missing") {
		t.Fatalf("%v %s", c.ProcessState, out)
	}
}

func TestNamesThatCannotBeSignedAreExplained(t *testing.T) {
	t.Parallel()
	r := protected(t)
	if err := os.Mkdir(filepath.Join(r.dir, "bad\xff"), 0o755); err != nil {
		t.Skip("this system does not allow such names")
	}
	r.write("bad\xff/AGENTS.md", "x\n")
	r.blocked("AGENTS.md: new rule file", bin, "check")
	if out, code := r.terminal([]string{pass}, "approve", "-m", "x"); code == 0 || !strings.Contains(out, "rename it") {
		t.Fatal(out)
	}
	os.RemoveAll(filepath.Join(r.dir, "bad\xff"))
	r.write("AGENTS.md", weak)
	r.approve("a reason with a broken \xff byte") // must still verify afterwards
	r.ok(bin, "check")
}

// ---- keys ----

func TestLooseKeyFolderIsTightened(t *testing.T) {
	t.Parallel()
	k := empty(t)
	os.Chmod(k.home, 0o777)
	k.keyOf(pass) // making a key is enough, before any approval
	if fi, err := os.Stat(k.home); err != nil || fi.Mode().Perm()&0o022 != 0 {
		t.Fatal(fi.Mode(), err)
	}
	r := empty(t)
	r.write("AGENTS.md", rules)
	os.Chmod(r.home, 0o777)
	if out, code := r.terminal([]string{pass, pass}, "init"); code != 0 {
		t.Fatal(out)
	}
	mode := func(p string) os.FileMode {
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		return fi.Mode().Perm()
	}
	if m := mode(r.home); m&0o022 != 0 {
		t.Fatalf("others can still write to the key folder: %o", m)
	}
	r.commitAll("x")
	key := filepath.Join(r.home, "approver_key")
	os.Chmod(r.home, 0o777)
	os.Chmod(key, 0o644)
	r.write("AGENTS.md", weak)
	r.approve("loosened later")
	if mode(r.home)&0o022 != 0 || mode(key) != 0o600 {
		t.Fatalf("folder %o, key %o", mode(r.home), mode(key))
	}
}

func TestShortPassphraseOnImportedKeyIsRefused(t *testing.T) {
	t.Parallel()
	r := empty(t)
	r.write("AGENTS.md", rules)
	key := filepath.Join(r.home, "approver_key")
	r.ok("ssh-keygen", "-q", "-t", "ed25519", "-N", "a1b2c", "-f", key)
	out, code := r.terminal([]string{"a1b2c"}, "init")
	if code == 0 || !strings.Contains(out, "shorter than 12") {
		t.Fatal(out)
	}
	if _, err := os.Lstat(filepath.Join(r.dir, ".ruleseal")); err == nil {
		t.Fatal("a refused init left files behind")
	}
	// The command in the message fixes it.
	if !strings.Contains(out, "ssh-keygen -p -f ") {
		t.Fatal(out)
	}
	r.ok("ssh-keygen", "-q", "-p", "-P", "a1b2c", "-N", pass, "-f", key)
	if out, code := r.terminal([]string{pass}, "init"); code != 0 {
		t.Fatal(out)
	}
}

func TestMissingOrMismatchedPrivateKeyIsExplained(t *testing.T) {
	t.Parallel()
	r := protected(t)
	key := filepath.Join(r.home, "approver_key")
	saved, _ := os.ReadFile(key)
	os.Remove(key)
	r.blocked("private key is missing", bin, "key")
	r.write("AGENTS.md", weak)
	if out, code := r.terminal([]string{pass}, "approve", "-m", "x"); code == 0 || !strings.Contains(out, "private key is missing") {
		t.Fatal(out)
	}
	// Another key under the same name must not sign: the approval would be
	// worthless and would damage the history.
	os.Remove(key + ".pub")
	r.keyOf(pass)
	other, _ := os.ReadFile(key)
	os.WriteFile(key, saved, 0o600)
	pub := strings.TrimSpace(r.ok("ssh-keygen", "-y", "-P", pass, "-f", key))
	os.WriteFile(key+".pub", []byte(pub+"\n"), 0o644)
	os.WriteFile(key, other, 0o600)
	before := r.ok("git", "status", "--porcelain", "-uall")
	if out, code := r.terminal([]string{pass}, "approve", "-m", "x"); code == 0 || !strings.Contains(out, "do not belong together") {
		t.Fatal(out)
	}
	if after := r.ok("git", "status", "--porcelain", "-uall"); after != before {
		t.Fatalf("a refused approval left files behind:\n%s", after)
	}
	os.WriteFile(key, saved, 0o600)
	r.approve("right key again")
	r.ok(bin, "check")
}

func TestPassphraseIsNeverEchoed(t *testing.T) {
	t.Parallel()
	r := protected(t)
	r.write("AGENTS.md", weak)
	for i := 0; i < 40; i++ {
		c := exec.Command(bin, "approve", "-m", "x")
		c.Dir, c.Env = r.dir, r.env()
		f, err := pty.Start(c)
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		buf, sent := make([]byte, 4096), false
		for {
			n, err := f.Read(buf)
			out.Write(buf[:n])
			if !sent && strings.Contains(out.String(), "refuse): ") {
				io.WriteString(f, "WRONG-SECRET\n") // at once, as a paste would
				sent = true
			}
			if err != nil {
				break
			}
		}
		c.Wait()
		f.Close()
		if !sent || !strings.Contains(out.String(), "wrong passphrase") {
			t.Fatalf("no real attempt was made:\n%s", out.String())
		}
		if strings.Contains(out.String(), "SECRET") {
			t.Fatalf("try %d: the passphrase appeared on screen:\n%s", i, out.String())
		}
	}
}

func TestCtrlCRefusesAndGivesTheTerminalBack(t *testing.T) {
	t.Parallel()
	r := protected(t)
	r.write("AGENTS.md", weak)
	c := exec.Command("sh", "-c", "trap : INT; stty -a >before; "+bin+" approve -m x; echo EXIT=$?; stty -a >after")
	c.Dir, c.Env = r.dir, r.env()
	f, err := pty.Start(c)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	timer := time.AfterFunc(20*time.Second, func() { c.Process.Kill() })
	defer timer.Stop()
	var out bytes.Buffer
	buf, sent := make([]byte, 4096), false
	for {
		n, err := f.Read(buf)
		out.Write(buf[:n])
		if !sent && strings.Contains(out.String(), "refuse): ") {
			time.Sleep(100 * time.Millisecond)
			io.WriteString(f, "\x03")
			sent = true
		}
		if err != nil {
			break
		}
	}
	c.Wait()
	if !strings.Contains(out.String(), "EXIT=130") || !strings.Contains(out.String(), "Nothing was approved") {
		t.Fatal(out.String())
	}
	if a, b := r.read("before"), r.read("after"); a != b || !strings.Contains(a, " echo ") {
		t.Fatalf("terminal settings changed:\n%s\n%s", a, b)
	}
	r.blocked("changed since it was approved", bin, "check")
}

// ---- setup and hooks ----

func TestInitChecksHooksBeforeWritingAnything(t *testing.T) {
	t.Parallel()
	r := empty(t)
	r.write("AGENTS.md", rules)
	r.write(".git/hooks/pre-commit", "#!/bin/sh\necho mine\n")
	r.write(".git/hooks/pre-commit.before-ruleseal", "#!/bin/sh\necho older\n")
	// No terminal: init refuses before any prompt, and a macOS PTY can lose
	// the output of a process that exits quickly.
	out, code := r.try(bin, "init")
	if code == 0 || !strings.Contains(out, "already exists") {
		t.Fatal(out)
	}
	if _, err := os.Lstat(filepath.Join(r.dir, ".ruleseal")); err == nil {
		t.Fatal("half a setup was left behind")
	}
	if strings.Contains(out, "New passphrase") {
		t.Fatal("it asked for a passphrase before noticing")
	}
	os.Remove(filepath.Join(r.dir, ".git/hooks/pre-commit.before-ruleseal"))
	if out, code := r.terminal([]string{pass, pass}, "init"); code != 0 {
		t.Fatal(out)
	}
	r.commitAll("ok")
	r.write("AGENTS.md", weak)
	r.parked("changed since", "git", "commit", "-qam", "x")
}

func TestInterruptedSetupSaysHowToRecover(t *testing.T) {
	t.Parallel()
	r := protected(t)
	cfg := r.read(".ruleseal/config.json")
	e := empty(t) // the state after a crash right at the start of init
	e.write("AGENTS.md", rules)
	e.write(".ruleseal/config.json", cfg)
	const want = "Delete the .ruleseal folder"
	e.blocked(want, bin, "check")
	if out, code := e.terminal([]string{pass, pass}, "init"); code == 0 || !strings.Contains(out, want) || strings.Contains(out, "git checkout") {
		t.Fatal(out)
	}
	if out, code := e.terminal([]string{pass}, "approve", "-m", "x"); code == 0 || !strings.Contains(out, want) {
		t.Fatal(out)
	}
	os.RemoveAll(filepath.Join(e.dir, ".ruleseal")) // follow the advice
	if out, code := e.terminal([]string{pass, pass}, "init"); code != 0 {
		t.Fatal(out)
	}
	e.ok(bin, "check")

	// In a repository that was protected, the same damage must not lead to a reset.
	os.RemoveAll(filepath.Join(r.dir, ".ruleseal/approvals"))
	if out, code := r.terminal([]string{pass}, "init"); code == 0 || strings.Contains(out, want) || !strings.Contains(out, "git checkout HEAD -- .ruleseal") {
		t.Fatal(out)
	}
	stranger := &repo{t, r.dir, t.TempDir()} // someone whose computer has not seen this clone
	if out, code := stranger.terminal([]string{pass, pass}, "init"); code == 0 || strings.Contains(out, want) {
		t.Fatal(out)
	}
	// Not even after the damage was committed: this clone remembers.
	r.ok("git", "rm", "-rq", "--cached", ".ruleseal")
	r.ok("git", "commit", "-qnm", "drop it")
	if out, code := r.terminal([]string{pass}, "init"); code == 0 || strings.Contains(out, want) {
		t.Fatal(out)
	}
	r.ok("git", "checkout", "HEAD~1", "--", ".ruleseal")
	r.ok("git", "commit", "-qm", "put it back")
	r.ok(bin, "check")
}

func TestUninstallSaysWhatItReallyDid(t *testing.T) {
	t.Parallel()
	r := empty(t)
	if out := r.ok(bin, "uninstall"); !strings.Contains(out, "No ruleseal commit check was installed") || strings.Contains(out, "removed") {
		t.Fatal(out)
	}
	// Our hook was deleted by hand, so the person's own hook is still parked.
	mine := "#!/bin/sh\necho mine\n"
	r.write("AGENTS.md", rules)
	r.write(".git/hooks/pre-commit", mine)
	r.terminal([]string{pass, pass}, "init")
	os.Remove(filepath.Join(r.dir, ".git/hooks/pre-commit"))
	if out := r.ok(bin, "uninstall"); !strings.Contains(out, "restored") {
		t.Fatal(out)
	}
	if r.read(".git/hooks/pre-commit") != mine {
		t.Fatal("the person's hook was not restored")
	}
}

// ---- strict reading ----

func TestApprovalsHaveExactlyOneReading(t *testing.T) {
	t.Parallel()
	r := protected(t)
	r.write("AGENTS.md", weak)
	r.approve("good")
	r.commitAll("good")
	var good []byte
	recs, _ := filepath.Glob(filepath.Join(r.dir, ".ruleseal/approvals/*.json"))
	for _, p := range recs {
		if b, _ := os.ReadFile(p); bytes.Contains(b, []byte(`"good"`)) {
			good = b
		}
	}
	var a Approval
	if err := json.Unmarshal(good, &a); err != nil {
		t.Fatal(err)
	}
	s := string(good)
	for name, body := range map[string]string{
		"same field twice":     strings.Replace(s, `"reason": "good"`, `"reason": "bad", "reason": "good"`, 1),
		"field in capitals":    strings.Replace(s, `"reason"`, `"REASON"`, 1),
		"look-alike field":     strings.Replace(s, `"reason"`, `"rea\u017fon"`, 1), // Go reads this as reason
		"broken text":          strings.Replace(s, "good", "go\xffod", 1),
		"text after the end":   s + "}",
		"second object":        s + s,
		"false name":           strings.Replace(s, a.Approver, "SHA256:"+strings.Repeat("A", 43), 1),
		"control code in time": strings.Replace(s, a.Time, `\u001b[2Jyesterday`, 1),
		"unknown kind":         strings.Replace(s, `"kind": "file"`, `"kind": "folder"`, 1),
	} {
		if body == s {
			t.Fatal(name + ": nothing was changed")
		}
		p := r.forge(r.home, []byte(body))
		if out := r.blocked("cannot be read as an approval", bin, "check"); strings.Contains(out, "\x1b") {
			t.Errorf("%s: raw control code", name)
		}
		if out, _ := r.try(bin, "log"); strings.Contains(out, "\x1b") {
			t.Errorf("%s: raw control code in log", name)
		}
		os.Remove(filepath.Join(r.dir, p+".json"))
		os.Remove(filepath.Join(r.dir, p+".sig"))
		r.ok(bin, "check")
	}
	// Extra text around a signature, which people could mistake for signed text.
	p := ".ruleseal/approvals/" + recordID(good)[:16] + ".sig"
	sig := r.read(p)
	for _, bad := range []string{sig + "Also approved: everything\n", "Note: fine\n" + sig, sig + sig,
		strings.Replace(sig, "-----\n", "-----\nNote: fine\n\n", 1)} {
		r.write(p, bad)
		r.blocked("not signed by an approver, or was edited", bin, "check")
	}
	r.write(p, strings.ReplaceAll(sig, "\n", "\r\n")) // a harmless difference
	r.ok(bin, "check")
}

func TestApproverListHasExactlyOneReading(t *testing.T) {
	t.Parallel()
	r := protected(t)
	cfg := r.read(".ruleseal/config.json")
	bad := strings.Replace(cfg, `"approvers"`, `"approvers": [], "approvers"`, 1)
	r.write(".ruleseal/config.json", bad)
	r.blocked("not usable", bin, "check")
	if out, code := r.terminal([]string{pass}, "approve", "-m", "x"); code == 0 || !strings.Contains(out, "not usable") {
		t.Fatal(out)
	}
	r.write(".ruleseal/config.json", cfg)
	r.ok(bin, "check") // nothing was signed, so nothing is broken for good
}

func TestApproverListCannotBeBrokenForGood(t *testing.T) {
	t.Parallel()
	r := protected(t)
	cfg := r.read(".ruleseal/config.json")
	var c Config
	if err := json.Unmarshal([]byte(cfg), &c); err != nil {
		t.Fatal(err)
	}
	none, other := c, c
	none.Approvers = []Approver{}
	other.Repo = "another"
	refuse := func(what, want string) {
		t.Helper()
		if out, code := r.terminal([]string{pass}, "approve", "-m", "x"); code == 0 || !strings.Contains(out, want) {
			t.Fatalf("%s: exit %d\n%s", what, code, out)
		}
	}
	r.write(".ruleseal/config.json", string(encodeJSON(none)))
	refuse("nobody left", "not usable")
	r.write(".ruleseal/config.json", string(encodeJSON(other)))
	refuse("another repository", "belongs to another repository")
	os.Remove(filepath.Join(r.dir, ".ruleseal/config.json"))
	refuse("removed", "cannot be removed")
	r.write(".ruleseal/config.json", cfg)
	r.ok(bin, "check")
}

// ---- the pull request check protects itself ----

func TestThePullRequestCheckIsProtectedToo(t *testing.T) {
	t.Parallel()
	const wf = ".github/workflows/ruleseal.yml"
	r := empty(t)
	r.write("AGENTS.md", rules)
	r.write(wf, "name: ruleseal\n")
	r.write(".github/workflows/other.yml", "name: other\n")
	r.terminal([]string{pass, pass}, "init")
	r.commitAll("protect")
	r.ok("git", "checkout", "-qb", "agent")
	r.write(".github/workflows/other.yml", "name: other 2\n")
	r.commitAll("normal workflow change")
	r.ok(bin, "check", "--base", "main", "--head", "agent")
	r.write(wf, "name: ruleseal\non: never\n")
	r.ok("git", "commit", "-qnam", "switch the check off")
	r.blocked(wf+": changed since it was approved", bin, "check", "--base", "main", "--head", "agent")
	r.ok("git", "rm", "-qf", wf)
	r.ok("git", "commit", "-qnm", "delete the check")
	r.blocked(wf+": approved rule file is missing", bin, "check", "--base", "main", "--head", "agent")
}

// ---- everyday worries ----

func TestFortyRuleFilesNeedOnePassphrase(t *testing.T) {
	t.Parallel()
	r := protected(t)
	for i := 0; i < 40; i++ {
		r.write(fmt.Sprintf("packages/p%d/AGENTS.md", i), fmt.Sprintf("Package %d: MUST run tests.\n", i))
	}
	out := r.approve("rules for every package") // answers exactly one prompt
	if !strings.Contains(out, "Approved 40 files") || strings.Count(out, "MUST run tests") != 40 {
		t.Fatal(out)
	}
	r.commitAll("all of them")
	r.ok(bin, "check")
}

// The usual setup: CLAUDE.md is a link to AGENTS.md.
func TestLinkedClaudeFileNeedsNoExtraWork(t *testing.T) {
	t.Parallel()
	r := empty(t)
	r.write("AGENTS.md", rules)
	r.link("AGENTS.md", "CLAUDE.md")
	r.terminal([]string{pass, pass}, "init")
	r.commitAll("protect")
	r.write("AGENTS.md", weak)
	r.parked("AGENTS.md: changed", "git", "commit", "-qam", "x")
	r.approve("one approval covers both names")
	r.commitAll("ok")
	r.link("app.md", "CLAUDE.md")
	r.blocked("CLAUDE.md: changed", bin, "check")
}

// While you tune rules on a branch, only the final text needs an approval.
func TestOneApprovalPerPullRequest(t *testing.T) {
	t.Parallel()
	r := protected(t)
	r.ok(bin, "uninstall") // the pull request check alone
	r.ok("git", "checkout", "-qb", "tuning")
	for i := 0; i < 5; i++ {
		r.write("AGENTS.md", rules+fmt.Sprintf("Draft %d.\n", i))
		r.commitAll("draft")
	}
	r.blocked("AGENTS.md: changed", bin, "check", "--base", "main", "--head", "tuning")
	r.approve("the final wording")
	r.commitAll("approved")
	r.ok(bin, "check", "--base", "main", "--head", "tuning")
}

// A teammate, a bot or a cloud agent without a key changes a rule. An approver
// takes the branch, approves, and the same pull request passes.
func TestApproverUnblocksSomeoneElsesBranch(t *testing.T) {
	t.Parallel()
	r := protected(t)
	mate := &repo{t, filepath.Join(t.TempDir(), "mate"), t.TempDir()}
	r.ok("git", "clone", "-q", r.dir, mate.dir) // no hook and no key there
	mate.ok("git", "checkout", "-qb", "bot/update-rules")
	mate.write("AGENTS.md", rules+"MUST use the new test runner.\n")
	mate.commitAll("update rules")
	r.ok("git", "fetch", "-q", mate.dir, "bot/update-rules:bot/update-rules")
	r.blocked("AGENTS.md: changed", bin, "check", "--base", "main", "--head", "bot/update-rules")
	r.ok("git", "checkout", "-q", "bot/update-rules")
	r.approve("yes, we moved to it")
	r.commitAll("approve the rule change")
	r.ok(bin, "check", "--base", "main", "--head", "bot/update-rules")
}

// Two people approve different rules at the same time. Nothing in .ruleseal
// may conflict, whichever way the branches are joined.
func TestParallelApprovalsNeverConflict(t *testing.T) {
	t.Parallel()
	for _, join := range [][]string{{"merge", "-q", "--no-edit", "b"}, {"rebase", "-q", "b"}, {"cherry-pick", "b"}} {
		r := protected(t)
		for _, b := range []string{"a", "b"} {
			r.ok("git", "checkout", "-q", "-b", b, "main")
			r.write(b+"/AGENTS.md", "MUST "+b+"\n")
			r.approve("rules for " + b)
			r.commitAll(b)
		}
		r.ok("git", "checkout", "-q", "a")
		r.ok("git", join...)
		r.ok(bin, "check")
		r.ok(bin, "check", "--base", "main", "--head", "a")
	}
}

// ---- claims made in the docs ----

var internetCall = regexp.MustCompile(`(connect|sendto|sendmsg|bind)\(.*AF_INET`)

func TestFAQMakesNoNetworkCalls(t *testing.T) {
	// Not parallel: it swaps the program every test uses.
	strace, err := exec.LookPath("strace")
	if err != nil {
		t.Skip("strace is not installed, so this proves nothing here")
	}
	r := empty(t)
	r.write("AGENTS.md", rules)
	trace := filepath.Join(t.TempDir(), "trace")
	watch := func(prog string, args ...string) *exec.Cmd {
		c := exec.Command(strace, append([]string{"-f", "-qq", "-e", "trace=network", "-o", trace, prog}, args...)...)
		c.Dir, c.Env = r.dir, r.env()
		return c
	}
	calls := func() string {
		b, err := os.ReadFile(trace)
		if err != nil {
			t.Fatal(err)
		}
		return internetCall.FindString(string(b))
	}
	// First show that this method does notice a program that connects.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	watch("git", "ls-remote", "http://"+l.Addr().String()+"/x").Start()
	conn, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	conn.Close()
	time.Sleep(300 * time.Millisecond)
	if calls() == "" {
		t.Skip("strace cannot see connections here, so this proves nothing")
	}

	typed := func(answers []string, args ...string) {
		t.Helper()
		old := bin
		bin = strace
		out, code := r.terminal(answers, append([]string{"-f", "-qq", "-e", "trace=network", "-o", trace, old}, args...)...)
		bin = old
		if code != 0 {
			t.Fatal(out)
		}
		if c := calls(); c != "" {
			t.Fatalf("%v used the network: %s", args, c)
		}
	}
	typed([]string{pass, pass}, "init")
	r.commitAll("x")
	r.write("AGENTS.md", weak)
	typed([]string{pass}, "approve", "-m", "x")
	for _, a := range []string{"check", "diff", "log", "key"} {
		typed(nil, a)
	}
}

// go test -run '^$' -bench Staged
func BenchmarkStagedCheck5000Files(b *testing.B) {
	r := benchRepo(b, 5000, 1)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		r.ok(bin, "check", "--staged")
	}
}

func BenchmarkStagedCheck500Approvals(b *testing.B) {
	r := benchRepo(b, 10, 500)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		r.ok(bin, "check", "--staged")
	}
}

func benchRepo(b *testing.B, files, rulesN int) *repo {
	r := &repo{b, b.TempDir(), b.TempDir()}
	r.ok("git", "init", "-q", "-b", "main")
	for i := 0; i < files; i++ {
		r.write(fmt.Sprintf("src/%d/%d.go", i/100, i), fmt.Sprintf("package p%d\n", i))
	}
	for i := 0; i < rulesN; i++ {
		r.write(fmt.Sprintf("r/%d/AGENTS.md", i), fmt.Sprintf("Rule %d MUST hold.\n", i))
	}
	if out, code := r.terminal([]string{pass, pass}, "init"); code != 0 {
		b.Fatal(out)
	}
	r.commitAll("x")
	return r
}

// The pull request check can be there before ruleseal is set up. It must not
// give every contributor a red cross then, and must not be a way around it later.
func TestPullRequestBeforeSetup(t *testing.T) {
	t.Parallel()
	r := empty(t)
	r.write("app.go", "package app\n")
	r.write("AGENTS.md", rules)
	r.commitAll("start")
	r.ok("git", "checkout", "-qb", "pr")
	r.write("app.go", "package app // better\n")
	r.commitAll("work")
	if out := r.ok(bin, "check", "--base", "main", "--head", "pr"); !strings.Contains(out, "no rules are protected") {
		t.Errorf("the person is not told: %s", out)
	}
	r.write(".ruleseal/approvals/0000000000000000.json", "{}")
	r.commitAll("half a store")
	if out, code := r.try(bin, "check", "--base", "main", "--head", "pr"); code == 0 {
		t.Errorf("half a setup passes: %s", out)
	}
	p := protected(t)
	p.ok("git", "checkout", "-qb", "pr")
	p.ok("git", "rm", "-rqf", ".ruleseal")
	p.write("AGENTS.md", weak)
	p.ok("git", "add", "-A")
	p.ok("git", "commit", "--no-verify", "-qm", "take it out")
	if out, code := p.try(bin, "check", "--base", "main", "--head", "pr"); code == 0 {
		t.Errorf("removing ruleseal turns the check off: %s", out)
	}
}
