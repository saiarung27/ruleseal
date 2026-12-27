package main

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

const (
	kindFile    = "file"
	kindSymlink = "symlink"
	kindDeleted = "deleted"
)

// gitCommand ignores "git replace" entries, which could make git show different
// content from what a commit really holds.
func gitCommand(dir string, args ...string) *exec.Cmd {
	c := exec.Command("git", args...)
	c.Dir = dir
	c.Env = append(os.Environ(), "GIT_NO_REPLACE_OBJECTS=1")
	return c
}

func git(dir string, args ...string) (string, error) {
	c := gitCommand(dir, args...)
	var out, errb bytes.Buffer
	c.Stdout, c.Stderr = &out, &errb
	if err := c.Run(); err != nil {
		msg := strings.TrimSpace(errb.String())
		if msg == "" {
			msg = strings.TrimSpace(out.String())
		}
		return out.String(), fmt.Errorf("git %s: %s", args[0], msg)
	}
	return out.String(), nil
}

func repoRoot() (string, error) {
	s, err := git(".", "rev-parse", "--show-toplevel")
	if err != nil {
		return "", errors.New("this folder is not inside a git repository")
	}
	return strings.TrimRight(s, "\r\n"), nil
}

// A Tree is one version of the repository: the files on disk, the staged
// files, or a commit. Everything the tool decides is decided from a Tree, so
// the same rules apply before a commit and on a pull request.
type Tree struct {
	root  string
	files map[string]treeFile // slash-separated paths
}

type treeFile struct {
	symlink bool
	oid     string // empty for a file on disk
}

// Content is a file as the tool compares it. Line endings are normalised, so
// a Windows checkout of an approved file is still the approved file.
type Content struct {
	Kind string
	Text []byte
}

func (c Content) Hash() string {
	if c.Kind == kindDeleted {
		return ""
	}
	h := sha256.Sum256(c.Text)
	return hex.EncodeToString(h[:])
}

func (t *Tree) Has(p string) bool { _, ok := t.files[p]; return ok }

func (t *Tree) Paths() []string {
	ps := make([]string, 0, len(t.files))
	for p := range t.files {
		ps = append(ps, p)
	}
	sort.Strings(ps)
	return ps
}

// raw returns the bytes exactly as stored.
func (t *Tree) raw(p string) ([]byte, bool, error) {
	f, ok := t.files[p]
	if !ok {
		return nil, false, nil
	}
	if f.oid != "" {
		out, err := gitCommand(t.root, "cat-file", "blob", f.oid).Output()
		if err != nil {
			return nil, false, fmt.Errorf("cannot read %s from git", p)
		}
		return out, true, nil
	}
	full := filepath.Join(t.root, filepath.FromSlash(p))
	if f.symlink {
		s, err := os.Readlink(full)
		return []byte(filepath.ToSlash(s)), err == nil, err
	}
	b, err := os.ReadFile(full)
	return b, err == nil, err
}

func (t *Tree) Content(p string) (Content, error) {
	b, ok, err := t.raw(p)
	if err != nil {
		return Content{}, err
	}
	if !ok {
		return Content{Kind: kindDeleted}, nil
	}
	if t.files[p].symlink {
		return Content{Kind: kindSymlink, Text: b}, nil
	}
	return Content{Kind: kindFile, Text: bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n"))}, nil
}

func diskTree(root string) (*Tree, error) {
	out, err := git(root, "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	if err != nil {
		return nil, err
	}
	t := &Tree{root: root, files: map[string]treeFile{}}
	add := func(p string) {
		fi, err := os.Lstat(filepath.Join(root, filepath.FromSlash(p)))
		if err != nil || fi.IsDir() {
			return
		}
		t.files[p] = treeFile{symlink: fi.Mode()&os.ModeSymlink != 0}
	}
	for _, p := range strings.Split(out, "\x00") {
		if p != "" {
			add(p)
		}
	}
	// Read our own folder from disk even if someone added it to .gitignore.
	_ = filepath.WalkDir(filepath.Join(root, storeDir), func(full string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if rel, e := filepath.Rel(root, full); e == nil {
				add(filepath.ToSlash(rel))
			}
		}
		return nil
	})
	return t, nil
}

func stagedTree(root string) (*Tree, error) {
	out, err := git(root, "ls-files", "-z", "--stage")
	if err != nil {
		return nil, err
	}
	t := &Tree{root: root, files: map[string]treeFile{}}
	for _, line := range strings.Split(out, "\x00") {
		meta, p, ok := strings.Cut(line, "\t")
		f := strings.Fields(meta)
		if !ok || len(f) != 3 || f[0] == "160000" {
			continue
		}
		t.files[p] = treeFile{symlink: f[0] == "120000", oid: f[1]}
	}
	return t, nil
}

func commitTree(root, rev string) (*Tree, error) {
	out, err := git(root, "ls-tree", "-r", "-z", "--full-tree", "--end-of-options", rev)
	if err != nil {
		return nil, err
	}
	t := &Tree{root: root, files: map[string]treeFile{}}
	for _, line := range strings.Split(out, "\x00") {
		meta, p, ok := strings.Cut(line, "\t")
		f := strings.Fields(meta)
		if !ok || len(f) != 3 || f[1] != "blob" {
			continue
		}
		t.files[p] = treeFile{symlink: f[0] == "120000", oid: f[2]}
	}
	return t, nil
}

// mergedTree is what the base branch would contain after merging head. Using
// it, and not head alone, means a branch cut before ruleseal was set up cannot
// be used to bring in an old, unprotected version of the rules.
func mergedTree(root, base, head string) (*Tree, error) {
	for _, r := range []string{base, head} {
		if _, err := git(root, "rev-parse", "--verify", "--quiet", "--end-of-options", r+"^{commit}"); err != nil {
			return nil, fmt.Errorf("cannot find commit %q", r)
		}
	}
	out, err := git(root, "merge-tree", "--write-tree", "--no-messages", base, head)
	if err != nil {
		return nil, fmt.Errorf("%s does not merge cleanly into %s (or git is older than 2.38); fix that first", head, base)
	}
	return commitTree(root, strings.TrimSpace(out))
}

// ---- which files count as rules ----

func isRuleName(p string) bool {
	low := strings.ToLower(p)
	base := path.Base(low)
	switch base {
	case "agents.md", "agents.override.md", "claude.md", "claude.local.md", "gemini.md",
		".cursorrules", ".windsurfrules", ".clinerules", "copilot-instructions.md":
		return true
	}
	in := func(d string) bool { return strings.HasPrefix(low, d) || strings.Contains(low, "/"+d) }
	return in(".claude/rules/") || in(".cursor/rules/") || in(".windsurf/rules/") ||
		in(".devin/rules/") || in(".clinerules/") || in(".github/instructions/")
}

var importRE = regexp.MustCompile(`(?:^|\s)@([^\s` + "`" + `]+)`)

// linkedPaths returns the in-repo files that a rule file pulls in, either as a
// symlink or with an @path import. An agent reads those as rules too.
func linkedPaths(p string, c Content) []string {
	resolve := func(ref string) string {
		if ref == "" || strings.HasPrefix(ref, "/") || strings.HasPrefix(ref, "~") {
			return ""
		}
		r := path.Join(path.Dir(p), ref)
		if r == ".." || strings.HasPrefix(r, "../") || strings.HasPrefix(r, storeDir+"/") {
			return ""
		}
		return r
	}
	if c.Kind == kindSymlink {
		if r := resolve(string(c.Text)); r != "" {
			return []string{r}
		}
		return nil
	}
	var out []string
	fenced := false
	sc := bufio.NewScanner(bytes.NewReader(c.Text))
	sc.Buffer(make([]byte, 1<<16), 1<<26)
	for sc.Scan() {
		line := sc.Text()
		if t := strings.TrimSpace(line); strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") {
			fenced = !fenced
			continue
		}
		if fenced {
			continue
		}
		for _, m := range importRE.FindAllStringSubmatch(line, -1) {
			for _, ref := range []string{m[1], strings.TrimRight(m[1], ".,;:!?)")} {
				if r := resolve(ref); r != "" {
					out = append(out, r)
				}
			}
		}
	}
	return out
}

// rulePaths lists every protected path in a tree. known holds paths that have
// been approved before, so that deleting a rule file is noticed.
func rulePaths(t *Tree, known map[string]bool) ([]string, error) {
	set := map[string]bool{}
	var queue []string
	push := func(p string) {
		if !set[p] {
			set[p] = true
			queue = append(queue, p)
		}
	}
	for p := range t.files {
		if isRuleName(p) && !strings.HasPrefix(p, storeDir+"/") {
			push(p)
		}
	}
	for p := range known {
		if isRuleName(p) || p == configPath {
			push(p)
		}
	}
	if t.Has(configPath) {
		push(configPath)
	}
	for len(queue) > 0 {
		p := queue[0]
		queue = queue[1:]
		if p == configPath {
			continue
		}
		c, err := t.Content(p)
		if err != nil {
			return nil, err
		}
		if c.Kind == kindDeleted {
			continue
		}
		for _, l := range linkedPaths(p, c) {
			if t.Has(l) || known[l] {
				push(l)
			}
		}
	}
	out := make([]string, 0, len(set))
	for p := range set {
		out = append(out, p)
	}
	sort.Strings(out)
	return out, nil
}

func writeAtomic(name string, data []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(name), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = io.Copy(f, bytes.NewReader(data))
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err == nil {
		err = os.Chmod(f.Name(), mode)
	}
	if err == nil {
		err = os.Rename(f.Name(), name)
	}
	return err
}
