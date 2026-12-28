package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Some programs empty a rule file first and write the new text later, such as
// "agent ... > AGENTS.md". If the approved rules are put back in between, that
// text goes into the file that was moved away. So such a file is kept for a
// while, and whatever still arrives in it becomes a suggestion like any other.

const keepMoved = time.Hour

// Moved is the note next to a file that was moved away: what it was, and what it
// held when we last looked.
type Moved struct {
	Root string `json:"root"`
	Path string `json:"path"`
	Kind string `json:"kind"`
	Text []byte `json:"text"`
	Size int64  `json:"size"`
	Time int64  `json:"time"`
}

func (m Moved) last() Content { return Content{Kind: m.Kind, Text: m.Text} }

func (m Moved) unchanged(fi os.FileInfo) bool {
	return fi.Size() == m.Size && fi.ModTime().UnixNano() == m.Time
}

// watch keeps an eye on a file that was moved away. fi is from before c was read,
// so that a change in between is noticed later.
func watch(root, p, name string, fi os.FileInfo, c Content) error {
	m := Moved{Root: root, Path: p, Kind: c.Kind, Text: c.Text, Size: fi.Size(), Time: fi.ModTime().UnixNano()}
	return os.WriteFile(name+".json", encodeJSON(m), 0o600)
}

// moved lists the files that are being watched, by name.
func moved(root string) (map[string]Moved, error) {
	dir, err := workDir(root)
	if err != nil {
		return nil, err
	}
	names, err := filepath.Glob(filepath.Join(strings.NewReplacer("[", "\\[", "*", "\\*", "?", "\\?").Replace(dir), ".tmp-*.old*.json"))
	if err != nil {
		return nil, err
	}
	out := map[string]Moved{}
	for _, n := range names {
		var m Moved
		b, err := os.ReadFile(n)
		if err != nil || decodeStrict(b, &m) != nil || !filepath.IsLocal(filepath.FromSlash(m.Path)) {
			continue // another ruleseal is writing it, or it is not ours
		}
		out[strings.TrimSuffix(n, ".json")] = m
	}
	return out, nil
}

// gather saves what was written into files after they were moved away. The
// caller holds the queue.
func gather(root string, t *Tree, s *State) error {
	all, err := moved(root)
	if err != nil {
		return err
	}
	for name, m := range all {
		fi, err := os.Lstat(name)
		if errors.Is(err, os.ErrNotExist) {
			_ = remove(name + ".json")
			continue
		}
		if err != nil {
			return err
		}
		if m.unchanged(fi) {
			if note, err := os.Lstat(name + ".json"); err == nil && time.Since(note.ModTime()) > keepMoved {
				_ = remove(name)
				_ = remove(name + ".json")
			}
			continue
		}
		if m.Root != root {
			continue // the other worktree will see to it
		}
		for try := 0; try < 10 && fresh(fi); try++ { // still being written, perhaps
			time.Sleep(30 * time.Millisecond)
			if fi, err = os.Lstat(name); err != nil {
				return err
			}
		}
		c, err := contentAt(name)
		if err != nil {
			return err
		}
		if c.Kind == kindHuge {
			continue
		}
		if err := saveLater(root, t, s, m.Path, m.last(), c); err != nil {
			return err
		}
		if err := watch(root, m.Path, name, fi, c); err != nil {
			return err
		}
	}
	return nil
}

// saveLater puts a text in the queue that a program finished after we had seen
// the start of it. That start is not a suggestion of its own.
func saveLater(root string, t *Tree, s *State, p string, start, c Content) error {
	if same(start, c) || s.isCurrent(p, c) {
		return nil
	}
	if err := enqueue(root, t, s, Finding{Path: p, Now: c, Old: s.Heads[p]}, false); err != nil {
		return err
	}
	if start.Kind != kindFile || c.Kind != kindFile || !strings.HasPrefix(string(c.Text), string(start.Text)) {
		return nil
	}
	dir, err := queueDir(root)
	if err != nil {
		return err
	}
	ws, _, err := waiting(root, t, s)
	if err != nil {
		return err
	}
	branch, _ := git(root, "branch", "--show-current")
	for _, w := range ws {
		if w.Path == p && w.Branch == strings.TrimSpace(branch) && len(w.Parts) == 1 && same(w.content(), start) {
			if err := remove(filepath.Join(dir, w.id+".json")); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
	}
	return nil
}

// collect is gather for commands that otherwise only read. It takes its turn
// only when something arrived.
func collect(root string) error {
	all, err := moved(root)
	if err != nil {
		return err
	}
	for name, m := range all {
		fi, err := os.Lstat(name)
		if err != nil || m.Root != root || m.unchanged(fi) {
			continue
		}
		release, err := holdQueue(root)
		if err != nil {
			return err
		}
		defer release()
		t, s, _, err := diskFindings(root)
		if err != nil {
			return err
		}
		return gather(root, t, s)
	}
	return nil
}

// fresh reports whether a file changed a moment ago, so that a program may be
// half way through writing it.
func fresh(fi os.FileInfo) bool {
	age := time.Since(fi.ModTime())
	return age > -time.Second && age < 60*time.Millisecond
}

func anyFresh(root string, fs []Finding) bool {
	for _, f := range fs {
		if fi, err := os.Lstat(filepath.Join(root, filepath.FromSlash(f.Path))); err == nil && fresh(fi) {
			return true
		}
	}
	return false
}
