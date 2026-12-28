//go:build !windows

package main

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/creack/pty"
)

// The demo promises not to touch anything of the person's. Run it in the worst
// place: inside their protected repository, with settings that could leak in.
func TestDemoTouchesNothing(t *testing.T) {
	t.Parallel()
	r := protected(t)
	tmp := t.TempDir()
	userHome := t.TempDir()
	settings := filepath.Join(userHome, ".gitconfig") // where git looks by itself
	os.WriteFile(settings, []byte("[core]\n\thooksPath = /dev/null\n[commit]\n\tgpgsign = true\n[user]\n\tsigningkey = none\n"), 0o644)
	state := func() string {
		var all bytes.Buffer
		for _, top := range []string{r.dir, r.home} {
			filepath.WalkDir(top, func(p string, d os.DirEntry, err error) error {
				if err == nil && !d.IsDir() {
					b, _ := os.ReadFile(p)
					all.WriteString(p + "\n" + string(b) + "\n")
				}
				return nil
			})
		}
		return all.String()
	}
	command := func() *exec.Cmd {
		c := exec.Command(bin, "demo")
		c.Dir = r.dir
		c.Env = append(r.env(), "TMPDIR="+tmp, "HOME="+userHome, "GIT_CONFIG_GLOBAL="+settings, "GIT_DIR="+r.dir+"/.git", "GIT_INDEX_FILE="+r.dir+"/.git/index", "RULESEAL_DEMO_FAST=1")
		return c
	}
	clean := func(when string, before string) {
		t.Helper()
		if state() != before {
			t.Errorf("%s: the demo changed the person's files", when)
		}
		if left, _ := os.ReadDir(tmp); len(left) > 0 {
			t.Errorf("%s: left behind: %v", when, left)
		}
	}
	before := state()

	out, err := command().CombinedOutput() // no terminal: plays through by itself
	if err != nil || !strings.Contains(string(out), "PARKED") || !strings.Contains(string(out), "Approved 1 file") || strings.Contains(string(out), "\x1b") {
		t.Fatalf("%v\n%s", err, out)
	}
	clean("piped", before)

	watch := func(answer string, atPrompt string) string {
		t.Helper()
		c := command()
		f, err := pty.Start(c)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		timer := time.AfterFunc(60*time.Second, func() { c.Process.Kill() })
		defer timer.Stop()
		var out bytes.Buffer
		buf, sent := make([]byte, 4096), false
		for {
			n, err := f.Read(buf)
			out.Write(buf[:n])
			if !sent && strings.Contains(out.String(), atPrompt) {
				io.WriteString(f, answer)
				sent = true
			}
			if err != nil {
				break
			}
		}
		c.Wait()
		return out.String()
	}
	if out := watch("y\n", "[y/N]"); !strings.Contains(out, "Approved 1 file") || !strings.Contains(out, "That's it") {
		t.Fatal(out)
	}
	clean("yes", before)
	if out := watch("n\n", "[y/N]"); strings.Contains(out, "Approved") || !strings.Contains(out, "Dropped the suggestion") || !strings.Contains(out, "OK: every protected rule file") || !strings.Contains(out, "That's it") {
		t.Fatal(out)
	}
	clean("no", before)
	if out := watch("\x03", "[y/N]"); strings.Contains(out, "That's it") {
		t.Fatal(out)
	}
	clean("stopped", before)
}

// The demo's made-up person must stay in the demo.
func TestDemoPersonCannotApproveElsewhere(t *testing.T) {
	t.Parallel()
	r := protected(t)
	r.write("AGENTS.md", weak)
	for _, args := range [][]string{{"demo", "approve"}, {"demo", "--dir", r.dir}, {"approve", "--demo"}} {
		if out, code := r.try(bin, args...); code == 0 || strings.Contains(out, "Approved") {
			t.Fatalf("%v: %s", args, out)
		}
	}
	r.blocked("changed since it was approved", bin, "check")
}
