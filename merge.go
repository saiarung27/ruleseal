package main

import "strings"

// A hunk replaces the base lines [from, to) with text.
type hunk struct {
	from, to int
	text     []string
}

func hunks(base, changed []string) []hunk {
	var out []hunk
	at, open := 0, false
	for _, l := range diffLines(base, changed) {
		if l.op == ' ' {
			at++
			open = false
			continue
		}
		if !open {
			out = append(out, hunk{from: at, to: at})
			open = true
		}
		h := &out[len(out)-1]
		if l.op == '-' {
			at++
			h.to = at
		} else {
			h.text = append(h.text, l.text)
		}
	}
	return out
}

// within reports whether all lines of a appear in b in the same order.
func within(a, b []string) bool {
	i := 0
	for _, l := range b {
		if i < len(a) && a[i] == l {
			i++
		}
	}
	return i == len(a)
}

// combine applies two separate changes to the same text. It is more willing than
// git's own merge: changes may touch, and two additions in the same place are
// both kept, a first. That is fine here, because a person reads the whole result
// before signing it. It gives up when both changes rewrite the same lines.
func combine(base, a, b []byte) ([]byte, bool) {
	lines := splitLines(base)
	x, y := hunks(lines, splitLines(a)), hunks(lines, splitLines(b))
	var out []string
	at := 0
	take := func(h hunk) {
		out = append(append(out, lines[at:h.from]...), h.text...)
		at = h.to
	}
	for len(x) > 0 || len(y) > 0 {
		switch {
		case len(y) == 0:
			take(x[0])
			x = x[1:]
		case len(x) == 0:
			take(y[0])
			y = y[1:]
		case x[0].from == y[0].from && x[0].to == y[0].to:
			h, g := x[0], y[0]
			switch {
			case h.from < h.to && (len(h.text) == 0) != (len(g.text) == 0):
				return nil, false // one removes what the other rewrites
			case within(g.text, h.text):
			case within(h.text, g.text):
				h = g
			case h.from == h.to:
				h.text = append(append([]string{}, h.text...), g.text...)
			default:
				return nil, false
			}
			take(h)
			x, y = x[1:], y[1:]
		case x[0].to <= y[0].from:
			take(x[0])
			x = x[1:]
		case y[0].to <= x[0].from:
			take(y[0])
			y = y[1:]
		default:
			return nil, false
		}
	}
	out = append(out, lines[at:]...)
	var s strings.Builder
	for i, l := range out {
		s.WriteString(l)
		if i < len(out)-1 && !strings.HasSuffix(l, "\n") {
			s.WriteString("\n")
		}
	}
	if s.Len() > maxFile {
		return nil, false
	}
	return []byte(s.String()), true
}
