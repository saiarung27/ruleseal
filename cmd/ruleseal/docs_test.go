//go:build !windows

package main

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const top = "../.."

func documents(t *testing.T) map[string]string {
	docs := map[string]string{}
	err := filepath.WalkDir(top, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == ".git" || d.Name() == "dist") {
			return filepath.SkipDir
		}
		if ext := filepath.Ext(p); ext == ".md" || ext == ".yml" {
			b, err := os.ReadFile(p)
			docs[p] = string(b)
			return err
		}
		return nil
	})
	if err != nil || len(docs) < 10 {
		t.Fatal(len(docs), err)
	}
	return docs
}

func TestDocumentLinks(t *testing.T) {
	t.Parallel()
	link := regexp.MustCompile(`\]\(([^)\s]+)\)|(?:href|src)="([^"]+)"`)
	ours := "https://github.com/saiarung27/ruleseal/blob/main/"
	n := 0
	for file, text := range documents(t) {
		for _, m := range link.FindAllStringSubmatch(text, -1) {
			to := m[1] + m[2]
			at := filepath.Join(filepath.Dir(file), strings.SplitN(to, "#", 2)[0])
			if strings.HasPrefix(to, ours) {
				at = filepath.Join(top, strings.TrimPrefix(to, ours))
			} else if strings.Contains(to, "://") || strings.HasPrefix(to, "#") {
				continue
			}
			n++
			if _, err := os.Stat(at); err != nil {
				t.Errorf("%s links to %s, which is not there", file, to)
			}
		}
	}
	if n < 20 {
		t.Errorf("only %d links found; is this test still looking?", n)
	}
}

// Every command the documents mention must exist.
func TestDocumentCommands(t *testing.T) {
	t.Parallel()
	help, _ := exec.Command(bin, "help").CombinedOutput()
	known := map[string]bool{"help": true, "version": true}
	for _, m := range regexp.MustCompile(`(?m)^  ruleseal ([a-z-]+)`).FindAllStringSubmatch(string(help), -1) {
		known[m[1]] = true
	}
	command := regexp.MustCompile("(?m)(?:`|^\x00|\\$ |&& )(?:\\./)?ruleseal ([a-z][a-z-]*)")
	n := 0
	for file, text := range documents(t) {
		lines, code := strings.Split(text, "\n"), false
		for i, l := range lines { // in a code block, a line can start with the command
			if strings.HasPrefix(l, "```") {
				code = !code
			} else if code {
				lines[i] = "\x00" + l
			}
		}
		for _, m := range command.FindAllStringSubmatch(strings.Join(lines, "\n"), -1) {
			if n++; !known[m[1]] {
				t.Errorf("%s mentions %q", file, m[0])
			}
		}
	}
	if n < 20 {
		t.Errorf("only %d commands found; is this test still looking?", n)
	}
}

// An action that is named by a tag can change after we have looked at it.
func TestActionsArePinned(t *testing.T) {
	t.Parallel()
	uses := regexp.MustCompile(`(?m)^\s*(?:- )?uses: (\S+)`)
	n := 0
	for file, text := range documents(t) {
		if filepath.Ext(file) != ".yml" {
			continue
		}
		for _, m := range uses.FindAllStringSubmatch(text, -1) {
			if n++; m[1] != "./" && !regexp.MustCompile(`@[0-9a-f]{40}$`).MatchString(m[1]) {
				t.Errorf("%s: %s is not pinned to a commit", file, m[1])
			}
		}
	}
	if n < 5 {
		t.Errorf("only %d actions found; is this test still looking?", n)
	}
}

func TestReleaseNotes(t *testing.T) {
	t.Parallel()
	if out, err := exec.Command("sh", top+"/scripts/notes.sh", "Unreleased").CombinedOutput(); err != nil || !strings.Contains(string(out), "first release") {
		t.Errorf("%v %s", err, out)
	}
	if out, err := exec.Command("sh", top+"/scripts/notes.sh", "v99.0.0").CombinedOutput(); err == nil {
		t.Errorf("made up notes for a version that is not there: %s", out)
	}
}
