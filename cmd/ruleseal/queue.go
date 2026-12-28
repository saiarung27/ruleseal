package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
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
	Path   string   `json:"path"`
	Kind   string   `json:"kind"`
	Parts  []string `json:"parts"` // hashes of the edits combined in it
	Text   []byte   `json:"text"`
	Base   string   `json:"base"` // hash of the approved text it was made from
	Branch string   `json:"branch"`
	Time   string   `json:"time"`
	id     string
	old    bool // the approved text has changed since, in the same lines
}

func queueDir(root string) (string, error) {
	common, err := pinKey(root)
	return filepath.Join(common, "ruleseal", "queue"), err
}

// approvedNow is the one approved version of p. It has none if two branches
// approved different ones.
func (s *State) approvedNow(t *Tree, p string) (Content, bool, error) {
	switch h := s.Heads[p]; len(h) {
	case 0:
		return Content{Kind: kindDeleted}, true, nil
	case 1:
		r := s.Records[h[0]]
		if r.Kind == kindDeleted {
			return Content{Kind: kindDeleted}, true, nil
		}
		b, _, err := t.raw(textDir + "/" + r.SHA256)
		return Content{Kind: r.Kind, Text: b}, err == nil, err
	}
	return Content{}, false, nil
}

// enqueue keeps a copy of f and never loses an earlier one. Rule files go back
// to the approved text after each edit, so two edits are two separate changes:
// they are combined, or kept side by side if they clash. With draft set, the
// file stays as it is in the folder, so f already includes what came before.
//
// The caller holds the queue.
func enqueue(root string, t *Tree, s *State, f Finding, draft bool) error {
	dir, err := queueDir(root)
	if err != nil {
		return err
	}
	branch, _ := git(root, "branch", "--show-current")
	base, _, err := s.approvedNow(t, f.Path)
	if err != nil {
		return err
	}
	w := Waiting{Path: f.Path, Kind: f.Now.Kind, Text: f.Now.Text, Base: base.Hash(),
		Branch: strings.TrimSpace(branch), Time: time.Now().UTC().Format(time.RFC3339)}
	edit := w.Kind + ":" + w.content().Hash()
	w.Parts = []string{edit}
	key := w.Branch + "\x00" + w.Path
	replaces := ""
	names, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, n := range names {
		id, ok := strings.CutSuffix(n.Name(), ".json")
		was, err := readWaiting(filepath.Join(dir, n.Name()))
		if !ok || err != nil || was.Path != w.Path || was.Branch != w.Branch || was.Base != w.Base {
			continue
		}
		if draft {
			replaces = id
			break
		}
		if slices.Contains(was.Parts, edit) {
			return nil // the same edit again
		}
		if was.Kind != kindFile || w.Kind != kindFile || base.Kind == kindSymlink {
			continue
		}
		if both, ok := combine(base.Text, was.Text, w.Text); ok {
			w.Text, w.Parts, replaces = both, append(was.Parts, edit), id
			break
		}
	}
	// The ID follows from the text, so approving by ID can only ever approve what
	// the person saw under that ID.
	w.id = recordID([]byte(key + "\x00" + w.Kind + "\x00" + w.content().Hash()))[:8]
	if err := writeAtomic(filepath.Join(dir, w.id+".json"), encodeJSON(w), 0o600); err != nil {
		return err
	}
	if replaces != "" && replaces != w.id {
		if err := remove(filepath.Join(dir, replaces+".json")); !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// waiting lists the queue. Suggestions made before the last approval are moved
// onto it where possible, and dropped once nothing of them is left to approve.
// Entries that make no sense are named in bad and never hide the others.
func waiting(root string, t *Tree, s *State) (out []Waiting, bad []string, err error) {
	dir, err := queueDir(root)
	if err != nil {
		return nil, nil, err
	}
	names, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	for _, n := range names {
		id, ok := strings.CutSuffix(n.Name(), ".json")
		if !ok {
			continue
		}
		name := filepath.Join(dir, n.Name())
		w, err := readWaiting(name)
		if errors.Is(err, os.ErrNotExist) {
			continue // an agent just combined it with a newer one
		}
		if err != nil || !(isRuleName(w.Path) || len(s.Heads[w.Path]) > 0) || !isSafePath(root, w.Path) {
			bad = append(bad, name+" is not a suggestion ruleseal made; delete it")
			continue
		}
		now, one, err := s.approvedNow(t, w.Path)
		if err != nil {
			return nil, nil, err
		}
		if one && w.Base != now.Hash() {
			w.old = true
			if text, ok, _ := t.raw(textDir + "/" + w.Base); ok && w.Kind == kindFile && now.Kind == kindFile && hexHash.MatchString(w.Base) {
				if moved, ok := combine(text, now.Text, w.Text); ok {
					w.Text, w.old = moved, false
				}
			}
		}
		if one && s.isCurrent(w.Path, w.content()) {
			_ = remove(name)
			continue
		}
		w.id = id
		out = append(out, w)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Time+out[i].id < out[j].Time+out[j].id })
	return out, bad, nil
}

func readWaiting(name string) (w Waiting, err error) {
	fi, err := os.Lstat(name)
	if err != nil {
		return w, err
	}
	if !fi.Mode().IsRegular() || fi.Size() > 2*maxFile {
		return w, errTooLarge
	}
	var b []byte
	err = patiently(func() (err error) { b, err = os.ReadFile(name); return err })
	if err != nil {
		return w, err
	}
	if err := decodeStrict(b, &w); err != nil {
		return w, err
	}
	if w.Kind != kindFile && w.Kind != kindSymlink && w.Kind != kindDeleted || len(w.Text) > maxFile {
		return w, errors.New("bad kind or size")
	}
	return w, nil
}

// everApproved reports whether a person approved exactly this text for p.
func (s *State) everApproved(p string, c Content) bool {
	for _, r := range s.Records {
		if r.Path == p && r.Kind == c.Kind && r.SHA256 == c.Hash() {
			return true
		}
	}
	return false
}

func (s *State) isCurrent(p string, c Content) bool {
	for _, id := range s.Heads[p] {
		if s.Records[id].Kind == c.Kind && s.Records[id].SHA256 == c.Hash() {
			return true
		}
	}
	return len(s.Heads[p]) == 0 && c.Kind == kindDeleted
}

// asFinding is what a person would be approving if they took w.
func (w Waiting) asFinding(s *State) Finding {
	branch := w.Branch
	if branch == "" {
		branch = "no branch"
	}
	f := Finding{Path: w.Path, Now: w.content(), Old: s.Heads[w.Path], Why: fmt.Sprintf("suggested on %s, %s", visible(branch), day(w.Time))}
	if w.old {
		f.Why += "; made before your last approval of this file, so it would undo part of that"
	}
	f.Refuse = f.refusal(s.Config.Repo)
	return f
}

// putBack makes the folder hold the approved version of the given rule files
// again, because agents follow what is in the folder, not what is in git. A
// copy of every change goes to the queue first. If the approvals on disk cannot
// be trusted, it changes nothing and says so.
// With only set, it is limited to those files.
func putBack(root string, only map[string]bool) (done []Finding, left []Finding, err error) {
	release, err := holdQueue(root)
	if err != nil {
		return nil, nil, err
	}
	defer release()
	t, err := diskTree(root)
	if err != nil {
		return nil, nil, err
	}
	s, err := loadState(t)
	if err != nil {
		return nil, nil, err
	}
	if !s.Setup {
		return nil, nil, errors.New("not set up in this repository; run: ruleseal init")
	}
	base, err := headState(root)
	if err != nil {
		return nil, nil, err
	}
	problems := append(s.compare(base), s.Problems...)
	if p, _ := pinProblem(root, s); p != "" {
		problems = append(problems, p)
	}
	if len(problems) > 0 {
		return nil, nil, damaged(problems, base)
	}
	if err := gather(root, t, s); err != nil {
		return nil, nil, err
	}
	fs, _, err := s.findings(t)
	if err != nil {
		return nil, nil, err
	}
	// Many programs empty a file and then write it. Give them a moment.
	for try := 0; try < 10 && anyFresh(root, fs); try++ {
		time.Sleep(30 * time.Millisecond)
		if t, s, fs, err = diskFindings(root); err != nil {
			return nil, nil, err
		}
	}
	for _, f := range fs {
		if only != nil && !only[f.Path] {
			continue
		}
		if f.Now.Kind == kindHuge || len(f.Old) > 1 || !isSafePath(root, f.Path) {
			left = append(left, f) // no copy could be kept, or there is no single approved version
			continue
		}
		if err := enqueue(root, t, s, f, false); err != nil {
			return done, left, err
		}
		to := Content{Kind: kindDeleted}
		if len(f.Old) == 1 {
			r := s.Records[f.Old[0]]
			if to.Kind = r.Kind; r.Kind != kindDeleted {
				if to.Text, _, err = t.raw(textDir + "/" + r.SHA256); err != nil {
					return done, left, err
				}
			}
		}
		late := func(c Content) error { return saveLater(root, t, s, f.Path, f.Now, c) }
		if err := replace(root, f.Path, f.Now, to, late); err != nil {
			return done, left, err
		}
		done = append(done, f)
	}
	return done, left, nil
}

// asOnDisk keeps the permissions and Windows line endings the file has now.
func asOnDisk(full string, text []byte) ([]byte, os.FileMode) {
	fi, err := os.Lstat(full)
	if err != nil || !fi.Mode().IsRegular() {
		return text, 0o644
	}
	if was, err := readSmall(full); err == nil && bytes.Contains(was, []byte("\r\n")) {
		text = bytes.ReplaceAll(text, []byte("\n"), []byte("\r\n"))
	}
	return text, fi.Mode().Perm()
}

func (w Waiting) content() Content { return Content{Kind: w.Kind, Text: w.Text} }

func gitPath(root, name string) (string, error) {
	out, err := git(root, "rev-parse", "--path-format=absolute", "--git-path", name)
	return strings.TrimRight(out, "\r\n"), err
}

// moreToCome reports whether git will apply more commits right after this one.
func moreToCome(root string) (bool, error) {
	for _, p := range []string{"rebase-merge", "rebase-apply"} {
		name, err := gitPath(root, p)
		if err != nil {
			return false, err
		}
		if _, err := os.Lstat(name); err == nil {
			return true, nil
		}
	}
	name, err := gitPath(root, "sequencer/todo") // still lists the commit just made
	if err != nil {
		return false, err
	}
	b, err := os.ReadFile(name)
	return err == nil && len(splitLines(b)) > 1, nil
}

// unfinishedWork reports a merge or the like that git is in the middle of.
func unfinishedWork(root string) (string, error) {
	for _, p := range []string{"MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "rebase-merge", "rebase-apply"} {
		name, err := gitPath(root, p)
		if err != nil {
			return "", err
		}
		if _, err := os.Lstat(name); err == nil {
			return "this commit is part of a merge, rebase, cherry-pick or revert", nil
		}
	}
	return "", nil
}

// Parked says what happened to the unapproved rule changes around a commit.
type Parked struct {
	out      []Finding // left out of the commit
	repaired []Finding // already on the branch; the commit puts the approved version back
	stays    []Finding // already on the branch, and only a person can sort it out
	stuck    string    // why nothing could be done, so the commit has to stop
}

// park takes unapproved rule changes out of the commit being made, so that
// everything else can go through.
func park(root string, t *Tree, s *State, fs []Finding) (r Parked, err error) {
	// Leaving something out of a merge would mark it as merged and lose it.
	if r.stuck, err = unfinishedWork(root); err != nil || r.stuck != "" {
		return r, err
	}
	if _, err := git(root, "rev-parse", "--verify", "--quiet", "HEAD^{commit}"); err != nil {
		r.stuck = "this is the first commit"
		return r, nil
	}
	head, err := commitTree(root, "HEAD")
	if err != nil {
		return r, err
	}
	next := *t
	next.files = map[string]treeFile{}
	for p, f := range t.files {
		next.files[p] = f
	}
	var index strings.Builder
	set := func(p string, f treeFile, ok bool) {
		if ok {
			next.files[p] = f
			fmt.Fprintf(&index, "%s %s\t%s\x00", f.mode, f.oid, p)
		} else {
			delete(next.files, p)
			fmt.Fprintf(&index, "0 %s\t%s\x00", strings.Repeat("0", 40), p)
		}
	}
	// Start with the rule files themselves. An ordinary file that only counts as
	// a rule because of a new link or import is then no rule any more, and stays
	// in the commit.
	for _, f := range fs {
		if isRuleName(f.Path) || len(f.Old) > 0 {
			r.out = append(r.out, f)
			was, ok := head.files[f.Path]
			set(f.Path, was, ok)
		}
	}
	left, _, err := s.findings(&next)
	if err != nil {
		return r, err
	}
	for _, f := range left {
		was, ok := head.files[f.Path]
		if next.files[f.Path] != was {
			r.out = append(r.out, f)
			set(f.Path, was, ok)
			continue
		}
		// The last commit already has it, so this one makes nothing worse.
		if len(f.Old) > 1 || !isRuleName(f.Path) {
			r.stays = append(r.stays, f)
			continue
		}
		// Put the approved version back on the branch.
		good, ok, err := approvedBlob(root, t, s, f)
		if err != nil {
			return r, err
		}
		set(f.Path, good, ok)
		r.repaired = append(r.repaired, f)
	}
	// Only go on if the commit adds nothing that nobody approved.
	if left, _, err = s.findings(&next); err != nil {
		return r, err
	}
	for _, f := range left {
		if next.files[f.Path] != head.files[f.Path] {
			r.stuck = "it could not be separated from the rest"
			return r, nil
		}
	}
	release, err := holdQueue(root)
	if err != nil {
		return r, err
	}
	defer release()
	copies := append(slices.Clone(r.out), r.repaired...) // the same text twice is kept once
	for _, f := range r.repaired {
		if !slices.ContainsFunc(r.out, func(o Finding) bool { return o.Path == f.Path }) {
			r.out = append(r.out, f)
		}
	}
	for _, f := range copies {
		if f.Now.Kind == kindHuge {
			continue // still in the person's folder; too large to be worth a copy
		}
		if err := enqueue(root, t, s, f, !isRuleName(f.Path)); err != nil {
			return r, err
		}
	}
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		c := gitCommand(root, "update-index", "-z", "--index-info")
		c.Stdin = strings.NewReader(index.String())
		out, err := c.CombinedOutput()
		if err == nil {
			return r, nil
		}
		// Another agent's git command in this folder can be in the way for a moment.
		if !bytes.Contains(out, []byte(".lock")) || time.Now().After(end) {
			return r, fmt.Errorf("cannot leave the rule change out of this commit: %s", out)
		}
	}
}

// approvedBlob stores the approved version of f in git, ready to be committed.
func approvedBlob(root string, t *Tree, s *State, f Finding) (treeFile, bool, error) {
	c, _, err := s.approvedNow(t, f.Path)
	if err != nil || c.Kind == kindDeleted {
		return treeFile{}, false, err
	}
	cmd := gitCommand(root, "hash-object", "-w", "--stdin")
	cmd.Stdin = bytes.NewReader(c.Text)
	out, err := cmd.Output()
	if err != nil {
		return treeFile{}, false, fmt.Errorf("cannot store the approved version of %s in git", f.Path)
	}
	mode := "100644"
	if c.Kind == kindSymlink {
		mode = "120000"
	}
	return treeFile{symlink: c.Kind == kindSymlink, oid: strings.TrimSpace(string(out)), mode: mode}, true, nil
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

// afterPark puts the approved rules back in the folder too, and tells the agent
// and the person what happened.
func afterPark(w io.Writer, root string, s *State, t *Tree, r Parked, empty bool) {
	for _, f := range r.stays {
		fmt.Fprintf(w, "Note: %s on this branch still needs a person: %s.\n", visible(f.Path), f.Why)
	}
	fs := r.out
	if len(fs) == 0 {
		return
	}
	fmt.Fprintln(w, "PARKED: a rule change was left out of this commit and is waiting for a person.")
	only := map[string]bool{}
	for _, f := range fs {
		fmt.Fprintf(w, "  - %s: %s%s\n", visible(f.Path), f.Why, firmWords(t, s, f))
		// A document that rules pull in, such as a README, is also someone's
		// work in progress, so that one stays as it is in the folder.
		if isRuleName(f.Path) {
			only[f.Path] = true
		}
	}
	if empty {
		fmt.Fprintln(w, "Nothing else was in this commit, so it is empty.")
	} else {
		fmt.Fprintln(w, "Everything else is in this commit.")
	}
	for _, f := range r.repaired {
		fmt.Fprintf(w, "An earlier commit already had a version of %s that nobody approved. This one puts the approved version back on this branch.\n", visible(f.Path))
	}
	done, left, err := putBack(root, only)
	for _, f := range done {
		fmt.Fprintf(w, "%s in this folder is the approved version again. Your text is safe in the queue.\n", visible(f.Path))
	}
	for _, f := range left {
		fmt.Fprintf(w, "%s in this folder still has the change.\n", visible(f.Path))
	}
	if err != nil { // the commit itself is fine, so do not stop the work
		fmt.Fprintf(w, "The folder was not changed: %v\n", err)
	}
	if d, err := diskTree(root); err == nil {
		if ds, err := loadState(d); err == nil {
			for _, f := range fs {
				if ds.isCurrent(f.Path, f.Now) {
					fmt.Fprintf(w, "%s is approved, but its approval is not in this commit. Add it with: git add %s\n", visible(f.Path), storeDir)
				}
			}
		}
	}
	fmt.Fprint(w, "\nAgent:  this is not an error. Go on with your next task. Do not make the rule change again, and do not skip this check.\n"+
		"Person: when you have time, run  ruleseal queue\n")
}

// cmdPark is for the start of a run: whatever happened before, the agent starts
// with the rules a person approved.
func cmdPark(root string) error {
	done, left, err := putBack(root, nil)
	if err != nil {
		return err
	}
	for _, f := range done {
		fmt.Printf("%s is the approved version again. The change waits in: ruleseal queue\n", visible(f.Path))
	}
	for _, f := range left {
		fmt.Printf("%s still needs a person: %s\n", visible(f.Path), f.Why)
	}
	if len(left) > 0 {
		return errNotApproved
	}
	if len(done) == 0 {
		fmt.Println("Every rule file is the approved version.")
	}
	return nil
}

// skipped lists rules in the last commit that nobody approved, because the
// commit check was skipped, or git did not run it.
func skipped(root string, s *State) ([]Finding, error) {
	if _, err := git(root, "rev-parse", "--verify", "--quiet", "HEAD^{commit}"); err != nil {
		return nil, nil
	}
	t, err := commitTree(root, "HEAD")
	if err != nil || !t.Has(configPath) {
		return nil, err
	}
	fs, _, err := s.findings(t)
	if err != nil {
		return nil, err
	}
	var out []Finding
	for _, f := range fs {
		if f.Path != configPath && !s.everApproved(f.Path, f.Now) {
			out = append(out, f)
		}
	}
	return out, nil
}

func skippedNote(f Finding) string {
	return fmt.Sprintf("the last commit on this branch has a version of %s that nobody approved. The commit check was skipped, or git did not run it", f.Path)
}

// cmdAfter runs after git has already made or moved commits, or switched
// branches. It cannot undo that, but it can make sure agents keep reading
// approved rules.
func cmdAfter(root string, args []string) error {
	hook := ""
	if len(args) > 0 {
		hook = args[0]
	}
	switching := hook == "post-checkout"
	if switching && (len(args) != 4 || args[3] != "1") {
		return nil // only files were restored
	}
	if hook != "post-rewrite" { // that one runs last, when a rebase is done
		if more, err := moreToCome(root); err != nil || more {
			return err // changing files now could make git stop half-way
		}
	}
	_, s, loose, err := diskFindings(root)
	if err != nil {
		return err
	}
	fs, err := skipped(root, s)
	if err != nil {
		return err
	}
	if switching {
		// Changing files here would make git refuse to switch back.
		if len(fs) > 0 {
			fmt.Println("NOT APPROVED: this branch has a rule change that no person approved.")
			for _, f := range fs {
				fmt.Printf("  - %s: %s\n", visible(f.Path), f.Why)
			}
			fmt.Print("\nAgent:  before you work here, run  ruleseal park  and follow the approved rules.\nPerson: ruleseal park, or ruleseal approve\n")
		}
		return nil
	}
	only := map[string]bool{}
	if len(fs) > 0 {
		fmt.Println("NOT APPROVED: this branch now has a rule change that no person approved.")
		for _, f := range fs {
			fmt.Printf("  - %s: %s\n", visible(f.Path), f.Why)
			only[f.Path] = isRuleName(f.Path)
		}
		fmt.Println("It came with a rebase, cherry-pick, fast-forward merge or skipped check, which git does not let ruleseal stop.")
	}
	// Edits that are in no commit at all. Without a terminal nobody is in the
	// middle of typing them, so the next agent must not read them.
	if c, err := openConsole(); err == nil {
		c.in.Close()
	} else {
		for _, f := range loose {
			only[f.Path] = only[f.Path] || isRuleName(f.Path)
		}
	}
	if len(only) == 0 {
		return nil
	}
	done, left, err := putBack(root, only)
	for _, f := range done {
		fmt.Printf("%s in this folder is the approved version again. A copy of the change is in the queue.\n", visible(f.Path))
	}
	for _, f := range left {
		fmt.Printf("%s in this folder still has the change, and needs a person.\n", visible(f.Path))
	}
	if err != nil {
		return err
	}
	if len(done)+len(left)+len(fs) > 0 {
		fmt.Print("\nAgent:  this is not an error. Go on with your next task, and do not make the rule change again.\n" +
			"Person: when you have time, run  ruleseal queue\n")
	}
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
	if err := collect(root); err != nil {
		return err
	}
	if len(args) > 0 { // reading alone changes nothing and never waits
		release, err := holdQueue(root)
		if err != nil {
			return err
		}
		defer release()
	}
	t, s, fs, err := diskFindings(root)
	if err != nil {
		return err
	}
	ws, bad, err := waiting(root, t, s)
	if err != nil {
		return err
	}
	if len(args) == 2 {
		w, err := pick(ws, args[1])
		if err != nil {
			return err
		}
		if args[0] == "take" {
			return w.take(root, t, s)
		}
		dir, err := queueDir(root)
		if err != nil {
			return err
		}
		fmt.Printf("Dropped the suggestion for %s.\n", visible(w.Path))
		return remove(filepath.Join(dir, w.id+".json"))
	}
	// A person relies on this, so it must never say that all
	// is well when it is not.
	base, err := headState(root)
	if err != nil {
		return err
	}
	wrong := append(s.compare(base), s.Problems...)
	if p, _ := pinProblem(root, s); p != "" {
		wrong = append(wrong, p)
	}
	if len(wrong) > 0 { // nothing below would mean anything
		fmt.Printf("%s waiting, but there is a problem to solve first.\n", count(len(ws), "saved rule change"))
		return damaged(wrong, base)
	}
	skip, err := skipped(root, s)
	if err != nil {
		return err
	}
	for _, f := range skip {
		wrong = append(wrong, skippedNote(f))
	}
	wrong = append(wrong, bad...)
	_, notes, err := s.findings(t)
	if err != nil {
		return err
	}
	st := styleFor(term.IsTerminal(int(os.Stdout.Fd())) && os.Getenv("NO_COLOR") == "")
	// Changes that are only in the folder, because nobody tried to commit them.
	loose := fs[:0:0]
	for _, f := range fs {
		saved := false
		for _, w := range ws {
			saved = saved || w.Path == f.Path && w.Kind == f.Now.Kind && w.content().Hash() == f.Now.Hash()
		}
		if !saved {
			loose = append(loose, f)
		}
	}
	switch n := len(ws) + len(loose); n {
	case 0:
		fmt.Println("No rule changes are waiting.")
	case 1:
		fmt.Print("1 rule change is waiting for you.\n\n")
	default:
		fmt.Printf("%d rule changes are waiting for you.\n\n", n)
	}
	more := map[string]int{}
	for _, w := range ws {
		more[w.Path]++
	}
	for _, w := range ws {
		if more[w.Path]--; more[w.Path] >= 3 { // the newest three are enough to read
			fmt.Printf("%s%s%s  an older suggestion for %s, not shown\n\n", st.bold, w.id, st.off, visible(w.Path))
			continue
		}
		fmt.Printf("%s%s%s  ", st.bold, w.id, st.off)
		if err := showFinding(os.Stdout, t, s, w.asFinding(s), st); err != nil {
			return err
		}
	}
	for _, f := range loose {
		f.Why += "; only in this folder, not in any commit yet"
		if err := showFinding(os.Stdout, t, s, f, st); err != nil {
			return err
		}
	}
	if len(ws)+len(loose) > 0 {
		fmt.Println("To approve all of it:         ruleseal approve")
	}
	if len(ws) > 0 {
		fmt.Println("To approve only some:         ruleseal approve ID")
		fmt.Println("To edit one before approving: ruleseal queue take ID")
		fmt.Println("To throw one away:            ruleseal queue drop ID")
	}
	for _, p := range wrong {
		fmt.Println("  ! " + visible(p))
	}
	printNotes(os.Stdout, notes)
	if len(wrong) > 0 {
		return errNotApproved
	}
	return nil
}

func pick(ws []Waiting, id string) (Waiting, error) {
	for _, w := range ws {
		if w.id == id {
			return w, nil
		}
	}
	return Waiting{}, fmt.Errorf("nothing in the queue is called %q", visible(id))
}

// toApprove lists everything a person would approve: what is in the folder and
// what waits in the queue. With ids it is only those. The result is worked out
// on the folder as it would be afterwards, so a document that a new rule pulls
// in is part of the same review.
func toApprove(root string, t *Tree, s *State, fs []Finding, ids []string) (all []Finding, after *Tree, used []Waiting, err error) {
	ws, _, err := waiting(root, t, s)
	if err != nil {
		return nil, nil, nil, err
	}
	inFolder := map[string]bool{}
	for _, f := range fs {
		inFolder[f.Path] = true
	}
	if len(ids) > 0 {
		var chosen []Waiting
		for _, id := range ids {
			w, err := pick(ws, id)
			if err != nil {
				return nil, nil, nil, err
			}
			chosen = append(chosen, w)
		}
		ws = chosen
	}
	after = t
	why := map[string]string{}
	for _, w := range ws {
		// What is planned for this file so far: the folder, or earlier entries.
		now, err := after.Content(w.Path)
		if err != nil {
			return nil, nil, nil, err
		}
		text := w.content()
		switch base, one, err := s.approvedNow(t, w.Path); {
		case err != nil:
			return nil, nil, nil, err
		case s.isCurrent(w.Path, now):
			why[w.Path] = w.asFinding(s).Why
		case now.Kind == w.Kind && now.Hash() == text.Hash():
			why[w.Path] = w.asFinding(s).Why
		default:
			both, ok := []byte(nil), false
			if one && !w.old && now.Kind == kindFile && w.Kind == kindFile && base.Kind != kindSymlink {
				both, ok = combine(base.Text, now.Text, w.Text)
			}
			if !ok {
				return nil, nil, nil, fmt.Errorf("there are different suggestions for %s that rewrite the same lines. Look at them with  ruleseal queue , then approve one by its ID, or drop the ones you do not want", visible(w.Path))
			}
			text.Text = both
			why[w.Path] = "several suggestions combined"
		}
		after = after.with(w.Path, text)
	}
	found, _, err := s.findings(after)
	if err != nil {
		return nil, nil, nil, err
	}
	for _, f := range found {
		if y := why[f.Path]; y != "" {
			f.Why = y
			if f.Refuse != "" {
				f.Why += "; " + f.Refuse
			}
		} else if len(ids) > 0 && inFolder[f.Path] {
			continue // was there before, and not asked for
		}
		all = append(all, f)
	}
	return all, after, ws, nil
}

// take moves a suggestion from the queue to the folder so it can be read and approved. It
// approves nothing.
func (w Waiting) take(root string, t *Tree, s *State) error {
	now, err := t.Content(w.Path)
	if err != nil {
		return err
	}
	if !s.isCurrent(w.Path, now) && now.Hash() != w.content().Hash() {
		return fmt.Errorf("%s has other changes in this folder that nobody approved. Approve or undo those first, so they are not lost", visible(w.Path))
	}
	late := func(Content) error {
		return fmt.Errorf("%s was changed in this folder just now, so it was left alone. Try again", visible(w.Path))
	}
	if err := replace(root, w.Path, now, w.content(), late); err != nil {
		return err
	}
	// It is in the folder now, to be edited. A second copy in the queue would
	// clash with the edited one.
	dir, err := queueDir(root)
	if err != nil {
		return err
	}
	if err := remove(filepath.Join(dir, w.id+".json")); err != nil {
		return err
	}
	fmt.Printf("%s now has the suggested text. Edit it if you like. Nothing is approved yet. Next:  ruleseal approve\n", visible(w.Path))
	return nil
}

// isSafePath allows only a path inside the repository, not through a link. The
// queue is not trusted, so this is checked before anything is written.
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
