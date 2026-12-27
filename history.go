package main

import (
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"

	"golang.org/x/term"
)

// history shows who changed the rule files so far. It needs no setup and no key,
// and it changes nothing.

// Signatures agents leave in a commit, in the author or in a Co-authored-by
// line. Only addresses and names an agent really uses count: a person can be
// called Claude, too.
var agentMarks = []struct {
	name string
	re   *regexp.Regexp
}{
	{"Claude", regexp.MustCompile(`(?i)<noreply@anthropic\.com>|<\d+\+claude\[bot\]@|\bclaude\[bot\]|generated with \[?claude code`)},
	{"Codex", regexp.MustCompile(`(?i)<(noreply|codex)@openai\.com>|codex-connector\[bot\]|<codex@`)},
	{"Copilot", regexp.MustCompile(`(?i)\bcopilot(-swe-agent)?(\[bot\])? <[^>]*@(users\.noreply\.)?github\.com>`)},
	{"Cursor", regexp.MustCompile(`(?i)<cursoragent@cursor\.com>`)},
	{"Devin", regexp.MustCompile(`(?i)devin-ai-integration\[bot\]`)},
	{"Gemini", regexp.MustCompile(`(?i)gemini-code-assist\[bot\]|<gemini-cli@|<gemini@google\.com>`)},
	{"Jules", regexp.MustCompile(`(?i)google-labs-jules\[bot\]`)},
	{"Aider", regexp.MustCompile(`(?i)\(aider\) <|<aider@aider\.chat>|<noreply@aider\.chat>`)},
	{"OpenCode", regexp.MustCompile(`(?i)<noreply@opencode\.ai>|<opencode@sst\.dev>`)},
}

func agentOf(commit string) string {
	for _, m := range agentMarks {
		if m.re.MatchString(commit) {
			return m.name
		}
	}
	return ""
}

type ruleChange struct {
	id, date, subject, agent string
	path                     string
	added, removed           int
	lost                     []string // firm words with fewer uses than before
	created, deleted         bool
}

func ruleHistory(root string) ([]ruleChange, error) {
	if _, err := git(root, "rev-parse", "--verify", "--quiet", "HEAD^{commit}"); err != nil {
		return nil, nil
	}
	// Names are matched in one place, isRuleName, so git lists every change to a
	// file that could be one and this decides.
	out, err := git(root, "log", "--no-merges", "--no-renames", "--no-abbrev", "--raw", "-z", "--no-ext-diff", "--no-color", "--no-show-signature",
		"--format=%x01%H%x02%as%x02%s%x02%an <%ae>%n%cn <%ce>%n%B%x03", "HEAD", "--",
		":(icase,glob)**/*.md", ":(icase,glob)**/*.mdc", ":(icase,glob)**/.*rules", ":(icase,glob)**/.*rules/**")
	if err != nil {
		return nil, err
	}
	t := &Tree{root: root}
	read := func(oid string) []byte {
		if strings.Trim(oid, "0") == "" {
			return nil
		}
		b, _ := t.blob(oid) // too large to read counts as empty
		return b
	}
	var all []ruleChange
	for _, block := range strings.Split(out, "\x01")[1:] {
		head, files, ok := strings.Cut(block, "\x03")
		f := strings.SplitN(head, "\x02", 4)
		if !ok || len(f) != 4 {
			continue
		}
		parts := strings.Split(files, "\x00")
		for i := 0; i+1 < len(parts); i++ {
			meta := strings.Fields(strings.TrimLeft(parts[i], "\n")) // ":old new oldid newid status"
			if len(meta) != 5 || !strings.HasPrefix(meta[0], ":") {
				continue
			}
			i++
			if !isRuleName(parts[i]) {
				continue
			}
			c := ruleChange{id: f[0][:8], date: f[1], subject: f[2], agent: agentOf(f[3]), path: parts[i],
				created: meta[4] == "A", deleted: meta[4] == "D"}
			d := diffLines(splitLines(read(meta[2])), splitLines(read(meta[3])))
			for _, l := range d {
				switch l.op {
				case '+':
					c.added++
				case '-':
					c.removed++
				}
			}
			if !c.deleted {
				c.lost = weaker(d)
			}
			all = append(all, c)
		}
	}
	return all, nil
}

const historyShown = 12

func cmdHistory(w io.Writer, root string, everything bool) error {
	all, err := ruleHistory(root)
	if err != nil {
		return err
	}
	if len(all) == 0 {
		fmt.Fprintln(w, "No commit here has changed a rule file such as AGENTS.md or CLAUDE.md.")
		return nil
	}
	st := styleFor(term.IsTerminal(int(os.Stdout.Fd())) && os.Getenv("NO_COLOR") == "")
	byAgent, lost := 0, 0
	for _, c := range all {
		if c.agent != "" {
			byAgent++
			if len(c.lost) > 0 {
				lost++
			}
		}
	}
	fmt.Fprintf(w, "%sYour agent rules were changed %s. %s signed by an AI agent.%s\n", st.bold, times(len(all)), were(byAgent), st.off)
	if lost > 0 {
		fmt.Fprintf(w, "%s%s of those used MUST, NEVER or similar words less often than before.%s\n", st.bold, fmt.Sprint(lost), st.off)
	}
	fmt.Fprintln(w)
	for i, c := range all {
		if i == historyShown && !everything {
			fmt.Fprintf(w, "... and %d older. To see all:  ruleseal history --all\n", len(all)-i)
			break
		}
		who, what := c.agent, fmt.Sprintf("+%d -%d", c.added, c.removed)
		if who == "" {
			who = "-"
		}
		switch {
		case c.created:
			what += ", new file"
		case c.deleted:
			what += ", deleted"
		}
		if len(c.lost) > 0 {
			what += ", " + st.red + "fewer " + strings.Join(c.lost, ", ") + st.off
		}
		fmt.Fprintf(w, "%s  %s  %-8s  %s  (%s)\n    %s\n", c.date, c.id, who, visible(c.path), what, visible(c.subject))
	}
	fmt.Fprintln(w, "\nTo read one:  git show ID")
	fmt.Fprintln(w, "Only commits that say an agent took part are counted as an agent's, so the real number can be higher.\nThis does not say whether somebody asked for a change.")
	if s, err := git(root, "rev-parse", "--is-shallow-repository"); err == nil && strings.TrimSpace(s) == "true" {
		fmt.Fprintln(w, "This clone does not have the full history, so older changes are missing here.")
	}
	return nil
}

func times(n int) string {
	if n == 1 {
		return "once"
	}
	return fmt.Sprintf("%d times", n)
}

func were(n int) string {
	switch n {
	case 0:
		return "None of these changes were"
	case 1:
		return "One of these changes was"
	}
	return fmt.Sprintf("%d of these changes were", n)
}
