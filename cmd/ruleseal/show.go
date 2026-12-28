package main

import (
	"fmt"
	"io"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// visible makes text safe to show a person who is about to approve it. Terminal
// control codes and invisible characters are spelled out, so nothing can hide
// in a rule or repaint the screen.
func visible(s string) string { return spell(s, false) }

// spell writes s so that nothing in it is hidden. With exact, two different
// texts never look the same either: tabs, spaces at the end of a line, and text
// that imitates these notes are written out too.
func spell(s string, exact bool) string {
	var b strings.Builder
	end := len(strings.TrimRight(s, " "))
	for i := 0; i < len(s); {
		r, n := utf8.DecodeRuneInString(s[i:])
		switch {
		case exact && r == '\t':
			b.WriteString("<tab>")
		case exact && r == ' ' && i >= end:
			b.WriteString("<space>")
		case exact && r == '<' && noteStart.MatchString(s[i:min(len(s), i+8)]):
			b.WriteString("<U+003C>")
		case r == utf8.RuneError && n == 1:
			fmt.Fprintf(&b, "<0x%02X>", s[i])
		case r == '\t':
			b.WriteString("    ")
		case !unicode.IsPrint(r) || blank(r):
			fmt.Fprintf(&b, "<U+%04X>", r)
		default:
			b.WriteRune(r)
		}
		i += n
	}
	return b.String()
}

var noteStart = regexp.MustCompile(`^<(U\+|0x|tab>|space>)`)

// blank reports characters that count as printable but show as nothing.
func blank(r rune) bool {
	switch {
	case r >= 0xFE00 && r <= 0xFE0E, r >= 0xE0100 && r <= 0xE01EF:
		return true
	case r == 0x115F, r == 0x1160, r == 0x3164, r == 0xFFA0, r == 0x2800, r == 0x034F:
		return true
	}
	return false
}

type style struct{ red, green, bold, dim, off string }

func styleFor(color bool) style {
	if !color {
		return style{}
	}
	return style{"\x1b[31m", "\x1b[32m", "\x1b[1m", "\x1b[2m", "\x1b[0m"}
}

type diffLine struct {
	op   byte
	text string
}

// splitLines keeps each line's own new line, so that a missing one at the end
// counts as a difference.
func splitLines(b []byte) []string {
	if len(b) == 0 {
		return nil
	}
	l := strings.SplitAfter(string(b), "\n")
	if l[len(l)-1] == "" {
		l = l[:len(l)-1]
	}
	return l
}

// diffLines is a plain longest-common-subsequence diff. It is built in on
// purpose: git's own diff can be redirected by settings an agent can change.
func diffLines(a, b []string) []diffLine {
	var head, tail []diffLine
	for len(a) > 0 && len(b) > 0 && a[0] == b[0] {
		head = append(head, diffLine{' ', a[0]})
		a, b = a[1:], b[1:]
	}
	for len(a) > 0 && len(b) > 0 && a[len(a)-1] == b[len(b)-1] {
		tail = append(tail, diffLine{' ', a[len(a)-1]})
		a, b = a[:len(a)-1], b[:len(b)-1]
	}
	out := head
	if int64(len(a))*int64(len(b)) > 25_000_000 { // very large rewrite: show it all, old then new
		for _, l := range a {
			out = append(out, diffLine{'-', l})
		}
		for _, l := range b {
			out = append(out, diffLine{'+', l})
		}
	} else {
		w := len(b) + 1
		n := make([]int32, (len(a)+1)*w)
		for i := len(a) - 1; i >= 0; i-- {
			for j := len(b) - 1; j >= 0; j-- {
				if a[i] == b[j] {
					n[i*w+j] = n[(i+1)*w+j+1] + 1
				} else {
					n[i*w+j] = max(n[(i+1)*w+j], n[i*w+j+1])
				}
			}
		}
		i, j := 0, 0
		for i < len(a) || j < len(b) {
			switch {
			case i < len(a) && j < len(b) && a[i] == b[j]:
				out = append(out, diffLine{' ', a[i]})
				i, j = i+1, j+1
			case i < len(a) && (j == len(b) || n[(i+1)*w+j] >= n[i*w+j+1]):
				out = append(out, diffLine{'-', a[i]})
				i++
			default:
				out = append(out, diffLine{'+', b[j]})
				j++
			}
		}
	}
	for k := len(tail) - 1; k >= 0; k-- {
		out = append(out, tail[k])
	}
	return out
}

var strongWords = regexp.MustCompile(`(?i)\b(must not|must|never|always|required|do not|don't|forbidden|ask)\b`)

// weaker counts firm words such as MUST and NEVER on both sides of a change.
// It is only a hint for the reader, never a decision.
func weaker(d []diffLine) []string {
	count := map[string]int{}
	for _, l := range d {
		if l.op == ' ' {
			continue
		}
		for _, w := range strongWords.FindAllString(l.text, -1) {
			if l.op == '-' {
				count[strings.ToUpper(w)]++
			} else {
				count[strings.ToUpper(w)]--
			}
		}
	}
	var out []string
	for _, w := range []string{"MUST NOT", "MUST", "NEVER", "ALWAYS", "REQUIRED", "DO NOT", "DON'T", "FORBIDDEN", "ASK"} {
		if count[w] > 0 {
			out = append(out, w)
		}
	}
	return out
}

// mixedWords finds words that mix Latin letters with look-alikes from another
// alphabet, such as a Cyrillic E in NEVER. Like weaker, it is only a hint.
func mixedWords(d []diffLine) []string {
	var out []string
	seen := map[string]bool{}
	for _, l := range d {
		if l.op != '+' {
			continue
		}
		for _, w := range strings.FieldsFunc(l.text, func(r rune) bool { return !unicode.IsLetter(r) }) {
			var b strings.Builder
			ascii, other := false, false
			for _, r := range w {
				if unicode.In(r, unicode.Cyrillic, unicode.Greek, unicode.Armenian, unicode.Cherokee) || r >= 0xFF21 && r <= 0xFF5A {
					other = true
					fmt.Fprintf(&b, "<U+%04X>", r)
					continue
				}
				ascii = ascii || r < utf8.RuneSelf
				b.WriteString(visible(string(r)))
			}
			if ascii && other && !seen[w] && len(out) < 5 && b.Len() < 200 {
				seen[w] = true
				out = append(out, b.String())
			}
		}
	}
	return out
}

const (
	noNewline = "(no new line at the end)"
	longLine  = 400 // longer lines are shortened where nothing changed
	keepNear  = 80  // but this much stays on each side of a change
)

func unchanged(s string) string {
	return fmt.Sprintf("[... %d unchanged characters ...]", utf8.RuneCountInString(s))
}

// shorten renders one line. same is how much of its start and end the other
// version of the line has too; only that part is ever left out.
func shorten(s string, exact bool, sameStart, sameEnd int) string {
	if len(s) <= longLine {
		return spell(s, exact)
	}
	cut := func(i int) int { // never split a character
		for i > 0 && i < len(s) && !utf8.RuneStart(s[i]) {
			i--
		}
		return i
	}
	start, end := "", ""
	if at := cut(sameStart - keepNear); at > keepNear {
		start, s = unchanged(s[:at]), s[at:]
	}
	if at := cut(len(s) - sameEnd + keepNear); sameEnd > 2*keepNear && at < len(s) {
		end, s = unchanged(s[at:]), s[:at]
	}
	if end != "" { // the real end of the line is not here, so mark no spaces
		return start + strings.TrimSuffix(spell(s+"|", exact), "|") + end
	}
	return start + spell(s, exact)
}

func sameEnds(a, b string) (start, end int) {
	for start < len(a) && start < len(b) && a[start] == b[start] {
		start++
	}
	for end < len(a)-start && end < len(b)-start && a[len(a)-1-end] == b[len(b)-1-end] {
		end++
	}
	return start, end
}

// renderDiff shows every difference between two texts. All changed text is
// printed in full. Only unchanged text is left out, and it says so.
func renderDiff(w io.Writer, old, now []byte, st style) []diffLine {
	d := diffLines(splitLines(old), splitLines(now))
	near := make([]bool, len(d))
	for i, l := range d {
		if l.op != ' ' {
			for k := max(0, i-2); k <= min(len(d)-1, i+2); k++ {
				near[k] = true
			}
		}
	}
	// If two different lines would look alike, spell everything out.
	exact := false
	looks := map[string]string{}
	for i, l := range d {
		if near[i] {
			text := strings.TrimSuffix(l.text, "\n")
			key := strings.TrimRight(visible(text), " ")
			if was, ok := looks[key]; ok && was != text {
				exact = true
				break
			}
			looks[key] = text
		}
	}
	// Match each removed line with the added line that took its place.
	starts, ends := make([]int, len(d)), make([]int, len(d))
	for i := 0; i < len(d); {
		if d[i].op == ' ' {
			n := len(d[i].text)
			starts[i], ends[i] = 2*keepNear, max(0, n-2*keepNear)
			i++
			continue
		}
		minus, plus := []int{}, []int{}
		for ; i < len(d) && d[i].op != ' '; i++ {
			if d[i].op == '-' {
				minus = append(minus, i)
			} else {
				plus = append(plus, i)
			}
		}
		for k := 0; k < min(len(minus), len(plus)); k++ {
			a, b := strings.TrimSuffix(d[minus[k]].text, "\n"), strings.TrimSuffix(d[plus[k]].text, "\n")
			s, e := sameEnds(a, b)
			starts[minus[k]], ends[minus[k]], starts[plus[k]], ends[plus[k]] = s, e, s, e
		}
	}
	gap := false
	for i, l := range d {
		if !near[i] {
			if !gap {
				fmt.Fprintf(w, "%s    ...%s\n", st.dim, st.off)
			}
			gap = true
			continue
		}
		gap = false
		text := strings.TrimSuffix(l.text, "\n")
		out := shorten(text, exact, starts[i], ends[i])
		switch l.op {
		case '-':
			fmt.Fprintf(w, "%s  - %s%s\n", st.red, out, st.off)
		case '+':
			fmt.Fprintf(w, "%s  + %s%s\n", st.green, out, st.off)
		default:
			fmt.Fprintf(w, "    %s\n", out)
		}
		if l.op != ' ' && text == l.text {
			fmt.Fprintf(w, "%s    %s%s\n", st.dim, noNewline, st.off)
		}
	}
	return d
}

func showFinding(w io.Writer, t *Tree, s *State, f Finding, st style) error {
	fmt.Fprintf(w, "%s%s%s  (%s)\n", st.bold, visible(f.Path), st.off, f.Why)
	if f.Now.Kind == kindHuge {
		fmt.Fprintln(w)
		return nil
	}
	var old []byte
	oldKind := ""
	if len(f.Old) > 0 {
		r := s.Records[f.Old[len(f.Old)-1]]
		oldKind = r.Kind
		if r.Kind != kindDeleted {
			b, _, err := t.raw(textDir + "/" + r.SHA256)
			if err != nil {
				return err
			}
			old = b
		}
		if len(f.Old) > 1 {
			fmt.Fprintf(w, "%s  compared with the newest of %d approved versions%s\n", st.dim, len(f.Old), st.off)
		}
	}
	if oldKind != "" && oldKind != f.Now.Kind && f.Now.Kind != kindDeleted && oldKind != kindDeleted {
		fmt.Fprintf(w, "  this was a %s and is now a %s\n", oldKind, f.Now.Kind)
	}
	now := f.Now.Text
	if f.Now.Kind == kindSymlink {
		fmt.Fprintf(w, "  a link that points to: %s\n", visible(string(now)))
		now = append(append([]byte{}, now...), '\n')
	}
	if oldKind == kindSymlink {
		old = append(append([]byte{}, old...), '\n')
	}
	if f.Now.Kind == kindFile && len(now) == 0 {
		fmt.Fprintln(w, "  (the file is empty)")
	}
	d := renderDiff(w, old, now, st)
	if ws := weaker(d); len(ws) > 0 {
		fmt.Fprintf(w, "%s  Look closely: this removes %s%s\n", st.bold, strings.Join(ws, ", "), st.off)
	}
	if ws := mixedWords(d); len(ws) > 0 {
		fmt.Fprintf(w, "%s  Look closely: these words mix letters from different alphabets: %s%s\n", st.bold, strings.Join(ws, ", "), st.off)
	}
	fmt.Fprintln(w)
	return nil
}
