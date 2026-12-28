// ruleseal: agents can suggest changes to their rules, only you can approve them.
package main

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime/debug"
	"sort"
	"strings"

	"golang.org/x/crypto/ssh"
	"golang.org/x/term"
)

var version = "0.1.0-dev" // set by release.sh

const usage = `ruleseal: agents can suggest changes to their rules, only you can approve them.

  ruleseal demo                 see it work in a throwaway folder (no setup needed)
  ruleseal history              who changed your rules so far (no setup needed)

  ruleseal init                 protect the rule files in this repository
  ruleseal check                is every rule file the version you approved?
  ruleseal diff                 show what changed since you approved it
  ruleseal approve [ID] [-m reason]   read the changes, then sign them with your passphrase
  ruleseal queue                rule changes left out of commits, waiting for you
  ruleseal park                 put the approved rules back, keep changes in the queue
  ruleseal log                  every approval, with its reason and what it replaced
  ruleseal key                  make your key, or show the line to send to an approver
  ruleseal add-approver NAME KEY   let someone else approve too (or a backup for you)
  ruleseal uninstall            remove the git hooks and restore yours

  ruleseal check --staged                 check what is about to be committed
      --park                              leave unapproved rule changes out of it
  ruleseal check --base main [--head X]   check a pull request against its base
      --trust SHA256:...                  the fingerprint of the person who set it up
`

var errNotApproved = errors.New("not approved")

func main() {
	err := run(os.Args[1:])
	switch {
	case err == nil:
	case errors.Is(err, errNotApproved):
		os.Exit(1)
	default:
		fmt.Fprintln(os.Stderr, "ruleseal: "+err.Error())
		os.Exit(2)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		fmt.Print(usage)
		return nil
	}
	if args[0] == "--version" || args[0] == "version" {
		fmt.Println("ruleseal " + buildVersion())
		return nil
	}
	if args[0] == "key" && len(args) == 1 { // works anywhere, no repository needed
		return cmdKey()
	}
	if args[0] == "add-approver" {
		if len(args) < 3 {
			return errors.New("usage: ruleseal add-approver NAME 'ssh-ed25519 AAAA...'\nThey get that line by running: ruleseal key")
		}
		root, err := repoRoot()
		if err != nil {
			return err
		}
		return cmdAddApprover(root, args[1], strings.Join(args[2:], " "))
	}
	if args[0] == "demo" && len(args) == 1 {
		return cmdDemo()
	}
	if args[0] == "history" {
		if len(args) > 2 || len(args) == 2 && args[1] != "--all" {
			return errors.New("usage: ruleseal history [--all]")
		}
		root, err := repoRoot()
		if err != nil {
			return err
		}
		return cmdHistory(os.Stdout, root, len(args) == 2)
	}
	if args[0] == "queue" {
		if len(args) != 1 && (len(args) != 3 || args[1] != "take" && args[1] != "drop") {
			return errors.New("usage: ruleseal queue, ruleseal queue take ID, or ruleseal queue drop ID")
		}
		root, err := repoRoot()
		if err != nil {
			return err
		}
		return cmdQueue(root, args[1:])
	}
	if args[0] == "after" { // for the hooks that run after git is done
		root, err := repoRoot()
		if err != nil {
			return err
		}
		return cmdAfter(root, args[1:])
	}
	opts := map[string]string{}
	var ids []string
	allowed := map[string][]string{"check": {"--staged", "--park", "--base", "--head", "--trust"}, "approve": {"-m"}}[args[0]]
	for i := 1; i < len(args); i++ {
		ok := false
		for _, a := range allowed {
			ok = ok || a == args[i]
		}
		if args[0] == "approve" && !strings.HasPrefix(args[i], "-") {
			ids = append(ids, args[i])
			continue
		}
		if !ok {
			return fmt.Errorf("unknown option %q\n\n%s", args[i], usage)
		}
		if args[i] == "--staged" || args[i] == "--park" {
			opts[args[i]] = "yes"
			continue
		}
		if i+1 >= len(args) || args[i+1] == "" {
			return fmt.Errorf("%s needs a value", args[i])
		}
		opts[args[i]] = args[i+1]
		i++
	}
	if opts["--park"] != "" && opts["--staged"] == "" {
		return errors.New("--park only works together with --staged")
	}
	switch args[0] {
	case "help", "-h", "--help":
		fmt.Print(usage)
		return nil
	case "init", "check", "diff", "approve", "park", "log", "uninstall":
	default:
		return fmt.Errorf("unknown command %q\n\n%s", args[0], usage)
	}
	root, err := repoRoot()
	if err != nil {
		return err
	}
	switch args[0] {
	case "init":
		return cmdInit(root)
	case "check":
		return cmdCheck(root, opts)
	case "diff":
		return cmdDiff(root)
	case "approve":
		return cmdApprove(root, opts["-m"], ids)
	case "park":
		return cmdPark(root)
	case "log":
		return cmdLog(root)
	}
	return uninstallHooks(root)
}

func buildVersion() string {
	v := version
	if bi, ok := debug.ReadBuildInfo(); ok {
		for _, s := range bi.Settings {
			if s.Key == "vcs.revision" && len(s.Value) >= 12 {
				v += " (" + s.Value[:12] + ")"
			}
			if s.Key == "vcs.modified" && s.Value == "true" {
				v += " with local changes"
			}
		}
		v += ", " + bi.GoVersion
	}
	return v
}

// ---- commands ----

func headState(root string) (*State, error) {
	if _, err := git(root, "rev-parse", "--verify", "--quiet", "HEAD^{commit}"); err != nil {
		return &State{}, nil // no commits yet
	}
	t, err := commitTree(root, "HEAD")
	if err != nil {
		return nil, err
	}
	return loadState(t)
}

func cmdCheck(root string, opts map[string]string) error {
	var t *Tree
	var base *State
	var err error
	switch {
	case opts["--base"] != "":
		head := opts["--head"]
		if head == "" {
			head = "HEAD"
		}
		if t, err = mergedTree(root, opts["--base"], head); err != nil {
			return err
		}
		var bt *Tree
		if bt, err = commitTree(root, opts["--base"]); err != nil {
			return err
		}
		base, err = loadState(bt)
	case opts["--staged"] != "":
		if t, err = stagedTree(root); err == nil {
			base, err = headState(root)
		}
	default:
		if t, err = diskTree(root); err == nil {
			base, err = headState(root)
		}
	}
	if err != nil {
		return err
	}
	s, err := loadState(t)
	if err != nil {
		return err
	}
	problems := s.compare(base)
	pin, pinned := "", true
	if opts["--base"] == "" {
		pin, pinned = pinProblem(root, s)
	}
	if !s.Setup && !base.Setup && opts["--base"] != "" && len(problems)+len(s.Problems) == 0 {
		// The pull request check can be added before anyone runs init. Until
		// then there is nothing to protect, and no reason to stop anybody.
		fmt.Println("Nothing to check: ruleseal is not set up here yet, so no rules are protected. To start, run: ruleseal init")
		return nil
	}
	if !s.Setup && !base.Setup && pin == "" {
		return errors.New("not set up in this repository; run: ruleseal init")
	}
	if pin != "" {
		problems = append(problems, pin)
	}
	if opts["--base"] == "" && s.unfinished(root, base) {
		return errors.New(startAgain)
	}
	problems = append(problems, s.Problems...)
	if t.disk {
		if p := ignoredStorePath(root); p != "" {
			problems = append(problems, "git is ignoring "+p+", so approvals will not reach a pull request")
		}
	}
	problems = append(problems, s.trustProblems(base, opts)...)
	var fs []Finding
	var notes []string
	if s.Setup {
		if fs, notes, err = s.findings(t); err != nil {
			return err
		}
	}
	if !pinned && pin == "" {
		notes = append(notes, "you have not confirmed this clone's approvers yet; run ruleseal init once")
	}
	if t.disk && s.Setup && len(problems) == 0 {
		skip, err := skipped(root, s)
		if err != nil {
			return err
		}
		for _, f := range skip {
			notes = append(notes, skippedNote(f))
		}
	}
	if opts["--staged"] != "" {
		notes = nil // shown by check, init and approve, not on every commit
	}
	if len(problems) == 0 && len(fs) == 0 {
		if opts["--park"] != "" {
			return nil // nothing to say on an ordinary commit
		}
		fmt.Printf("OK: every protected rule file is the version a person approved (%s).\n", count(len(s.known())-1, "file"))
		printNotes(os.Stdout, notes)
		return nil
	}
	stuck := ""
	if opts["--park"] != "" && len(problems) == 0 {
		r, err := park(root, t, s, fs)
		if err != nil {
			return err
		}
		if stuck = r.stuck; stuck == "" {
			empty, err := nothingLeft(root)
			if err != nil {
				return err
			}
			afterPark(os.Stdout, root, s, t, r, empty)
			return nil // even if nothing is left: a failing command could end an agent's run
		}
	}
	fmt.Println("BLOCKED: rule files changed without a person's approval.")
	for _, p := range problems {
		fmt.Println("  ! " + visible(p))
	}
	for _, f := range fs {
		fmt.Printf("  - %s: %s\n", visible(f.Path), f.Why)
	}
	printNotes(os.Stdout, notes)
	if stuck != "" {
		fmt.Printf("\nThe change could not be left out, because %s.\nIf it is a merge you can leave for later:  git merge --abort\n", stuck)
	}
	if opts["--staged"] != "" && opts["--park"] == "" {
		fmt.Println("\nTo go on without this merge:  git merge --abort")
	}
	fmt.Print("\nPerson: run  ruleseal diff  and then  ruleseal approve\n" +
		"Agent:  you cannot approve this. Leave the rule files as they were, or ask the person to review your suggestion.\n")
	return errNotApproved
}

func printNotes(w io.Writer, notes []string) {
	for _, n := range notes {
		fmt.Fprintln(w, "  Note: "+visible(n)+".")
	}
}

// trustProblems decides who may set up protection. A signature only proves that
// some key approved the rules, so the first setup needs a person to say whose
// key that should be.
func (s *State) trustProblems(base *State, opts map[string]string) []string {
	first := s.Records[s.Genesis]
	if opts["--base"] == "" || first == nil {
		return nil
	}
	key, err := parseKeyLine(first.signer)
	if err != nil {
		return []string{err.Error()}
	}
	got := ssh.FingerprintSHA256(key)
	switch want := opts["--trust"]; {
	case want != "" && want != got:
		return []string{"this was set up with the key " + got + ", not the one you trust"}
	case want == "" && !base.Setup:
		return []string{"this sets up ruleseal for the first time with the key " + got +
			". If that is your fingerprint (ruleseal key shows it), run this check again with --trust " + got}
	}
	return nil
}

func diskFindings(root string) (*Tree, *State, []Finding, error) {
	t, err := diskTree(root)
	if err != nil {
		return nil, nil, nil, err
	}
	s, err := loadState(t)
	if err != nil {
		return nil, nil, nil, err
	}
	if !s.Setup {
		return nil, nil, nil, errors.New("not set up in this repository; run: ruleseal init")
	}
	fs, _, err := s.findings(t)
	return t, s, fs, err
}

func cmdDiff(root string) error {
	t, s, fs, err := diskFindings(root)
	if err != nil {
		return err
	}
	if len(fs) == 0 {
		fmt.Println("No changes in this folder since you last approved.")
		if ws, _, err := waiting(root, t, s); err == nil && len(ws) > 0 {
			fmt.Printf("%s in the queue. To see: ruleseal queue\n", count(len(ws), "change"))
		}
		return nil
	}
	st := styleFor(term.IsTerminal(int(os.Stdout.Fd())) && os.Getenv("NO_COLOR") == "")
	for _, f := range fs {
		if err := showFinding(os.Stdout, t, s, f, st); err != nil {
			return err
		}
	}
	return nil
}

func cmdApprove(root, reason string, ids []string) error {
	if err := collect(root); err != nil {
		return err
	}
	t, s, fs, err := diskFindings(root)
	if err != nil {
		return err
	}
	// Held only while reading. A person may take an hour to answer, and agents
	// must not wait for that.
	release, err := holdQueue(root)
	if err != nil {
		return err
	}
	all, after, used, err := toApprove(root, t, s, fs, ids)
	release()
	if err != nil {
		return err
	}
	if err := signChanges(root, after, s, all, reason, ""); err != nil {
		return err
	}
	if release, err = holdQueue(root); err != nil {
		return err
	}
	defer release()
	dir, err := queueDir(root)
	if err != nil {
		return err
	}
	for _, w := range used {
		_ = remove(filepath.Join(dir, w.id+".json"))
	}
	return nil
}

// signChanges shows fs to the person and signs exactly that, or changes nothing.
func signChanges(root string, t *Tree, s *State, fs []Finding, reason, note string) error {
	base, err := headState(root)
	if err != nil {
		return err
	}
	if s.unfinished(root, base) {
		return errors.New(startAgain)
	}
	problems := append(s.compare(base), s.Problems...)
	if p, _ := pinProblem(root, s); p != "" {
		problems = append(problems, p)
	}
	if len(problems) > 0 {
		return damaged(problems, base)
	}
	if len(fs) == 0 {
		fmt.Println("Nothing to approve.")
		return nil
	}
	if err := refused(fs); err != nil {
		return err
	}
	if err := storeWritable(root); err != nil {
		return err
	}
	_, notes, err := s.findings(t)
	if err != nil {
		return err
	}
	key, err := loadPublicKey()
	if err != nil {
		return errors.New("you have no approval key on this computer; make one with: ruleseal key")
	}
	if !s.Config.allows(keyLine(key)) {
		return errors.New("your key is not an approver in this repository; send the line from \"ruleseal key\" to someone who is")
	}
	c, err := openConsole()
	if err != nil {
		return err
	}
	// Show the change on the terminal itself. Printing it to stdout would let
	// an agent hide it and leave only the passphrase prompt on screen.
	st := styleFor(term.IsTerminal(int(c.out.Fd())) && os.Getenv("NO_COLOR") == "")
	for _, f := range fs {
		if err := showFinding(c.out, t, s, f, st); err != nil {
			return err
		}
	}
	printNotes(c.out, notes)
	if note != "" {
		fmt.Fprintln(c.out, note)
	}
	if reason != "" {
		fmt.Fprintf(c.out, "Reason: %s\n", visible(reason))
	} else if reason, err = c.line("Why is this change right? "); err != nil {
		return err
	}
	if strings.TrimSpace(reason) == "" {
		return errors.New("a reason is required, so later readers know why")
	}
	pass, err := c.secret("Passphrase to approve (or Ctrl+C to refuse): ")
	if err != nil {
		return err
	}
	signer, err := unlockKey(pass)
	if err != nil {
		return err
	}
	// Nobody may put the old rules back between signing and changing the folder.
	release, err := holdQueue(root)
	if err != nil {
		return err
	}
	defer release()
	// Sign the text that was shown, held in memory, not whatever is on disk now.
	if _, err := approveAll(root, s.Config, fs, reason, signer); err != nil {
		return err
	}
	folder, err := diskTree(root)
	if err != nil {
		return err
	}
	for _, f := range fs {
		// The folder has the approved text already, unless it came from the
		// queue or an agent put the old rules back while the person was reading.
		now, err := folder.Content(f.Path)
		if err != nil {
			return err
		}
		if same(now, f.Now) || t.files[f.Path].mem == nil && f.Now.Kind != kindDeleted && !s.isCurrent(f.Path, now) {
			continue
		}
		keep := func(c Content) error {
			if s.isCurrent(f.Path, c) {
				return nil
			}
			return enqueue(root, folder, s, Finding{Path: f.Path, Now: c, Old: s.Heads[f.Path]}, false)
		}
		if err := replace(root, f.Path, f.Now, f.Now, keep); err != nil {
			return err
		}
	}
	fmt.Fprintf(c.out, "Approved %s.\nNow commit it:\n  git add %s\n", count(len(fs), "file"), quoteList(fs))
	return nil
}

func damaged(problems []string, base *State) error {
	out := "the approval history is damaged, so nothing can be approved yet:"
	for _, p := range problems {
		out += "\n  ! " + visible(p)
	}
	if len(base.Problems) > 0 { // then the last commit cannot help
		return errors.New(out + "\nThe last commit already has this problem. Find the commit that brought it in and undo it:\n  git log --oneline -- " + storeDir)
	}
	return errors.New(out + "\nRestore it from git first: git checkout HEAD -- " + storeDir)
}

func approveAll(root string, cfg Config, fs []Finding, reason string, signer ssh.Signer) ([]string, error) {
	var ids []string
	for _, f := range fs {
		raw := encodeJSON(newApproval(cfg, f, reason, signer.PublicKey()))
		sig, err := signMessage(signer, raw)
		if err != nil {
			return nil, err
		}
		id := recordID(raw)
		if f.Now.Kind != kindDeleted {
			if err := writeAtomic(filepath.Join(root, filepath.FromSlash(textDir), f.Now.Hash()), f.Now.Text, 0o644); err != nil {
				return nil, err
			}
		}
		// Signature first: a crash in between leaves a stray .sig, which is ignored.
		name := filepath.Join(root, filepath.FromSlash(approvalsDir), id[:16])
		if err := writeAtomic(name+".sig", sig, 0o644); err != nil {
			return nil, err
		}
		if err := writeAtomic(name+".json", raw, 0o644); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, nil
}

func quoteList(fs []Finding) string {
	out := []string{storeDir}
	for _, f := range fs {
		if f.Path != configPath {
			out = append(out, "'"+strings.ReplaceAll(visible(f.Path), "'", `'\''`)+"'")
		}
	}
	return strings.Join(out, " ")
}

func count(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return fmt.Sprintf("%d %ss", n, what)
}

func cmdInit(root string) error {
	t, err := diskTree(root)
	if err != nil {
		return err
	}
	s, err := loadState(t)
	if err != nil {
		return err
	}
	base, err := headState(root)
	if err != nil {
		return err
	}
	// Anything that could stop the setup is checked before the first question,
	// so a refused setup changes nothing.
	if err := hooksReady(root); err != nil {
		return err
	}
	if s.unfinished(root, base) {
		return errors.New(startAgain)
	}
	c, err := openConsole()
	if err != nil {
		return err
	}
	if s.Setup { // a clone of a protected repository: join it, never redo it
		if len(s.Problems) > 0 {
			return damaged(s.Problems, base)
		}
		if p, _ := pinProblem(root, s); p != "" {
			return errors.New(p)
		}
		fmt.Fprintln(c.out, "This repository is already protected. Its approvers are:")
		for _, a := range s.Config.Approvers {
			k, _ := parseKeyLine(a.Key)
			fmt.Fprintf(c.out, "  %s  %s\n", visible(a.Name), ssh.FingerprintSHA256(k))
		}
		if err := setPin(root, s.Genesis); err != nil {
			return err
		}
		if key, err := loadPublicKey(); err != nil || !s.Config.allows(keyLine(key)) {
			fmt.Fprintln(c.out, "You are not one of them. To approve changes here, run  ruleseal key  and send them the line it shows.")
		}
		return installHooks(root, c.out)
	}
	if err := storeWritable(root); err != nil {
		return err
	}
	paths, notes, err := rulePaths(t, nil)
	if err != nil {
		return err
	}
	fmt.Fprintf(c.out, "Rule files found: %d\n", len(paths))
	var fs []Finding
	for _, p := range paths {
		now, err := t.Content(p)
		if err != nil {
			return err
		}
		fmt.Fprintf(c.out, "  %s  (%s)\n", visible(p), count(len(splitLines(now.Text)), "line"))
		f := Finding{Path: p, Now: now}
		f.Refuse = f.refusal("")
		fs = append(fs, f)
	}
	if err := refused(fs); err != nil {
		return err
	}
	printNotes(c.out, notes)
	fmt.Fprintln(c.out, "Their current text becomes your approved starting point.")
	fmt.Fprintln(c.out)

	var pass []byte
	if _, err := loadPublicKey(); err != nil {
		if pass, err = newKey(c); err != nil {
			return err
		}
	} else if pass, err = c.secret("Your ruleseal passphrase: "); err != nil {
		return err
	}
	signer, err := unlockKey(pass)
	if err != nil {
		return err
	}
	name, _ := git(root, "config", "user.name")
	if name = strings.TrimSpace(name); name == "" {
		name = "approver"
	}
	id := make([]byte, 16)
	if _, err := rand.Read(id); err != nil {
		return err
	}
	cfg := Config{Version: 1, Repo: hex.EncodeToString(id), Approvers: []Approver{{Name: name, Key: keyLine(signer.PublicKey())}}}
	raw := encodeJSON(cfg)
	if err := writeAtomic(filepath.Join(root, filepath.FromSlash(configPath)), raw, 0o644); err != nil {
		return err
	}
	// Keep git from changing line endings in signed files.
	if err := writeAtomic(filepath.Join(root, storeDir, ".gitattributes"), []byte("* -text\n"), 0o644); err != nil {
		return err
	}
	fs = append([]Finding{{Path: configPath, Now: Content{Kind: kindFile, Text: raw}}}, fs...)
	ids, err := approveAll(root, cfg, fs, "Starting point", signer)
	if err != nil {
		return err
	}
	if err := setPin(root, ids[0]); err != nil {
		return err
	}
	if err := installHooks(root, c.out); err != nil {
		return err
	}
	fmt.Fprintf(c.out, "Protected. Now commit it:\n  git add %s\n", quoteList(fs))
	fmt.Fprintln(c.out, "\nYou are the only approver. If you lose your passphrase, you will have to start over.\nA backup approver avoids that:  ruleseal add-approver NAME KEY")
	return nil
}

// newKey asks for a passphrase twice and creates the person's key.
func newKey(c *console) ([]byte, error) {
	if err := keyFree(); err != nil {
		return nil, err
	}
	fmt.Fprintf(c.out, "Choose a passphrase (at least %d characters). Only you should know it.\n"+
		"Nobody can recover it, so save it in a password manager.\n"+
		"Never type it into a chat with an agent.\n", minPassphrase)
	pass, err := c.secret("New passphrase: ")
	if err != nil {
		return nil, err
	}
	again, err := c.secret("Same again: ")
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(pass, again) {
		return nil, errors.New("the two passphrases are different")
	}
	_, err = createKey(pass)
	return pass, err
}

func cmdKey() error {
	p, err := keyPath()
	if err != nil {
		return err
	}
	key, err := loadPublicKey()
	if err != nil {
		if err := keyFree(); err != nil {
			return err
		}
		c, err := openConsole()
		if err != nil {
			return err
		}
		if _, err := newKey(c); err != nil {
			return err
		}
		if key, err = loadPublicKey(); err != nil {
			return err
		}
	}
	if err := privateKeyExists(); err != nil {
		return err
	}
	fmt.Printf("Send this line to an approver. It is safe to share.\n\n%s\n\nFingerprint, to compare with them: %s\nYour key file: %s (never share this one)\n",
		keyLine(key), ssh.FingerprintSHA256(key), p)
	return nil
}

func cmdAddApprover(root, name, line string) error {
	name = strings.TrimSpace(name)
	key, err := parseKeyLine(line)
	if name == "" || err != nil {
		return errors.New("that is not a key line; it should start with ssh-ed25519")
	}
	t, s, fs, err := diskFindings(root)
	if err != nil {
		return err
	}
	for _, f := range fs {
		if f.Path == configPath {
			return errors.New("the approver list already has a change waiting; run ruleseal diff first")
		}
	}
	if s.Config.allows(keyLine(key)) {
		return errors.New("that key is already an approver")
	}
	cfg := s.Config
	cfg.Approvers = append(append([]Approver{}, cfg.Approvers...), Approver{Name: name, Key: keyLine(key)})
	raw := encodeJSON(cfg)
	f := Finding{Path: configPath, Why: "adds an approver", Now: Content{Kind: kindFile, Text: raw}, Old: s.Heads[configPath]}
	note := fmt.Sprintf("%s will be able to approve rule changes on their own.\nBefore you approve, check this fingerprint with them, in person or by phone:\n  %s\n",
		visible(name), ssh.FingerprintSHA256(key))
	if err := signChanges(root, t, s, []Finding{f}, "Add approver "+name, note); err != nil {
		return err // nothing was written
	}
	if err := writeAtomic(filepath.Join(root, filepath.FromSlash(configPath)), raw, 0o644); err != nil {
		return err
	}
	fmt.Println("They can approve changes in pull requests once this is merged.")
	return nil
}

func cmdLog(root string) error {
	_, s, _, err := diskFindings(root)
	if err != nil {
		return err
	}
	rs := make([]*Record, 0, len(s.Records))
	for _, r := range s.Records {
		rs = append(rs, r)
	}
	sort.Slice(rs, func(i, j int) bool {
		return rs[i].Time > rs[j].Time || rs[i].Time == rs[j].Time && rs[i].ID < rs[j].ID
	})
	current := map[string]bool{}
	for _, h := range s.Heads {
		for _, id := range h {
			current[id] = true
		}
	}
	for _, r := range rs {
		state := "replaced"
		if current[r.ID] {
			state = "current"
		}
		who := r.Approver
		for _, a := range s.Config.Approvers {
			if a.Key == r.signer {
				who = a.Name
			}
		}
		fmt.Printf("%s  %-8s  %s\n    %s\n    by %s", day(r.Time), state, visible(r.Path), visible(r.Reason), visible(who))
		for _, old := range r.Replaces {
			if o := s.Records[old]; o != nil {
				fmt.Printf(", replacing %s (%s)", old[:8], visible(o.Reason))
			}
		}
		if r.gap {
			fmt.Print(", replacing one that is not in this branch")
		}
		fmt.Printf("  [%s]\n", r.ID[:8])
	}
	for _, p := range s.Problems {
		fmt.Println("! " + visible(p))
	}
	if len(s.Problems) > 0 {
		return errNotApproved
	}
	return nil
}
