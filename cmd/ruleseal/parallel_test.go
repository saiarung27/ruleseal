//go:build !windows

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// Many agents around the clock: each in its own worktree, and several in one
// folder. Every commit must go through and every suggestion must be kept.
func TestManyAgentsAtOnce(t *testing.T) {
	if testing.Short() {
		t.Skip("slow; runs without -short")
	}
	t.Parallel()
	r := protected(t)
	const agents, rounds = 6, 5
	run := func(dir string, name string, args ...string) (string, error) {
		c := exec.Command(name, args...)
		c.Dir, c.Env = dir, r.env()
		c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		out, err := c.CombinedOutput()
		return string(out), err
	}
	var marks []string
	var mu sync.Mutex
	var wg sync.WaitGroup
	fail := func(f string, a ...any) { mu.Lock(); defer mu.Unlock(); t.Errorf(f, a...) }
	for a := 0; a < agents; a++ {
		wt := filepath.Join(t.TempDir(), "wt")
		r.ok("git", "worktree", "add", "-q", wt, "-b", fmt.Sprint("agent", a))
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < rounds; i++ {
				mark := fmt.Sprintf("wt%dx%dx", a, i)
				b, _ := os.ReadFile(filepath.Join(wt, "AGENTS.md"))
				if string(b) != rules {
					fail("agent %d does not start from the approved rules", a)
				}
				os.WriteFile(filepath.Join(wt, "AGENTS.md"), []byte(rules+"Lesson "+mark+"\n"), 0o644)
				os.WriteFile(filepath.Join(wt, mark+".go"), []byte("package x\n"), 0o644)
				run(wt, "git", "add", "-A")
				if out, err := run(wt, "git", "commit", "-qm", mark); err != nil {
					fail("agent %d was stopped: %s", a, out)
				}
				mu.Lock()
				marks = append(marks, mark)
				mu.Unlock()
			}
		}()
	}
	wg.Wait()

	// Several agents share one folder and put rules aside at the same moment.
	for round := 0; round < 12; round++ {
		os.WriteFile(filepath.Join(r.dir, "AGENTS.md"), []byte(rules+fmt.Sprintf("Lesson one%dx\n", round)), 0o644)
		os.MkdirAll(filepath.Join(r.dir, "sub"), 0o755)
		os.WriteFile(filepath.Join(r.dir, "sub/AGENTS.md"), []byte(fmt.Sprintf("Lesson two%dx\n", round)), 0o644)
		marks = append(marks, fmt.Sprintf("one%dx", round), fmt.Sprintf("two%dx", round))
		for a := 0; a < agents; a++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if out, err := run(r.dir, bin, "park"); err != nil {
					fail("round %d: %s", round, out)
				}
			}()
		}
		wg.Add(1)
		go func() { // a person looks at the same time
			defer wg.Done()
			if out, err := run(r.dir, bin, "queue"); err != nil || strings.Contains(out, "not a suggestion") {
				fail("round %d, queue: %s", round, out)
			}
		}()
		wg.Wait()
	}

	checkKept(t, r, marks)
}

// Agents write rules at the very moment ruleseal puts the approved ones back.
// Each text that was complete in the folder must be in the queue at the end.
func TestEditWhileRulesArePutBack(t *testing.T) {
	if testing.Short() {
		t.Skip("slow; runs without -short")
	}
	t.Parallel()
	r := protected(t)
	name := filepath.Join(r.dir, "AGENTS.md")
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for a := 0; a < 4; a++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				c := exec.Command(bin, "park")
				c.Dir, c.Env = r.dir, r.env()
				if out, err := c.CombinedOutput(); err != nil {
					t.Errorf("park: %s", out)
					return
				}
			}
		}()
	}
	var marks []string
	for i := 0; i < 40; i++ {
		mark := fmt.Sprintf("edit%dx", i)
		if err := writeAtomic(name, []byte(rules+"Lesson "+mark+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		marks = append(marks, mark)
		b := []byte(rules + "Lesson " + mark + "\n")
		for n := 0; ; n++ { // the next edit starts from the approved rules, like a new session
			now, err := os.ReadFile(name)
			if err != nil {
				if runtime.GOOS != "linux" && os.IsNotExist(err) {
					continue // only Linux and macOS can swap two files in one step
				}
				t.Fatalf("an agent found no rule file: %v", err)
			}
			if string(now) == rules {
				break
			}
			// The agent goes on writing while the first text is being handled.
			if time.Sleep(time.Millisecond); n < 400 {
				more := fmt.Sprintf("more%dx%dx", i, n)
				b = append(b, "Also "+more+"\n"...)
				if err := writeAtomic(name, b, 0o644); err != nil {
					t.Fatal(err)
				}
				marks = append(marks, more)
			}
		}
	}
	close(stop)
	wg.Wait()
	r.ok(bin, "park")
	checkKept(t, r, marks)
}

func checkKept(t *testing.T, r *repo, marks []string) {
	t.Helper()
	have := ""
	files, _ := filepath.Glob(filepath.Join(r.dir, ".git/ruleseal/queue/*.json"))
	for _, f := range files {
		var w Waiting
		b, _ := os.ReadFile(f)
		if err := json.Unmarshal(b, &w); err != nil {
			t.Fatal(err)
		}
		have += string(w.Text)
	}
	for _, m := range marks {
		if !strings.Contains(have, m) {
			t.Errorf("lost: %s", m)
		}
	}
}

// Agents commit in one folder while others look around in it. Git lets only one
// commit at a time through and says so; ruleseal must never be the reason.
func TestCommitsInOneFolder(t *testing.T) {
	t.Parallel()
	r := protected(t)
	outside := t.TempDir() // the pretend agents' scratch space, never inside the repo
	var marks []string
	var mu sync.Mutex
	var agents, others sync.WaitGroup
	stop := make(chan struct{})
	run := func(args ...string) (string, error) {
		c := exec.Command("git", args...)
		c.Dir, c.Env = r.dir, r.env()
		c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		out, err := c.CombinedOutput()
		return string(out), err
	}
	others.Add(1)
	go func() {
		defer others.Done()
		for {
			select {
			case <-stop:
				return
			default:
				run("status", "--short")
			}
		}
	}()
	for a := 0; a < 4; a++ {
		agents.Add(1)
		go func() {
			defer agents.Done()
			for i := 0; i < 6; i++ {
				mark := fmt.Sprintf("s%dx%dx", a, i)
				os.WriteFile(filepath.Join(r.dir, mark+".go"), []byte("package x\n"), 0o644)
				mu.Lock()
				b, _ := os.ReadFile(filepath.Join(r.dir, "AGENTS.md"))
				// Write the new text outside the repo and rename it in, like a
				// real editor. A temp file inside the repo can be swept up by
				// another agent's git add -A and committed half-made.
				tmp := filepath.Join(outside, mark+".tmp")
				if err := os.WriteFile(tmp, append(b, "Lesson "+mark+"\n"...), 0o644); err != nil {
					t.Error(err)
				} else if err := os.Rename(tmp, filepath.Join(r.dir, "AGENTS.md")); err != nil {
					t.Error(err)
				}
				marks = append(marks, mark)
				mu.Unlock()
				for try := 0; ; try++ {
					out, err := run("add", "-A")
					if err == nil {
						out, err = run("commit", "-qm", mark)
					}
					if strings.Contains(out, "cannot leave") || strings.Contains(out, "ruleseal:") || strings.Contains(out, "BLOCKED") {
						t.Errorf("ruleseal got in the way: %s", out)
					}
					if err == nil || strings.Contains(out, "nothing to commit") || strings.Contains(out, "nothing added") {
						break
					}
					if try > 200 {
						t.Errorf("never got through: %s", out)
						break
					}
					time.Sleep(20 * time.Millisecond)
				}
			}
		}()
	}
	agents.Wait()
	close(stop)
	others.Wait()
	r.ok(bin, "park")
	// They share one staging area, so one agent can add a rule in the moment
	// between another's check and its commit. The next commit must repair that.
	r.write("last.go", "package x\n")
	r.ok("git", "add", "last.go")
	r.ok("git", "commit", "-qm", "last") // must land, so the repair definitely runs
	if got := r.committed("AGENTS.md"); got != rules {
		t.Errorf("a rule nobody approved stayed on the branch:\n%s", got)
	}
	r.ok(bin, "check")
	if out := r.ok("git", "log", "--name-only", "--format="); strings.Contains(out, ".tmp-") {
		t.Errorf("a half-made file was committed:\n%s", out)
	}
	checkKept(t, r, marks)
}

// A person reads a suggestion while an agent goes on editing the same file.
func TestAgentEditsWhilePersonReads(t *testing.T) {
	r := protected(t)
	r.write("AGENTS.md", weak)
	r.ok(bin, "park")
	name := filepath.Join(r.dir, "AGENTS.md")
	whileReading = func() {
		if err := writeAtomic(name, []byte(rules+"Lesson late\n"), 0o644); err != nil {
			t.Error(err)
		}
	}
	defer func() { whileReading = nil }()
	r.approve("fine")
	if got := r.read("AGENTS.md"); got != weak {
		t.Errorf("the approved text is not in the folder:\n%s", got)
	}
	r.ok(bin, "check")
	checkKept(t, r, []string{"Lesson late"})
}

// An agent puts the old rules back while the person reads the change that was
// in the folder. The approved text must be there in the end all the same.
func TestParkedWhilePersonReads(t *testing.T) {
	r := protected(t)
	r.write("AGENTS.md", weak)
	whileReading = func() { r.ok(bin, "park") }
	defer func() { whileReading = nil }()
	r.approve("fine")
	if got := r.read("AGENTS.md"); got != weak {
		t.Errorf("the approved text is not in the folder:\n%s", got)
	}
	r.ok(bin, "check")
	if out := r.ok(bin, "queue"); !strings.Contains(out, "No rule changes are waiting") {
		t.Error(out)
	}
}

// A person approves while agents keep putting the approved rules back.
func TestApproveWhileOthersWork(t *testing.T) {
	if testing.Short() {
		t.Skip("slow; runs without -short")
	}
	t.Parallel()
	r := protected(t)
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for a := 0; a < 3; a++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				c := exec.Command(bin, "park")
				c.Dir, c.Env = r.dir, r.env()
				if out, err := c.CombinedOutput(); err != nil {
					t.Errorf("park: %s", out)
				}
			}
		}()
	}
	defer func() { close(stop); wg.Wait() }()
	for i := 0; i < 8; i++ {
		text := weak
		if i%2 == 1 {
			text = rules
		}
		r.write("AGENTS.md", text)
		time.Sleep(time.Duration(i*20) * time.Millisecond)
		r.approve("fine")
		for n := 0; n < 5; n++ {
			if got := r.read("AGENTS.md"); got != text {
				t.Fatalf("round %d: the approved text is not in the folder:\n%s", i, got)
			}
			time.Sleep(60 * time.Millisecond)
		}
		if out := r.ok(bin, "queue"); !strings.Contains(out, "No rule changes are waiting") {
			t.Fatalf("round %d: %s", i, out)
		}
		r.ok("git", "add", "-A")
		r.ok("git", "commit", "-qm", "approved")
	}
}

// Many programs save in two steps: empty the file, then write the new text. What
// is there in between is not a suggestion, and the text that follows must not
// get lost.
func TestHalfWrittenFile(t *testing.T) {
	t.Parallel()
	for _, pause := range []time.Duration{20, 60, 120, 250, 400} {
		r := protected(t)
		f, err := os.OpenFile(filepath.Join(r.dir, "AGENTS.md"), os.O_WRONLY|os.O_TRUNC, 0)
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			for _, part := range []string{weak[:10], weak[10:]} {
				time.Sleep(pause * time.Millisecond)
				if _, err := f.WriteString(part); err != nil {
					t.Error(err)
				}
			}
			f.Close()
		}()
		r.ok(bin, "park")
		<-done
		r.ok(bin, "park")
		files, _ := filepath.Glob(filepath.Join(r.dir, ".git/ruleseal/queue/*.json"))
		if len(files) != 1 {
			t.Errorf("pause %d ms: %d suggestions, want 1", pause, len(files))
		}
		checkKept(t, r, []string{weak})
		if out := r.ok(bin, "queue"); !strings.Contains(out, "1 rule change is waiting") {
			t.Errorf("pause %d ms: %s", pause, out)
		}
		if got := r.read("AGENTS.md"); got != rules {
			t.Errorf("pause %d ms: the approved rules are not back: %q", pause, got)
		}
	}
}

// "agent ... > AGENTS.md" empties the file at once and writes it much later,
// here after two commits of somebody else. The person must still get the text.
func TestSlowWriter(t *testing.T) {
	t.Parallel()
	r := protected(t)
	c := exec.Command("sh", "-c", "(read go; cat <<'EOF'\n"+weak+"EOF\n) > AGENTS.md")
	c.Dir = r.dir
	in, err := c.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(10 * time.Second); r.read("AGENTS.md") != ""; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the shell did not empty the file")
		}
	}
	for _, n := range []string{"one.go", "two.go"} {
		r.write(n, "package x\n")
		r.ok("git", "add", n)
		r.ok("git", "commit", "-qm", n)
		if got := r.read("AGENTS.md"); got != rules {
			t.Errorf("the approved rules are not back after %s: %q", n, got)
		}
	}
	if _, err := in.Write([]byte("go\n")); err != nil {
		t.Fatal(err)
	}
	if err := c.Wait(); err != nil {
		t.Fatal(err)
	}
	out := r.ok(bin, "queue")
	if !strings.Contains(out, "1 rule change is waiting") || !strings.Contains(out, "+ Agents may ask") {
		t.Errorf("the late text is not in the queue:\n%s", out)
	}
	r.approve("fine")
	if got := r.read("AGENTS.md"); got != weak {
		t.Errorf("approving did not bring it: %q", got)
	}
}

// Files that were moved away are deleted again, but not while they may change.
func TestMovedFilesAreCleanedUp(t *testing.T) {
	t.Parallel()
	r := protected(t)
	r.write("AGENTS.md", weak)
	r.ok(bin, "park")
	count := func() int {
		all, _ := filepath.Glob(filepath.Join(r.dir, ".git/ruleseal/.tmp-*"))
		return len(all)
	}
	r.ok(bin, "park")
	if n := count(); n != 2 {
		t.Fatalf("%d files are kept, want the file and its note", n)
	}
	notes, _ := filepath.Glob(filepath.Join(r.dir, ".git/ruleseal/.tmp-*.json"))
	old := time.Now().Add(-keepMoved - time.Minute)
	if err := os.Chtimes(notes[0], old, old); err != nil {
		t.Fatal(err)
	}
	r.ok(bin, "park")
	if n := count(); n != 0 {
		t.Errorf("%d files are left after an hour", n)
	}
}
