// ruleseal: agents can suggest changes to their rules, only you can approve them.
package main

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"runtime/debug"
	"sort"
	"strings"

	"golang.org/x/crypto/ssh"
	"golang.org/x/term"
)

const version = "0.1.0-dev"

const usage = `ruleseal: agents can suggest changes to their rules, only you can approve them.

  ruleseal init                 protect the rule files in this repository
  ruleseal check                is every rule file the version you approved?
  ruleseal diff                 show what changed since you approved it
  ruleseal approve [-m reason]  read the change, then sign it with your passphrase
  ruleseal log                  every approval, with its reason and what it replaced
  ruleseal key                  make your key, or show the line to send to an approver
  ruleseal add-approver NAME KEY   let someone else approve too (or a backup for you)
  ruleseal uninstall            remove the git hooks and restore yours

  ruleseal check --staged                 check what is about to be committed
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
	opts := map[string]string{}
	allowed := map[string][]string{"check": {"--staged", "--base", "--head", "--trust"}, "approve": {"-m"}}[args[0]]
	for i := 1; i < len(args); i++ {
		ok := false
		for _, a := range allowed {
			ok = ok || a == args[i]
		}
		if !ok {
			return fmt.Errorf("unknown option %q\n\n%s", args[i], usage)
		}
		if args[i] == "--staged" {
			opts[args[i]] = "yes"
			continue
		}
		if i+1 >= len(args) || args[i+1] == "" {
			return fmt.Errorf("%s needs a value", args[i])
		}
		opts[args[i]] = args[i+1]
		i++
	}
	switch args[0] {
	case "help", "-h", "--help":
		fmt.Print(usage)
		return nil
	case "init", "check", "diff", "approve", "log", "uninstall":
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
		return cmdApprove(root, opts["-m"])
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

// ---- terminal: approval always talks to the real terminal, never to pipes ----

type console struct{ in, out *os.File }

func openConsole() (*console, error) {
	no := errors.New("approving needs a person at a terminal")
	if runtime.GOOS == "windows" {
		in, err := os.OpenFile("CONIN$", os.O_RDWR, 0)
		if err != nil {
			return nil, no
		}
		out, err := os.OpenFile("CONOUT$", os.O_RDWR, 0)
		if err != nil {
			return nil, no
		}
		return &console{in, out}, nil
	}
	f, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return nil, no
	}
	return &console{f, f}, nil
}

func (c *console) secret(prompt string) ([]byte, error) {
	fmt.Fprint(c.out, prompt)
	b, err := term.ReadPassword(int(c.in.Fd()))
	fmt.Fprintln(c.out)
	return b, err
}

func (c *console) line(prompt string) (string, error) {
	fmt.Fprint(c.out, prompt)
	s, err := bufio.NewReader(c.in).ReadString('\n')
	return strings.TrimSpace(s), err
}

// ---- pin: remember which approver list this clone started with ----

func pinFile() (string, error) {
	d, err := userDir()
	return filepath.Join(d, "pins.json"), err
}

func readPins() (map[string]string, error) {
	m := map[string]string{}
	p, err := pinFile()
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return m, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("%s is damaged: %v", p, err)
	}
	return m, nil
}

func pinKey(root string) (string, error) {
	s, err := git(root, "rev-parse", "--path-format=absolute", "--git-common-dir")
	return strings.TrimSpace(s), err
}

func setPin(root, genesis string) error {
	k, err := pinKey(root)
	if err != nil {
		return err
	}
	m, err := readPins()
	if err != nil {
		return err
	}
	m[k] = genesis
	p, err := pinFile()
	if err != nil {
		return err
	}
	return writeAtomic(p, encodeJSON(m), 0o600)
}

// pinProblem compares this clone with what the person confirmed in it. If that
// cannot be read, it is a problem too: failing open would hide a swap.
func pinProblem(root string, s *State) (problem string, pinned bool) {
	k, err := pinKey(root)
	if err != nil {
		return err.Error(), false
	}
	m, err := readPins()
	if err != nil {
		return "cannot tell whether the approvers are still yours: " + err.Error(), false
	}
	want := m[k]
	if want != "" && want != s.Genesis {
		return "the approver list is not the one you set up in this clone", true
	}
	return "", want != ""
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
	if !s.Setup && !base.Setup && pin == "" {
		return errors.New("not set up in this repository; run: ruleseal init")
	}
	if pin != "" {
		problems = append(problems, pin)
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
	if opts["--staged"] != "" {
		notes = nil // shown by check, init and approve, not on every commit
	}
	if len(problems) == 0 && len(fs) == 0 {
		fmt.Printf("OK: every protected rule file is the version a person approved (%s).\n", count(len(s.known())-1, "file"))
		printNotes(os.Stdout, notes)
		return nil
	}
	fmt.Println("BLOCKED: rule files changed without a person's approval.")
	for _, p := range problems {
		fmt.Println("  ! " + visible(p))
	}
	for _, f := range fs {
		fmt.Printf("  - %s: %s\n", visible(f.Path), f.Why)
	}
	printNotes(os.Stdout, notes)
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
		fmt.Println("No changes since you last approved.")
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

func cmdApprove(root, reason string) error {
	t, s, fs, err := diskFindings(root)
	if err != nil {
		return err
	}
	return signChanges(root, t, s, fs, reason, "")
}

// signChanges shows fs to the person and signs exactly that, or changes nothing.
func signChanges(root string, t *Tree, s *State, fs []Finding, reason, note string) error {
	base, err := headState(root)
	if err != nil {
		return err
	}
	problems := append(s.compare(base), s.Problems...)
	if p, _ := pinProblem(root, s); p != "" {
		problems = append(problems, p)
	}
	if len(problems) > 0 {
		return fmt.Errorf("the approval history is damaged, so nothing can be approved yet:\n  ! %s\nRestore it from git first: git checkout HEAD -- %s",
			visible(strings.Join(problems, "\n  ! ")), storeDir)
	}
	if len(fs) == 0 {
		fmt.Println("Nothing to approve.")
		return nil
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
	st := styleFor(true)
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
	// Sign the text that was shown, held in memory, not whatever is on disk now.
	if _, err := approveAll(root, s.Config, fs, reason, signer); err != nil {
		return err
	}
	fmt.Fprintf(c.out, "Approved %s.\nNow commit it:\n  git add %s\n", count(len(fs), "file"), quoteList(fs))
	return nil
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
	c, err := openConsole()
	if err != nil {
		return err
	}
	if s.Setup { // a clone of a protected repository: join it, never redo it
		if len(s.Problems) > 0 {
			return fmt.Errorf("the approval history is damaged:\n  ! %s", visible(strings.Join(s.Problems, "\n  ! ")))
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
		fs = append(fs, Finding{Path: p, Now: now})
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
	t, s, _, err := diskFindings(root)
	if err != nil {
		return err
	}
	_ = t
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

// ---- git hooks ----

const hookMark = "# ruleseal hook"

var hookNames = []string{"pre-commit", "pre-merge-commit"}

// hooksDirs returns this repository's own hooks folder and the one git really
// uses. They differ when core.hooksPath is set, often to a folder shared by many
// repositories, which this program must never write to.
func hooksDirs(root string) (own, used string, err error) {
	common, err := pinKey(root)
	if err != nil {
		return "", "", err
	}
	used, err = git(root, "rev-parse", "--path-format=absolute", "--git-path", "hooks")
	return filepath.Join(common, "hooks"), filepath.Clean(strings.TrimSpace(used)), err
}

func hookBody(q string) string {
	// If the program is missing, block the commit. A guard that silently stops
	// working is worse than none.
	return "#!/bin/sh\n" + hookMark + "\n" +
		"if [ ! -x " + q + " ]; then echo 'ruleseal is missing, so rule files cannot be checked. Reinstall it, or delete this hook.' >&2; exit 1; fi\n" +
		q + " check --staged >&2 || exit 1\n" +
		"old=\"$0.before-ruleseal\"\nif [ -x \"$old\" ]; then exec \"$old\" \"$@\"; fi\nexit 0\n"
}

var hookProgram = regexp.MustCompile(`(?m)^if \[ ! -x (.+?) \]; then echo `)

// unedited reports whether a hook is exactly what this program wrote. If a
// person added lines to it, it is theirs now and is never replaced or deleted.
func unedited(b []byte) bool {
	m := hookProgram.FindSubmatch(b)
	return m != nil && string(b) == hookBody(string(m[1]))
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func installHooks(root string, w io.Writer) error {
	dir, used, err := hooksDirs(root)
	if err != nil {
		return err
	}
	if dir != used {
		if fi, err := os.Stat(used); err != nil || !fi.IsDir() {
			fmt.Fprintf(w, "Git hooks are switched off here (core.hooksPath is %s), so commits will NOT be checked.\n", visible(used))
			return nil
		}
		fmt.Fprintf(w, "Your git hooks are managed in another folder (%s), so I left them alone.\nCommits are NOT checked until you add this line to its pre-commit hook:\n  ruleseal check --staged\n", visible(used))
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	for _, h := range hookNames {
		p := filepath.Join(dir, h)
		saved := p + ".before-ruleseal"
		b, err := os.ReadFile(p)
		switch {
		case err == nil && bytes.Contains(b, []byte(hookMark)) && !unedited(b):
			fmt.Fprintf(w, "You have edited the %s hook, so I left it as it is.\n", h)
			continue
		case err == nil && !unedited(b):
			if _, err := os.Lstat(saved); err == nil {
				return fmt.Errorf("%s already exists; move it away first", saved)
			}
			if err := os.Rename(p, saved); err != nil { // keeps bytes and mode
				return err
			}
		}
		if err := writeAtomic(p, []byte(hookBody(shellQuote(filepath.ToSlash(exe)))), 0o755); err != nil {
			return err
		}
	}
	fmt.Fprintln(w, "Commit check installed.")
	return nil
}

func uninstallHooks(root string) error {
	dir, used, err := hooksDirs(root)
	if err != nil {
		return err
	}
	var kept []string
	for _, h := range hookNames {
		p := filepath.Join(dir, h)
		b, err := os.ReadFile(p)
		if err != nil || !bytes.Contains(b, []byte(hookMark)) {
			continue
		}
		if !unedited(b) {
			kept = append(kept, p)
			continue
		}
		if err := os.Remove(p); err != nil {
			return err
		}
		if _, err := os.Lstat(p + ".before-ruleseal"); err == nil {
			if err := os.Rename(p+".before-ruleseal", p); err != nil {
				return err
			}
		}
	}
	if dir != used {
		fmt.Printf("Your hooks are managed in %s. I did not touch that folder. If you added a ruleseal line there, remove it yourself.\n", visible(used))
	}
	if len(kept) > 0 {
		return fmt.Errorf("you have edited these hooks, so I left them alone; remove the ruleseal lines yourself:\n  %s", strings.Join(kept, "\n  "))
	}
	fmt.Println("Commit check removed and your own hooks restored. Approvals stay in " + storeDir + "/.")
	return nil
}
