//go:build !windows

package main

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

// These run a few examples with the ordinary tests. To search for new ones:
//
//	go test -fuzz FuzzSignature -fuzztime 1m ./cmd/ruleseal

func testSigner(f *testing.F) ssh.Signer {
	s, err := ssh.NewSignerFromKey(ed25519.NewKeyFromSeed(bytes.Repeat([]byte{7}, 32)))
	if err != nil {
		f.Fatal(err)
	}
	return s
}

// Nobody has the key here, so only the one signature we made may ever pass,
// with nothing else in the file. Only where its lines end may differ.
func FuzzSignature(f *testing.F) {
	msg := []byte("approve this")
	sig, err := signMessage(testSigner(f), msg)
	if err != nil {
		f.Fatal(err)
	}
	f.Add(msg, sig)
	f.Add([]byte("approve that"), sig)
	f.Add(msg, append([]byte(" "), sig...))
	f.Add(msg, bytes.ReplaceAll(sig, []byte("\n"), []byte("\r\n")))
	f.Add(msg, []byte("-----BEGIN SSH SIGNATURE-----\n-----END SSH SIGNATURE-----\n"))
	f.Fuzz(func(t *testing.T, m, s []byte) {
		if _, err := verifyMessage(m, s); err == nil && !(bytes.Equal(m, msg) && noSpace(s) == noSpace(sig)) {
			t.Fatalf("accepted a signature nobody made: %q %q", m, s)
		}
	})
}

// An approval that is accepted must say the same thing to every reader.
func FuzzApproval(f *testing.F) {
	h := strings.Repeat("a", 64)
	f.Add([]byte(`{"version":1,"path":"AGENTS.md","kind":"file","sha256":"` + h + `","time":"2026-12-27T10:00:00Z"}`))
	f.Add([]byte(`{"version":1,"path":"a","path":"b","kind":"deleted","time":"2026-12-27T10:00:00Z"}`))
	f.Add([]byte(`{"version":1,"PATH":"a","kind":"deleted","time":"2026-12-27T10:00:00Z"}`))
	f.Add([]byte(`{} {}`))
	f.Add([]byte(`[[[[`))
	f.Fuzz(func(t *testing.T, b []byte) {
		a, err := parseApproval(b)
		if err != nil {
			return
		}
		again, err := json.Marshal(a)
		if err != nil {
			t.Fatal(err)
		}
		c, err := parseApproval(again)
		if err != nil || !reflect.DeepEqual(a, c) {
			t.Fatalf("%q reads as %+v, and written again as %+v (%v)", b, a, c, err)
		}
	})
}

// Two suggestions are only combined when every line that either added is there.
func FuzzCombine(f *testing.F) {
	f.Add([]byte("a\nb\nc\n"), []byte("a\nx\nb\nc\n"), []byte("a\nb\nc\ny\n"))
	f.Add([]byte("a\nb\n"), []byte("a\n"), []byte("a\nB\n"))
	f.Add([]byte("a"), []byte("a\nb"), []byte("c\na"))
	f.Add([]byte(""), []byte("x"), []byte("y"))
	f.Fuzz(func(t *testing.T, base, a, b []byte) {
		if len(base)+len(a)+len(b) > 4000 {
			return
		}
		out, ok := combine(base, a, b)
		if !ok {
			return
		}
		has := map[string]bool{}
		for _, l := range splitLines(out) {
			has[strings.TrimSuffix(l, "\n")] = true
		}
		for _, side := range [][]byte{a, b} {
			for _, h := range hunks(splitLines(base), splitLines(side)) {
				for _, l := range h.text {
					if !has[strings.TrimSuffix(l, "\n")] {
						t.Fatalf("lost %q: base %q, a %q, b %q, result %q", l, base, a, b, out)
					}
				}
			}
		}
	})
}

// A person must see that something changed, and a rule file must not be able to
// send commands to their terminal.
func FuzzDiff(f *testing.F) {
	f.Add([]byte("Agents MUST ask.\n"), []byte("Agents may ask.\n"))
	f.Add([]byte("a\n"), []byte("a"))
	f.Add([]byte("a\n"), []byte("a \n"))
	f.Add([]byte("a\n"), []byte("\x1b[2Ja\r\n"))
	f.Add([]byte("a\n"), []byte("a\u200b\n"))
	f.Fuzz(func(t *testing.T, old, now []byte) {
		if len(old)+len(now) > 4000 {
			return
		}
		var w bytes.Buffer
		renderDiff(&w, old, now, style{})
		changed := false
		for _, l := range strings.Split(w.String(), "\n") {
			changed = changed || strings.HasPrefix(strings.TrimSpace(l), "+") || strings.HasPrefix(strings.TrimSpace(l), "-")
		}
		if !changed && !bytes.Equal(old, now) {
			t.Fatalf("%q became %q, and the person sees no change:\n%s", old, now, w.String())
		}
		for _, r := range w.String() {
			if r != '\n' && (r < ' ' || r >= 0x7f && r < 0xa0 || r >= 0x202a && r <= 0x202e || r >= 0x2066 && r <= 0x2069) {
				t.Fatalf("%U reached the terminal: %q", r, w.String())
			}
		}
	})
}
