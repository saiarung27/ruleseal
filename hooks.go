package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const hookMark = "# ruleseal hook"

// The first two can stop a commit. Git gives nobody a way to stop a rebase, a
// cherry-pick, a fast-forward merge or --no-verify, so the others run afterwards
// and put the approved rules back in the folder.
var hookNames = []string{"pre-commit", "pre-merge-commit", "post-commit", "post-merge", "post-rewrite", "post-checkout"}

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

func hookBody(name, q string) string {
	missing := "ruleseal is missing, so rule files cannot be checked. Reinstall it, or delete this hook."
	run, fail := q+" check --staged >&2 || exit 1", "exit 1" // a guard that silently stops working is worse than none
	switch {
	case name == "pre-commit":
		// Rule changes are taken out of an ordinary commit so that work goes
		// on. A merge has to stop instead, or the change would be lost.
		run = q + " check --staged --park >&2 || exit 1"
	case strings.HasPrefix(name, "post-"):
		run, fail = q+" after "+name+" \"$@\" >&2 </dev/null", ":"
	}
	return "#!/bin/sh\n" + hookMark + "\n" +
		"if [ ! -x " + q + " ]; then echo '" + missing + "' >&2; " + fail + "\nelse " + run + "\nfi\n" +
		"old=\"$0.before-ruleseal\"\nif [ -x \"$old\" ]; then exec \"$old\" \"$@\"; fi\nexit 0\n"
}

var hookProgram = regexp.MustCompile(`(?m)^if \[ ! -x (.+?) \]; then echo `)

// unedited reports whether a hook is exactly what this program wrote. If a
// person added lines to it, it is theirs now and is never replaced or deleted.
func unedited(name string, b []byte) bool {
	m := hookProgram.FindSubmatch(b)
	return m != nil && string(b) == hookBody(name, string(m[1]))
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// hooksReady reports, before anything is changed, a hook that installHooks could
// not put aside safely.
func hooksReady(root string) error {
	dir, used, err := hooksDirs(root)
	if err != nil || dir != used {
		return err
	}
	for _, h := range hookNames {
		p := filepath.Join(dir, h)
		b, err := os.ReadFile(p)
		if errors.Is(err, os.ErrNotExist) || err == nil && bytes.Contains(b, []byte(hookMark)) {
			continue
		}
		if err != nil {
			return err
		}
		if _, err := os.Lstat(p + ".before-ruleseal"); err == nil {
			return fmt.Errorf("your %s hook would be kept as %s.before-ruleseal, but that file already exists. Move it away, then try again", h, p)
		}
	}
	return nil
}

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
		fmt.Fprintf(w, "Your git hooks are managed in another folder (%s), so I left them alone.\nCommits are NOT checked until you add this line to its pre-commit hook:\n  ruleseal check --staged --park\nand this one to its post-commit, post-merge and post-rewrite hooks:\n  ruleseal after\n", visible(used))
		return nil
	}
	if err := hooksReady(root); err != nil {
		return err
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
		case err == nil && bytes.Contains(b, []byte(hookMark)) && !unedited(h, b):
			fmt.Fprintf(w, "You have edited the %s hook, so I left it as it is.\n", h)
			continue
		case err == nil && !unedited(h, b):
			if err := os.Rename(p, saved); err != nil { // keeps bytes and mode
				return err
			}
		}
		if err := writeAtomic(p, []byte(hookBody(h, shellQuote(filepath.ToSlash(exe)))), 0o755); err != nil {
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
	removed, restored := 0, 0
	for _, h := range hookNames {
		p := filepath.Join(dir, h)
		b, err := os.ReadFile(p)
		switch {
		case errors.Is(err, os.ErrNotExist): // someone deleted ours; theirs may still be put aside
		case err != nil:
			return err
		case !bytes.Contains(b, []byte(hookMark)):
			continue
		case !unedited(h, b):
			kept = append(kept, p)
			continue
		default:
			if err := os.Remove(p); err != nil {
				return err
			}
			removed++
		}
		if _, err := os.Lstat(p + ".before-ruleseal"); err == nil {
			if err := os.Rename(p+".before-ruleseal", p); err != nil {
				return err
			}
			restored++
		}
	}
	if dir != used {
		fmt.Printf("Your hooks are managed in %s. I did not touch that folder. If you added a ruleseal line there, remove it yourself.\n", visible(used))
	}
	if len(kept) > 0 {
		return fmt.Errorf("you have edited these hooks, so I left them alone; remove the ruleseal lines yourself:\n  %s", strings.Join(kept, "\n  "))
	}
	if removed == 0 {
		fmt.Println("No ruleseal commit check was installed here.")
	} else {
		fmt.Println("Commit check removed. Approvals stay in " + storeDir + "/.")
	}
	if restored > 0 {
		fmt.Printf("Your own %s restored.\n", map[bool]string{true: "hook is", false: "hooks are"}[restored == 1])
	}
	return nil
}
