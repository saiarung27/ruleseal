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
func visible(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		r, n := utf8.DecodeRuneInString(s[i:])
		switch {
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

func splitLines(b []byte) []string {
	if len(b) == 0 {
		return nil
	}
	return strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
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
	if len(a)*len(b) > 25_000_000 { // very large rewrite: show it all, old then new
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

func showFinding(w io.Writer, t *Tree, s *State, f Finding, st style) error {
	fmt.Fprintf(w, "%s%s%s  (%s)\n", st.bold, visible(f.Path), st.off, f.Why)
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
	if f.Now.Kind == kindSymlink {
		fmt.Fprintf(w, "  a link that points to: %s\n", visible(string(f.Now.Text)))
	}
	d := diffLines(splitLines(old), splitLines(f.Now.Text))
	gap := false
	for i, l := range d {
		near := false
		for k := max(0, i-2); k <= min(len(d)-1, i+2); k++ {
			near = near || d[k].op != ' '
		}
		if !near {
			if !gap {
				fmt.Fprintf(w, "%s    ...%s\n", st.dim, st.off)
			}
			gap = true
			continue
		}
		gap = false
		switch l.op {
		case '-':
			fmt.Fprintf(w, "%s  - %s%s\n", st.red, visible(l.text), st.off)
		case '+':
			fmt.Fprintf(w, "%s  + %s%s\n", st.green, visible(l.text), st.off)
		default:
			fmt.Fprintf(w, "    %s\n", visible(l.text))
		}
	}
	if ws := weaker(d); len(ws) > 0 {
		fmt.Fprintf(w, "%s  Look closely: this removes %s%s\n", st.bold, strings.Join(ws, ", "), st.off)
	}
	fmt.Fprintln(w)
	return nil
}
// ci test
