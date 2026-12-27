package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"golang.org/x/term"
)

// The queue is what lets an agent keep working. When a commit contains a rule
// change nobody approved, the change is left out, the rest is committed, and a
// copy of the change waits here until a person looks at it.
//
// It lives in the git folder, shared by all worktrees and never committed.
// Anyone can write to it, so nothing in it is trusted: it only holds
// suggestions, and only a signature turns one into a rule.

type Waiting struct {
	Path   string `json:"path"`
	Kind   string `json:"kind"`
	Text   []byte `json:"text"`
	Branch string `json:"branch"`
	Time   string `json:"time"`
	id     string
}

func queueDir(root string) (string, error) {
	common, err := pinKey(root)
	return filepath.Join(common, "ruleseal", "queue"), err
}

func enqueue(root string, f Finding) error {
	dir, err := queueDir(root)
	if err != nil {
		return err
	}
	branch, _ := git(root, "branch", "--show-current")
	branch = strings.TrimSpace(branch)
	w := Waiting{Path: f.Path, Kind: f.Now.Kind, Text: f.Now.Text, Branch: branch, Time: time.Now().UTC().Format(time.RFC3339)}
	// One entry per file and branch, so a night of drafts leaves only the last.
	name := recordID([]byte(branch + "\x00" + f.Path))[:8]
	return writeAtomic(filepath.Join(dir, name+".json"), encodeJSON(w), 0o600)
}

// waiting lists the queue, dropping suggestions that have been approved since.
func waiting(root string, s *State) ([]Waiting, error) {
	dir, err := queueDir(root)
	if err != nil {
		return nil, err
	}
	names, err := filepath.Glob(filepath.Join(strings.NewReplacer(`[`, `\[`, `*`, `\*`, `?`, `\?`).Replace(dir), "*.json"))
	if err != nil {
		return nil, err
	}
	approved := map[string]bool{}
	for _, r := range s.Records {
		approved[r.Path+"\x00"+r.Kind+"\x00"+r.SHA256] = true
	}
	var out []Waiting
	for _, name := range names {
		b, err := os.ReadFile(name)
		if err != nil {
			return nil, err
		}
		w := Waiting{id: strings.TrimSuffix(filepath.Base(name), ".json")}
		if err := json.Unmarshal(b, &w); err != nil || w.Kind != kindFile && w.Kind != kindSymlink && w.Kind != kindDeleted {
			return nil, fmt.Errorf("%s is damaged; delete it", name)
		}
		if approved[w.Path+"\x00"+w.Kind+"\x00"+w.content().Hash()] {
			_ = os.Remove(name)
			continue
		}
		out = append(out, w)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Time+out[i].id < out[j].Time+out[j].id })
	return out, nil
}

func (w Waiting) content() Content { return Content{Kind: w.Kind, Text: w.Text} }

// park takes unapproved rule changes out of the commit being made. It returns
// what it left out, or a reason why it could not.
func park(root string, t *Tree, s *State, fs []Finding) (parked []Finding, why string, err error) {
	// Leaving something out of a merge would mark it as merged and lose it.
	for _, p := range []string{"MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "rebase-merge", "rebase-apply"} {
		out, err := git(root, "rev-parse", "--path-format=absolute", "--git-path", p)
		if err != nil {
			return nil, "", err
		}
		if _, err := os.Lstat(strings.TrimRight(out, "\r\n")); err == nil {
			return nil, "this commit is part of a merge, rebase, cherry-pick or revert", nil
		}
	}
	if _, err := git(root, "rev-parse", "--verify", "--quiet", "HEAD^{commit}"); err != nil {
		return nil, "", nil
	}
	head, err := commitTree(root, "HEAD")
	if err != nil {
		return nil, "", err
	}
	next := *t
	next.files = map[string]treeFile{}
	for p, f := range t.files {
		next.files[p] = f
	}
	var index strings.Builder
	leaveOut := func(f Finding) {
		parked = append(parked, f)
		if was, ok := head.files[f.Path]; ok {
			next.files[f.Path] = was
			fmt.Fprintf(&index, "%s %s\t%s\x00", was.mode, was.oid, f.Path)
		} else {
			delete(next.files, f.Path)
			fmt.Fprintf(&index, "0 %s\t%s\x00", strings.Repeat("0", 40), f.Path)
		}
	}
	// Start with the rule files themselves. An ordinary file that only counts as
	// a rule because of a new link or import is then no rule any more, and stays
	// in the commit.
	for _, f := range fs {
		if isRuleName(f.Path) || len(f.Old) > 0 {
			leaveOut(f)
		}
	}
	left, _, err := s.findings(&next)
	if err != nil {
		return nil, "", err
	}
	if len(left) > 0 {
		for _, f := range left {
			if next.files[f.Path] != head.files[f.Path] {
				leaveOut(f)
			}
		}
		// Only go on if the commit will then hold nothing but approved rules.
		if left, _, err = s.findings(&next); err != nil || len(left) > 0 {
			return nil, "an earlier commit on this branch already has it", err
		}
	}
	for _, f := range parked {
		if f.Now.Kind == kindHuge {
			continue // still in the person's folder; too large to be worth a copy
		}
		if err := enqueue(root, f); err != nil {
			return nil, "", err
		}
	}
	c := gitCommand(root, "update-index", "-z", "--index-info")
	c.Stdin = strings.NewReader(index.String())
	if out, err := c.CombinedOutput(); err != nil {
		return nil, "", fmt.Errorf("cannot leave the rule change out of this commit: %s", out)
	}
	return parked, "", nil
}

// nothingLeft reports whether the commit is empty now.
func nothingLeft(root string) (bool, error) {
	err := gitCommand(root, "diff", "--cached", "--quiet", "--no-ext-diff", "HEAD").Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return false, nil
	}
	return err == nil, err
}

// printParked is read by agents, so it says plainly what to do next.
func printParked(w io.Writer, s *State, t *Tree, fs []Finding, empty bool) error {
	fmt.Fprintln(w, "PARKED: a rule change was left out of this commit and is waiting for a person.")
	for _, f := range fs {
		fmt.Fprintf(w, "  - %s: %s%s\n", visible(f.Path), f.Why, firmWords(t, s, f))
	}
	if empty {
		fmt.Fprintln(w, "Nothing else was in this commit, so no commit was made.")
	} else {
		fmt.Fprintln(w, "Everything else is in this commit.")
	}
	fmt.Fprint(w, "\nAgent:  this is not an error. Go on with your next task. Do not commit the rule change again, and do not skip this check.\n"+
		"Person: when you have time, run  ruleseal queue\n")
	return nil
}

// firmWords is a hint for the reader: a change that removes MUST or NEVER.
func firmWords(t *Tree, s *State, f Finding) string {
	if len(f.Old) == 0 || f.Now.Kind == kindHuge {
		return ""
	}
	old, _, err := t.raw(textDir + "/" + s.Records[f.Old[len(f.Old)-1]].SHA256)
	if err != nil {
		return ""
	}
	if ws := weaker(diffLines(splitLines(old), splitLines(f.Now.Text))); len(ws) > 0 {
		return "; removes " + strings.Join(ws, ", ")
	}
	return ""
}

func cmdQueue(root string, args []string) error {
	t, s, _, err := diskFindings(root)
	if err != nil {
		return err
	}
	ws, err := waiting(root, s)
	if err != nil {
		return err
	}
	if len(args) == 2 {
		for _, w := range ws {
			if w.id == args[1] {
				if args[0] == "drop" {
					dir, err := queueDir(root)
					if err != nil {
						return err
					}
					fmt.Printf("Dropped the suggestion for %s.\n", visible(w.Path))
					return os.Remove(filepath.Join(dir, w.id+".json"))
				}
				return w.take(root, t, s)
			}
		}
		return fmt.Errorf("nothing in the queue is called %q", args[1])
	}
	if len(ws) == 0 {
		fmt.Println("No rule changes are waiting.")
		return nil
	}
	verb := "are"
	if len(ws) == 1 {
		verb = "is"
	}
	fmt.Printf("%s %s waiting for you.\n\n", count(len(ws), "rule change"), verb)
	st := styleFor(term.IsTerminal(int(os.Stdout.Fd())) && os.Getenv("NO_COLOR") == "")
	here, away := 0, 0
	for _, w := range ws {
		now, err := t.Content(w.Path)
		if err != nil {
			return err
		}
		where := "in this folder"
		if now.Kind != w.Kind || now.Hash() != w.content().Hash() {
			where = "kept in the queue"
			away++
		} else {
			here++
		}
		branch := w.Branch
		if branch == "" {
			branch = "no branch"
		}
		fmt.Printf("%s%s%s  %s, %s, %s\n", st.bold, w.id, st.off, visible(branch), day(w.Time), where)
		f := Finding{Path: w.Path, Now: w.content(), Old: s.Heads[w.Path], Why: "suggested"}
		if err := showFinding(os.Stdout, t, s, f, st); err != nil {
			return err
		}
	}
	if here > 0 {
		fmt.Println("To approve what is in this folder:  ruleseal approve")
	}
	if away > 0 {
		fmt.Println("To bring one back to this folder first:  ruleseal queue take ID")
	}
	fmt.Println("To throw one away:  ruleseal queue drop ID")
	return nil
}

// take puts a suggestion back in the folder so it can be read and approved. It
// approves nothing.
func (w Waiting) take(root string, t *Tree, s *State) error {
	// The queue is not trusted, so check where it wants to write.
	if !isSafePath(root, w.Path) {
		return fmt.Errorf("%s is not a safe place to write to", visible(w.Path))
	}
	now, err := t.Content(w.Path)
	if err != nil {
		return err
	}
	known := now.Kind == kindDeleted
	for _, id := range s.Heads[w.Path] {
		known = known || s.Records[id].Kind == now.Kind && s.Records[id].SHA256 == now.Hash()
	}
	if !known && now.Hash() != w.content().Hash() {
		return fmt.Errorf("%s has other changes in this folder that nobody approved. Approve or undo those first, so they are not lost", visible(w.Path))
	}
	full := filepath.Join(root, filepath.FromSlash(w.Path))
	switch w.Kind {
	case kindFile:
		err = writeAtomic(full, w.Text, 0o644)
	default:
		if err = os.Remove(full); errors.Is(err, os.ErrNotExist) {
			err = nil
		}
		if err == nil && w.Kind == kindSymlink {
			err = os.Symlink(filepath.FromSlash(string(w.Text)), full)
		}
	}
	if err != nil {
		return err
	}
	fmt.Printf("%s now has the suggested text. Nothing is approved yet. Next:  ruleseal approve\n", visible(w.Path))
	return nil
}

// isSafePath allows only a rule path inside the repository, not through a link.
func isSafePath(root, p string) bool {
	if !filepath.IsLocal(filepath.FromSlash(p)) || strings.Contains(p, "\\") {
		return false
	}
	parts := strings.Split(p, "/")
	for i, part := range parts {
		if part == "" || part == "." || strings.EqualFold(part, ".git") || strings.EqualFold(part, storeDir) && i == 0 {
			return false
		}
		if i < len(parts)-1 {
			if fi, err := os.Lstat(filepath.Join(root, filepath.Join(parts[:i+1]...))); err == nil && !fi.IsDir() {
				return false
			}
		}
	}
	return true
}
