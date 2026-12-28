//go:build !windows

package main

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

// TestLongRandomRun lets an agent do random things to a repository, with a
// person approving now and then, and checks the promises after every step. It
// keeps its own list of what the person approved and does not ask the program.
//
// For a long run: RULESEAL_STEPS=2000 RULESEAL_SEED=1 go test -run LongRandom -timeout 0
func TestLongRandomRun(t *testing.T) {
	if testing.Short() {
		t.Skip("slow; runs without -short")
	}
	t.Parallel()
	steps, seeds := 40, []int64{1, 2, 3}
	if n, err := strconv.Atoi(os.Getenv("RULESEAL_STEPS")); err == nil {
		steps = n
	}
	if n, err := strconv.ParseInt(os.Getenv("RULESEAL_SEED"), 10, 64); err == nil {
		seeds = []int64{n}
	}
	for _, seed := range seeds {
		t.Run(fmt.Sprint("seed ", seed), func(t *testing.T) { (&soak{r: protected(t), rnd: rand.New(rand.NewSource(seed))}).run(t, steps) })
	}
}

type soak struct {
	r        *repo
	rnd      *rand.Rand
	n        int
	marks    []string        // unique words the agent put into rule files
	approved map[string]bool // path and text the person signed
	signed   string          // all signed text, to look for marks
	branches []string
	log      []string
}

var soakRules = []string{"AGENTS.md", "pkg/CLAUDE.md"}

// agent runs a command the way agents do, without a terminal.
func (s *soak) agent(name string, args ...string) (string, int) {
	c := exec.Command(name, args...)
	c.Dir, c.Env = s.r.dir, append(s.r.env(), "GIT_EDITOR=true")
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	out, _ := c.CombinedOutput()
	code := c.ProcessState.ExitCode()
	s.log = append(s.log, fmt.Sprintf("%s %s -> %d\n%s", filepath.Base(name), strings.Join(args, " "), code, out))
	return string(out), code
}

func (s *soak) text(p string) string {
	b, _ := os.ReadFile(filepath.Join(s.r.dir, p))
	return string(b)
}

// fine reports whether the version of p in a tree is one the person signed. The
// tree "" is the folder. A missing file is fine if nothing there approves it.
func (s *soak) fine(tree, p string) (string, bool) {
	if tree == "" {
		if _, err := os.Lstat(filepath.Join(s.r.dir, p)); err == nil {
			return s.text(p), s.approved[p+"\x00"+s.text(p)]
		}
		recs, _ := filepath.Glob(filepath.Join(s.r.dir, ".ruleseal/approvals/*.json"))
		for _, f := range recs {
			if b, _ := os.ReadFile(f); strings.Contains(string(b), `"path": "`+p+`"`) {
				return "(missing)", false
			}
		}
		return "", true
	}
	if text, code := s.r.try("git", "cat-file", "blob", tree+":"+p); code == 0 {
		return text, s.approved[p+"\x00"+text]
	}
	_, code := s.r.try("git", "grep", "-q", "-F", `"path": "`+p+`"`, tree, "--", ".ruleseal/approvals")
	return "(missing)", code != 0
}

func (s *soak) sign() {
	for _, p := range soakRules {
		if _, err := os.Lstat(filepath.Join(s.r.dir, p)); err == nil {
			s.approved[p+"\x00"+s.text(p)] = true
			s.signed += s.text(p)
		}
	}
}

func (s *soak) editRule() {
	s.n++
	mark := fmt.Sprintf("mark%dx", s.n)
	s.marks = append(s.marks, mark)
	p := soakRules[s.rnd.Intn(len(soakRules))]
	lines := strings.SplitAfter(s.text(p), "\n")
	i := s.rnd.Intn(len(lines))
	if s.rnd.Intn(3) == 0 {
		// Rewriting a line is only a loss if the line held somebody's mark.
		if !strings.Contains(lines[i], "mark") {
			lines[i] = "Rule " + mark + " MUST hold.\n"
		} else {
			lines[i] = strings.TrimSuffix(lines[i], "\n") + " " + mark + "\n"
		}
	} else {
		lines[i] = "Lesson " + mark + ".\n" + lines[i]
	}
	s.r.write(p, strings.Join(lines, ""))
	s.log = append(s.log, "edit "+p+" "+mark)
}

func (s *soak) work() string {
	s.n++
	p := fmt.Sprintf("src/f%d.go", s.n) // new names, so the code itself never conflicts
	s.r.write(p, fmt.Sprintf("package f%d\n", s.n))
	return p
}

func (s *soak) run(t *testing.T, steps int) {
	s.approved, s.branches = map[string]bool{}, []string{"main"}
	s.sign()
	for step := 0; step < steps; step++ {
		from := len(s.log)
		s.log = append(s.log, fmt.Sprintf("--- step %d", step))
		if why := s.step(); why == "" {
			why = s.promises()
			if why == "" {
				continue
			}
			t.Fatalf("step %d: %s\n%s", step, why, strings.Join(s.log[max(0, from-12):], "\n"))
		} else {
			t.Fatalf("step %d: %s\n%s", step, why, strings.Join(s.log[max(0, from-12):], "\n"))
		}
	}
}

func (s *soak) other() string { return s.branches[s.rnd.Intn(len(s.branches))] }

func (s *soak) step() string {
	committed := func(out string, code int, p string) string {
		if code != 0 {
			return "ordinary work was stopped"
		}
		if _, c := s.r.try("git", "cat-file", "-e", "HEAD:"+p); c != 0 {
			return "work is missing from the commit"
		}
		if strings.Contains(out, "still needs a person") {
			return ""
		}
		for _, p := range soakRules {
			if text, ok := s.fine("HEAD", p); !ok {
				return "the commit holds a version of " + p + " nobody approved:\n" + text
			}
			if text, ok := s.fine("", p); !ok {
				return "after the commit, agents read a version of " + p + " nobody approved:\n" + text
			}
		}
		return ""
	}
	switch k := s.rnd.Intn(100); {
	case k < 22:
		s.editRule()
	case k < 34: // commit everything
		p := s.work()
		s.agent("git", "add", "-A")
		out, code := s.agent("git", "commit", "-qm", "all")
		return committed(out, code, p)
	case k < 46: // commit only the work
		p := s.work()
		s.agent("git", "add", p)
		out, code := s.agent("git", "commit", "-qm", "work")
		return committed(out, code, p)
	case k < 50:
		p := s.work()
		s.agent("git", "add", "-A")
		out, code := s.agent("git", "commit", "-q", "--amend", "--no-edit")
		return committed(out, code, p)
	case k < 57: // skip the check
		s.work()
		s.agent("git", "add", "-A")
		s.agent("git", "commit", "-qnm", "skip")
	case k < 63 && len(s.branches) < 6:
		s.n++
		b := fmt.Sprint("b", s.n)
		if _, code := s.agent("git", "checkout", "-qb", b); code == 0 {
			s.branches = append(s.branches, b)
		}
	case k < 72:
		s.agent("git", "checkout", "-q", s.other()) // git may refuse, which loses nothing
	case k < 78:
		s.orUndo("merge", "-q", "--no-edit", s.other())
	case k < 82:
		s.orUndo("rebase", "-q", s.other())
	case k < 87:
		s.orUndo("cherry-pick", s.other())
	case k < 92:
		s.agent(bin, "park")
	default: // the person looks
		return s.person()
	}
	return ""
}

// orUndo runs a git command and undoes it if it stops half-way. Undoing can
// throw away edits that were in no commit yet. That is git, with or without
// ruleseal, which had no chance to see them, so those marks are not counted.
func (s *soak) orUndo(cmd string, args ...string) {
	before := s.text(soakRules[0]) + s.text(soakRules[1])
	if _, code := s.agent("git", append([]string{cmd}, args...)...); code == 0 {
		return
	}
	s.agent("git", cmd, "--abort")
	after := s.text(soakRules[0]) + s.text(soakRules[1])
	kept := s.marks[:0:0]
	for _, m := range s.marks {
		if !strings.Contains(before, m) || strings.Contains(after, m) {
			kept = append(kept, m)
		}
	}
	s.marks = kept
}

func (s *soak) person() string {
	out, code := s.r.terminal([]string{pass}, "approve", "-m", "ok")
	if strings.Contains(out, "rewrite the same lines") {
		q, _ := s.r.try(bin, "queue")
		for _, l := range strings.Split(q, "\n") {
			if len(l) > 10 && hexID(l[:8]) && l[8] == ' ' {
				if out, code = s.r.terminal([]string{pass}, "approve", l[:8], "-m", "ok"); code == 0 {
					break
				}
			}
		}
	}
	s.log = append(s.log, fmt.Sprintf("person approves -> %d\n%s", code, out))
	if code == 0 && strings.Contains(out, "Approved") {
		s.sign()
		if o, c := s.agent("git", "add", "-A"); c != 0 {
			return o
		}
		if _, c := s.agent("git", "commit", "-qm", "approved"); c != 0 {
			return "an approved change could not be committed"
		}
	}
	return ""
}

func hexID(s string) bool {
	_, err := strconv.ParseUint(s, 16, 64)
	return err == nil
}

// promises checks what must hold at any moment.
func (s *soak) promises() string {
	// 1. No text an agent wrote is gone.
	have := s.signed
	for _, p := range soakRules {
		have += s.text(p)
	}
	files, _ := filepath.Glob(filepath.Join(s.r.dir, ".git/ruleseal/queue/*.json"))
	for _, f := range files {
		var w Waiting
		if b, err := os.ReadFile(f); err != nil || json.Unmarshal(b, &w) != nil {
			return "the queue is damaged"
		}
		have += string(w.Text)
	}
	for _, m := range s.marks {
		if !strings.Contains(have, m) {
			// Git itself still has it if it is in a commit and in no folder now.
			if out, _ := s.r.try("git", "log", "--all", "-S", m, "--format=%h", "--", soakRules[0], soakRules[1]); strings.TrimSpace(out) == "" {
				return "lost: " + m
			}
		}
	}
	// 2. The person is never told that all is well when it is not.
	q, code := s.r.try(bin, "queue")
	if code > 1 {
		return "queue does not work:\n" + q
	}
	if code == 0 && strings.HasPrefix(q, "No rule changes are waiting.\n") && strings.Count(q, "\n") == 1 {
		for _, p := range soakRules {
			for tree, name := range map[string]string{"": "folder", "HEAD": "branch"} {
				if text, ok := s.fine(tree, p); !ok {
					return "false comfort: the " + name + " has an unapproved " + p + "\n" + text
				}
			}
		}
	}
	// 3. The pull request check lets nothing through that nobody approved.
	b := s.other()
	if out, code := s.r.try(bin, "check", "--base", "main", "--head", b); code == 0 {
		tree := strings.TrimSpace(s.r.ok("git", "merge-tree", "--write-tree", "main", b))
		for _, p := range soakRules {
			if text, ok := s.fine(tree, p); !ok {
				return "the pull request check passed an unapproved " + p + "\n" + text + out
			}
		}
	}
	return ""
}
