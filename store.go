package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/ssh"
)

// Everything lives in the repository as readable files:
//
//	.ruleseal/config.json          who may approve
//	.ruleseal/approvals/<id>.json  one approval (path, hash, reason, what it replaced)
//	.ruleseal/approvals/<id>.sig   its signature
//	.ruleseal/text/<hash>          the approved text
//
// One file per approval, never edited, so branches merge without conflicts.
const (
	storeDir     = ".ruleseal"
	configPath   = storeDir + "/config.json"
	approvalsDir = storeDir + "/approvals"
	textDir      = storeDir + "/text"
)

type Approver struct {
	Name string `json:"name"`
	Key  string `json:"key"`
}

type Config struct {
	Version   int        `json:"version"`
	Repo      string     `json:"repo"` // random, so an approval cannot be copied to another repo
	Approvers []Approver `json:"approvers"`
}

type Approval struct {
	Version  int      `json:"version"`
	Repo     string   `json:"repo"`
	Path     string   `json:"path"`
	Kind     string   `json:"kind"`
	SHA256   string   `json:"sha256"`
	Replaces []string `json:"replaces"`
	Reason   string   `json:"reason"`
	Approver string   `json:"approver"`
	Time     string   `json:"time"`
}

type Record struct {
	Approval
	ID     string
	signer string // authorized-key line of the key that really signed it
	gap    bool   // an approval it replaced is not here
}

type State struct {
	Setup    bool
	Genesis  string
	Config   Config
	Records  map[string]*Record
	Heads    map[string][]string
	Problems []string // damage to the approval history itself
}

func encodeJSON(v any) []byte {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	e.SetIndent("", "  ")
	if err := e.Encode(v); err != nil {
		panic(err)
	}
	return b.Bytes()
}

var fieldName = regexp.MustCompile(`^[a-z0-9]+$`)

// decodeStrict accepts only text that every JSON reader understands the same
// way. Go's reader alone would take the last of two equal fields, match names in
// other capitals, and stop at the end of the first value.
func decodeStrict(b []byte, v any) error {
	if !utf8.Valid(b) {
		return errors.New("not valid text")
	}
	d := json.NewDecoder(bytes.NewReader(b))
	if err := oneReading(d); err != nil {
		return err
	}
	if _, err := d.Token(); err != io.EOF {
		return errors.New("there is more text after the end")
	}
	d = json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	return d.Decode(v)
}

func oneReading(d *json.Decoder) error {
	t, err := d.Token()
	if err != nil {
		return err
	}
	open, ok := t.(json.Delim)
	if !ok {
		return nil
	}
	seen := map[string]bool{}
	for d.More() {
		if open == '{' {
			t, err := d.Token()
			if err != nil {
				return err
			}
			name, _ := t.(string)
			if !fieldName.MatchString(name) || seen[name] {
				return fmt.Errorf("the field %q is given twice or misspelled", name)
			}
			seen[name] = true
		}
		if err := oneReading(d); err != nil {
			return err
		}
	}
	_, err = d.Token() // the closing bracket
	return err
}

var hexHash = regexp.MustCompile(`^[0-9a-f]{64}$`)

func parseApproval(b []byte) (Approval, error) {
	var a Approval
	if err := decodeStrict(b, &a); err != nil {
		return a, err
	}
	t, err := time.Parse(time.RFC3339, a.Time)
	if err != nil || t.UTC().Format(time.RFC3339) != a.Time {
		return a, errors.New("bad time")
	}
	switch a.Kind {
	case kindFile, kindSymlink:
		if !hexHash.MatchString(a.SHA256) {
			return a, errors.New("bad hash")
		}
	case kindDeleted:
		if a.SHA256 != "" {
			return a, errors.New("bad hash")
		}
	default:
		return a, errors.New("bad kind")
	}
	if a.Version != 1 || a.Path == "" {
		return a, errors.New("incomplete")
	}
	return a, nil
}

func parseConfig(b []byte) (Config, error) {
	var c Config
	if err := decodeStrict(b, &c); err != nil {
		return c, err
	}
	if c.Version != 1 || c.Repo == "" || len(c.Approvers) == 0 {
		return c, fmt.Errorf("incomplete")
	}
	for i, a := range c.Approvers {
		k, err := parseKeyLine(a.Key)
		if err != nil {
			return c, fmt.Errorf("approver %q: %v", a.Name, err)
		}
		c.Approvers[i].Key = keyLine(k)
	}
	return c, nil
}

func (c Config) allows(signer string) bool {
	for _, a := range c.Approvers {
		if a.Key == signer {
			return true
		}
	}
	return false
}

func recordID(raw []byte) string {
	h := sha256.Sum256(raw)
	return hex.EncodeToString(h[:])
}

// loadState reads and checks the whole approval history in a tree.
func loadState(t *Tree) (*State, error) {
	s := &State{Records: map[string]*Record{}, Heads: map[string][]string{}}
	bad := func(f string, a ...any) { s.Problems = append(s.Problems, fmt.Sprintf(f, a...)) }

	for _, p := range t.Paths() {
		if p == storeDir || strings.HasPrefix(p, storeDir+"/") {
			s.Setup = true
			if p == storeDir || t.files[p].symlink {
				bad("%s is a link or a plain file; ruleseal only uses a real folder", p)
				continue
			}
		}
		if path.Dir(p) != approvalsDir || !strings.HasSuffix(p, ".json") {
			continue
		}
		raw, _, err := t.raw(p)
		if err != nil && !errors.Is(err, errTooLarge) {
			return nil, err
		}
		sig, _, err := t.raw(strings.TrimSuffix(p, ".json") + ".sig")
		if err != nil && !errors.Is(err, errTooLarge) {
			return nil, err
		}
		a, err := parseApproval(raw)
		if err != nil {
			bad("%s cannot be read as an approval", p)
			continue
		}
		r := &Record{Approval: a, ID: recordID(raw)}
		key, err := verifyMessage(raw, sig)
		if err != nil {
			bad("%s was not signed by an approver, or was edited after signing", p)
			continue
		}
		r.signer = keyLine(key)
		if r.Approver != ssh.FingerprintSHA256(key) {
			bad("%s cannot be read as an approval: it names a different key than the one that signed it", p)
			continue
		}
		if path.Base(p) != r.ID[:16]+".json" {
			bad("%s has the wrong file name for its content", p)
			continue
		}
		s.Records[r.ID] = r
	}
	if !s.Setup {
		return s, nil
	}

	ids := make([]string, 0, len(s.Records))
	for id := range s.Records {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		a, b := s.Records[ids[i]], s.Records[ids[j]]
		return a.Time < b.Time || a.Time == b.Time && ids[i] < ids[j]
	})

	replaced := map[string]bool{}
	for _, id := range ids {
		r := s.Records[id]
		for _, old := range r.Replaces {
			switch o := s.Records[old]; {
			case o == nil && r.Path != configPath:
				// A cherry-pick brings an approval without the ones before it.
				// The text is signed all the same, so this is not damage. If
				// someone removed approvals, compare finds that.
				r.gap = true
			case o == nil || o.Path != r.Path:
				bad("an earlier approval of %s is missing (needed by %s)", r.Path, id[:16])
			}
			replaced[old] = true
		}
		if r.Kind != kindDeleted {
			b, ok, err := t.raw(textDir + "/" + r.SHA256)
			if err != nil && !errors.Is(err, errTooLarge) {
				return nil, err
			}
			if !ok || (Content{Kind: r.Kind, Text: b}).Hash() != r.SHA256 {
				bad("the approved text of %s (%s) is missing or was edited", r.Path, id[:16])
			}
		}
	}
	for _, id := range ids {
		if !replaced[id] {
			s.Heads[s.Records[id].Path] = append(s.Heads[s.Records[id].Path], id)
		}
	}

	// Who may approve is itself a chain: the first config names the first
	// approver, and every later config must be signed by someone the previous
	// one already trusted.
	configs := map[string]Config{}
	pending := []string{}
	for _, id := range ids {
		if s.Records[id].Path == configPath {
			pending = append(pending, id)
		}
	}
	for progress := true; progress; {
		progress = false
		var rest []string
		for _, id := range pending {
			r := s.Records[id]
			ready := true
			for _, old := range r.Replaces {
				if _, ok := configs[old]; !ok {
					ready = false
				}
			}
			if !ready {
				rest = append(rest, id)
				continue
			}
			progress = true
			b, _, _ := t.raw(textDir + "/" + r.SHA256)
			c, err := parseConfig(b)
			if err != nil {
				bad("the approver list in %s is not usable: %v", id[:16], err)
				continue
			}
			ok := true
			if len(r.Replaces) == 0 {
				if s.Genesis != "" {
					bad("there are two separate approver lists; one of them did not come from an approver")
					ok = false
				} else {
					s.Genesis = id
					ok = c.allows(r.signer)
				}
			}
			for _, old := range r.Replaces {
				ok = ok && configs[old].allows(r.signer) && configs[old].Repo == c.Repo
			}
			if !ok {
				bad("a change to the approver list was not signed by an existing approver")
				continue
			}
			configs[id] = c
		}
		pending = rest
	}
	if len(pending) > 0 {
		bad("the approver list has a broken history")
	}
	if s.Genesis == "" {
		bad("the approver list has never been approved")
		return s, nil
	}
	if h := s.Heads[configPath]; len(h) > 0 {
		s.Config = configs[h[len(h)-1]]
	}
	for _, id := range ids {
		r := s.Records[id]
		trusted := false
		for _, c := range configs {
			if c.allows(r.signer) && c.Repo == r.Repo {
				trusted = true
			}
		}
		if !trusted {
			bad("the approval of %s (%s) was signed by a key that is not an approver here", r.Path, id[:16])
		}
	}
	return s, nil
}

// Finding is one rule file that does not match what was approved.
type Finding struct {
	Path   string
	Why    string
	Refuse string // if set, this cannot be approved as it is
	Now    Content
	Old    []string // approvals the new one would replace
}

// refusal explains why nobody could approve f, whoever they are. Signing it
// anyway would leave an approval that never works.
func (f Finding) refusal(repo string) string {
	switch {
	case f.Now.Kind == kindHuge:
		return fmt.Sprintf("too large for a person to review (over %d KB); make it shorter", maxFile/1024)
	case !utf8.ValidString(f.Path):
		return "its name is not valid text; rename it"
	case f.Path == configPath && f.Now.Kind != kindFile:
		return "the approver list cannot be removed"
	case f.Path == configPath:
		c, err := parseConfig(f.Now.Text)
		if err != nil {
			return fmt.Sprintf("this approver list is not usable: %v", err)
		}
		if repo != "" && c.Repo != repo {
			return "this approver list is not usable: it belongs to another repository"
		}
	}
	return ""
}

func refused(fs []Finding) error {
	var out []string
	for _, f := range fs {
		if f.Refuse != "" {
			out = append(out, fmt.Sprintf("  - %s: %s", visible(f.Path), f.Refuse))
		}
	}
	if len(out) == 0 {
		return nil
	}
	return errors.New("nothing was approved, because of:\n" + strings.Join(out, "\n"))
}

func (s *State) known() map[string]bool {
	k := map[string]bool{}
	for p, h := range s.Heads {
		for _, id := range h {
			if s.Records[id].Kind != kindDeleted {
				k[p] = true
			}
		}
	}
	return k
}

func (s *State) findings(t *Tree) ([]Finding, []string, error) {
	paths, notes, err := rulePaths(t, s.known())
	if err != nil {
		return nil, nil, err
	}
	var out []Finding
	for _, p := range paths {
		now, err := t.Content(p)
		if err != nil {
			return nil, nil, err
		}
		heads := s.Heads[p]
		match := 0
		for _, id := range heads {
			if r := s.Records[id]; r.Kind == now.Kind && r.SHA256 == now.Hash() {
				match++
			}
		}
		if match > 0 && match == len(heads) {
			continue
		}
		f := Finding{Path: p, Now: now, Old: heads}
		switch {
		case len(heads) == 0 && now.Kind == kindDeleted:
			continue
		case len(heads) == 0:
			f.Why = "new rule file, never approved"
		case len(heads) > 1:
			f.Why = "two branches approved different versions; approve the combined text"
			if slices.ContainsFunc(heads, func(id string) bool { return s.Records[id].gap }) {
				f.Why = "it has approvals that do not follow each other, because of a cherry-pick or because some were removed; read the text and approve it"
			}
		case now.Kind == kindDeleted:
			f.Why = "approved rule file is missing"
		default:
			f.Why = "changed since it was approved"
		}
		if f.Refuse = f.refusal(s.Config.Repo); f.Refuse != "" {
			f.Why += "; " + f.Refuse
		}
		out = append(out, f)
	}
	return out, notes, nil
}

// unfinished reports a setup that was cut off before anything was approved. It
// must never match a repository that was protected before, where starting again
// would throw the approvals away.
func (s *State) unfinished(root string, base *State) bool {
	_, pinned := pinProblem(root, s)
	return s.Setup && s.Genesis == "" && !base.Setup && !pinned
}

const startAgain = "an earlier setup did not finish, so nothing is protected yet. Delete the " + storeDir + " folder, then run: ruleseal init"

// storeWritable refuses to write approvals through a link, or into a folder git
// ignores, where they would never reach a pull request.
func storeWritable(root string) error {
	for _, d := range []string{storeDir, approvalsDir, textDir} {
		if fi, err := os.Lstat(filepath.Join(root, filepath.FromSlash(d))); err == nil && !fi.IsDir() {
			return fmt.Errorf("%s is a link or a plain file, not a real folder; remove it first", d)
		}
	}
	if p := ignoredStorePath(root); p != "" {
		return fmt.Errorf("git is ignoring %s, so your approvals would never reach a pull request.\nFind the rule with: git check-ignore -v %s\nThen remove it from your ignore file and try again", p, p)
	}
	return nil
}

func ignoredStorePath(root string) string {
	z := strings.Repeat("0", 16)
	out, _ := git(root, "check-ignore", configPath, storeDir+"/.gitattributes", approvalsDir+"/"+z+".json", approvalsDir+"/"+z+".sig", textDir+"/"+strings.Repeat(z, 4))
	p, _, _ := strings.Cut(out, "\n")
	return strings.TrimSpace(p)
}

// compare checks a tree against an earlier trusted version of the same repo.
// Trust always comes from the earlier version, never from the change itself.
func (s *State) compare(base *State) []string {
	var bad []string
	if !base.Setup {
		return nil
	}
	if !s.Setup || s.Genesis != base.Genesis {
		return []string{"the approval history was removed or replaced"}
	}
	for id, r := range base.Records {
		if s.Records[id] == nil {
			bad = append(bad, fmt.Sprintf("the approval of %s from %s was removed", r.Path, day(r.Time)))
		}
	}
	for id, r := range s.Records {
		if base.Records[id] == nil && !base.Config.allows(r.signer) {
			bad = append(bad, fmt.Sprintf("the new approval of %s was signed by a key that is not trusted yet", r.Path))
		}
	}
	sort.Strings(bad)
	return bad
}

func day(ts string) string {
	if t, err := time.Parse(time.RFC3339, ts); err == nil {
		return t.Format("2 Jan 2006")
	}
	return visible(ts)
}

func newApproval(cfg Config, f Finding, reason string, key ssh.PublicKey) Approval {
	old := append([]string{}, f.Old...)
	return Approval{Version: 1, Repo: cfg.Repo, Path: f.Path, Kind: f.Now.Kind, SHA256: f.Now.Hash(),
		Replaces: old, Reason: reason, Approver: ssh.FingerprintSHA256(key), Time: time.Now().UTC().Format(time.RFC3339)}
}
