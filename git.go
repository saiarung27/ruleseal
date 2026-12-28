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
	"strconv"
	"strings"
)

const (
	kindFile    = "file"
	kindSymlink = "symlink"
	kindDeleted = "deleted"
	kindHuge    = "too large" // never approved, so never written to an approval
)

// gitCommand ignores "git replace" entries, which could make git show different
// content from what a commit really holds.
func gitCommand(dir string, args ...string) *exec.Cmd {
	c := exec.Command("git", args...)
	c.Dir = dir
	c.Env = append(os.Environ(), "GIT_NO_REPLACE_OBJECTS=1")
	noWindow(c)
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
	root   string
	disk   bool
	files  map[string]treeFile // slash-separated paths
	nested []string            // submodules and other repositories inside this one
	hidden []string            // rule files on disk that git ignores, so nothing checks them
	blobs  *blobReader
}

// maxFile is the largest rule file or approval that is read. Nobody can review
// more than this, and it keeps a huge file from stalling the check.
const maxFile = 1 << 20

var errTooLarge = errors.New("too large")

// blobReader reads many files from one git process. Starting git once per file
// would make the check slower with every approval.
type blobReader struct {
	in  io.Writer
	out *bufio.Reader
}

var running []func() // how to end each git process that is still reading

// stopGit ends them early. Otherwise they end together with this program.
func stopGit() {
	for _, stop := range running {
		stop()
	}
	running = nil
}

func (t *Tree) blob(oid string) ([]byte, error) {
	if t.blobs == nil {
		c := gitCommand(t.root, "cat-file", "--batch") // ends when this program does
		in, err := c.StdinPipe()
		if err != nil {
			return nil, err
		}
		out, err := c.StdoutPipe()
		if err != nil {
			return nil, err
		}
		if err := c.Start(); err != nil {
			return nil, err
		}
		t.blobs = &blobReader{in, bufio.NewReader(out)}
		running = append(running, func() { in.Close(); _ = c.Wait() })
	}
	if _, err := fmt.Fprintln(t.blobs.in, oid); err != nil {
		return nil, err
	}
	head, err := t.blobs.out.ReadString('\n')
	if err != nil {
		return nil, err
	}
	f := strings.Fields(head) // "<id> blob <size>", or "<id> missing"
	if len(f) != 3 || f[0] != oid || f[1] != "blob" {
		return nil, errors.New("not found")
	}
	size, err := strconv.ParseInt(f[2], 10, 64)
	if err != nil {
		return nil, err
	}
	if size > maxFile {
		if _, err := io.CopyN(io.Discard, t.blobs.out, size+1); err != nil {
			return nil, err
		}
		return nil, errTooLarge
	}
	b := make([]byte, size+1) // git adds a new line after each file
	if _, err := io.ReadFull(t.blobs.out, b); err != nil {
		return nil, err
	}
	return b[:size], nil
}

func readSmall(name string) ([]byte, error) {
	var f *os.File
	err := patiently(func() (err error) { f, err = os.Open(name); return err })
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxFile+1))
	if err == nil && len(b) > maxFile {
		return nil, errTooLarge
	}
	return b, err
}

type treeFile struct {
	symlink bool
	oid     string   // empty for a file on disk
	mode    string   // as git writes it, such as 100644
	mem     *Content // text that is not in the folder yet, see with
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

// raw returns the bytes exactly as stored, or errTooLarge.
func (t *Tree) raw(p string) ([]byte, bool, error) {
	f, ok := t.files[p]
	if !ok {
		return nil, false, nil
	}
	if f.mem != nil {
		return f.mem.Text, true, nil
	}
	if f.oid != "" {
		b, err := t.blob(f.oid)
		if err != nil {
			return nil, false, fmt.Errorf("cannot read %s from git: %w", p, err)
		}
		return b, true, nil
	}
	full := filepath.Join(t.root, filepath.FromSlash(p))
	if f.symlink {
		s, err := os.Readlink(full)
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		return []byte(filepath.ToSlash(s)), err == nil, err
	}
	b, err := readSmall(full)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil // another program removed it just now
	}
	return b, err == nil, err
}

func (t *Tree) Content(p string) (Content, error) {
	b, ok, err := t.raw(p)
	if errors.Is(err, errTooLarge) {
		return Content{Kind: kindHuge}, nil
	}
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

// with is the tree as it would be with one file changed.
func (t *Tree) with(p string, c Content) *Tree {
	next := *t
	next.files = make(map[string]treeFile, len(t.files)+1)
	for q, f := range t.files {
		next.files[q] = f
	}
	if delete(next.files, p); c.Kind != kindDeleted {
		next.files[p] = treeFile{symlink: c.Kind == kindSymlink, mem: &c}
	}
	return &next
}

func diskTree(root string) (*Tree, error) {
	out, err := git(root, "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	if err != nil {
		return nil, err
	}
	t := &Tree{root: root, disk: true, files: map[string]treeFile{}}
	add := func(p string) {
		fi, err := os.Lstat(filepath.Join(root, filepath.FromSlash(p)))
		if err != nil {
			return
		}
		if fi.IsDir() { // git lists a folder only when it is another repository
			t.nested = append(t.nested, strings.TrimSuffix(p, "/"))
			return
		}
		if fi.Mode()&(os.ModeNamedPipe|os.ModeSocket|os.ModeDevice) != 0 {
			return // git cannot commit these, and reading a pipe could wait forever
		}
		t.files[p] = treeFile{symlink: fi.Mode()&os.ModeSymlink != 0}
	}
	for _, p := range strings.Split(out, "\x00") {
		if p != "" {
			add(p)
		}
	}
	if err := t.findHidden(); err != nil {
		return nil, err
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

// findHidden looks for rule files that git ignores. Agents read them all the
// same, and an agent could hide its own that way. Folders ignored as a whole,
// such as node_modules, are skipped unless they are an agent's own.
func (t *Tree) findHidden() error {
	out, err := git(t.root, "ls-files", "-z", "--others", "--ignored", "--exclude-standard", "--directory")
	if err != nil {
		return err
	}
	for _, p := range strings.Split(out, "\x00") {
		dir, isDir := strings.CutSuffix(p, "/")
		switch {
		case p == "" || strings.HasPrefix(p, storeDir+"/"):
		case !isDir && isRuleName(p):
			t.hidden = append(t.hidden, p)
		case isDir && holdsRules(dir):
			_ = filepath.WalkDir(filepath.Join(t.root, filepath.FromSlash(dir)), func(full string, d os.DirEntry, err error) error {
				if rel, e := filepath.Rel(t.root, full); err == nil && e == nil && !d.IsDir() && isRuleName(filepath.ToSlash(rel)) {
					t.hidden = append(t.hidden, filepath.ToSlash(rel))
				}
				return nil
			})
		}
	}
	return nil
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
		if !ok || len(f) != 3 {
			continue
		}
		if f[0] == "160000" {
			t.nested = append(t.nested, p)
			continue
		}
		t.files[p] = treeFile{symlink: f[0] == "120000", oid: f[1], mode: f[0]}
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
		if !ok || len(f) != 3 {
			continue
		}
		if f[1] == "commit" {
			t.nested = append(t.nested, p)
			continue
		}
		t.files[p] = treeFile{symlink: f[0] == "120000", oid: f[2], mode: f[0]}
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
	if low == ".github/workflows/ruleseal.yml" || low == ".github/workflows/ruleseal.yaml" {
		return true // the pull request check, or a change could switch it off for later ones
	}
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

// importsIn returns the @path references in a rule file, outside code blocks.
func importsIn(text []byte) []string {
	var out []string
	fenced := false
	sc := bufio.NewScanner(bytes.NewReader(text))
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
			out = append(out, m[1])
			if t := strings.TrimRight(m[1], ".,;:!?)"); t != m[1] {
				out = append(out, t)
			}
		}
	}
	return out
}

func isDocument(p string) bool {
	switch strings.ToLower(path.Ext(p)) {
	case ".md", ".mdc", ".markdown", ".txt", ".rst", ".adoc":
		return true
	}
	return false
}

func leavesRepo(p string) bool {
	return p == ".." || strings.HasPrefix(p, "../") || strings.HasPrefix(p, "/") || strings.HasPrefix(p, "~") ||
		len(p) > 1 && p[1] == ':'
}

// follow resolves p through every symlink in the tree. It returns the links on
// the way and the final path, or outside=true if the path leaves the repo.
func (t *Tree) follow(p string) (links []string, final string, outside bool, err error) {
	for hop := 0; hop < 40; hop++ {
		parts := strings.Split(p, "/")
		moved := false
		for i := range parts {
			prefix := strings.Join(parts[:i+1], "/")
			if f, ok := t.files[prefix]; !ok || !f.symlink {
				continue
			}
			target, _, err := t.raw(prefix)
			if err != nil {
				return nil, "", false, err
			}
			links = append(links, prefix)
			if leavesRepo(string(target)) && !strings.HasPrefix(string(target), "..") {
				return links, "", true, nil
			}
			p = path.Join(append([]string{path.Dir(prefix), string(target)}, parts[i+1:]...)...)
			if leavesRepo(p) {
				return links, "", true, nil
			}
			moved = true
			break
		}
		if !moved {
			return links, p, false, nil
		}
	}
	return links, "", true, nil // a loop of links leads nowhere we can check
}

// holdsRules reports whether a link at p could stand in for a rules folder.
func holdsRules(p string) bool {
	switch strings.ToLower(path.Base(p)) {
	case ".claude", ".cursor", ".github", ".windsurf", ".devin":
		return true
	}
	return isRuleName(p + "/x.md")
}

// rulePaths lists every protected path in a tree, and notes on rules it can see
// but not protect. known holds paths that have been approved before, so that
// deleting a rule file is noticed.
func rulePaths(t *Tree, known map[string]bool) (paths, notes []string, err error) {
	set, noted := map[string]bool{}, map[string]bool{}
	var queue []string
	push := func(p string) {
		if !set[p] && !strings.HasPrefix(p, storeDir+"/") {
			set[p] = true
			queue = append(queue, p)
		}
	}
	note := func(f string, a ...any) {
		if n := fmt.Sprintf(f, a...); !noted[n] {
			noted[n] = true
			notes = append(notes, n)
		}
	}
	// macOS and Windows open docs/a.md when a rule says Docs/A.md, so match
	// names without looking at case.
	fold := map[string][]string{}
	for p := range t.files {
		fold[strings.ToLower(p)] = append(fold[strings.ToLower(p)], p)
	}
	for p := range known {
		if !t.Has(p) {
			fold[strings.ToLower(p)] = append(fold[strings.ToLower(p)], p)
		}
	}
	// reach adds whatever an agent would read at p.
	reach := func(from, p string) error {
		links, final, outside, err := t.follow(p)
		if err != nil {
			return err
		}
		for _, l := range links {
			push(l)
		}
		if outside {
			note("%s leads to a file outside this repository, which ruleseal cannot protect", from)
			return nil
		}
		for _, q := range fold[strings.ToLower(final)] {
			push(q)
		}
		return nil
	}
	for p, f := range t.files {
		if strings.HasPrefix(p, storeDir+"/") {
			continue
		}
		if isRuleName(p) || f.symlink && holdsRules(p) {
			push(p)
		}
	}
	for p := range known {
		if isRuleName(p) || holdsRules(p) {
			push(p)
		}
	}
	if t.Has(configPath) || known[configPath] {
		set[configPath] = true
	}
	for len(queue) > 0 {
		p := queue[0]
		queue = queue[1:]
		c, err := t.Content(p)
		if err != nil {
			return nil, nil, err
		}
		if c.Kind == kindSymlink {
			if err := reach(p, p); err != nil {
				return nil, nil, err
			}
			_, final, outside, err := t.follow(p)
			if err != nil {
				return nil, nil, err
			}
			if outside {
				continue
			}
			inFolder := func(q string) { // a linked folder: its files are rules under the link's name
				if rest, ok := strings.CutPrefix(q, final+"/"); ok && (isRuleName(p+"/"+rest) || holdsRules(p+"/"+rest) && t.files[q].symlink) {
					push(q)
				}
			}
			for q := range t.files {
				inFolder(q)
			}
			for q := range known {
				inFolder(q)
			}
			if c, err = t.Content(final); err != nil {
				return nil, nil, err
			}
		}
		if c.Kind != kindFile {
			continue
		}
		for _, ref := range importsIn(c.Text) {
			full := path.Join(path.Dir(p), ref)
			if strings.HasPrefix(ref, "/") || strings.HasPrefix(ref, "~") || leavesRepo(full) {
				switch ext := strings.ToLower(path.Ext(ref)); {
				case strings.HasPrefix(ref, "/") && ext != ".md" && ext != ".mdc" && ext != ".txt":
					// "@/components" is a common code alias, not an import.
				default:
					note("%s pulls in %s, which is outside this repository, so ruleseal cannot protect it", p, ref)
				}
				continue
			}
			if !isDocument(full) {
				// Work files such as package.json change all the time. Holding
				// them back would break the commit they belong to.
				if _, final, _, err := t.follow(full); err == nil && t.Has(final) && !isRuleName(final) {
					note("%s pulls in %s. Only documents such as .md files are protected, so changes to it are not checked", p, ref)
					continue
				}
			}
			if err := reach(p, full); err != nil {
				return nil, nil, err
			}
		}
	}
	for p := range set {
		paths = append(paths, p)
	}
	for _, n := range t.nested {
		if t.disk {
			// A submodule that is not checked out has no files for an agent to read.
			if _, err := os.Lstat(filepath.Join(t.root, filepath.FromSlash(n), ".git")); err != nil {
				continue
			}
			sub, err := diskTree(filepath.Join(t.root, filepath.FromSlash(n)))
			if err != nil {
				return nil, nil, err
			}
			has := false
			for p := range sub.files {
				has = has || isRuleName(p)
			}
			if !has {
				continue
			}
		}
		note("%s is a separate repository, so rule files inside it are not checked here", n)
	}
	for _, p := range t.hidden {
		note("agents read %s, but git ignores it, so changes to it are not checked", p)
	}
	sort.Strings(paths)
	sort.Strings(notes)
	return paths, notes, nil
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
		err = move(f.Name(), name)
	}
	if err != nil {
		return err
	}
	// Without this a power cut could undo the rename. Not every system can sync
	// a folder, and the file itself is complete either way.
	if d, err := os.Open(filepath.Dir(name)); err == nil {
		_ = d.Sync()
		d.Close()
	}
	return nil
}
