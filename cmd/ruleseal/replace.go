package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// holdQueue waits for its turn to change the queue or the rule files in a
// folder. Many agents can work at once, in worktrees or even in one folder.
func holdQueue(root string) (release func(), err error) {
	dir, err := workDir(root)
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	for end := time.Now().Add(time.Minute); ; time.Sleep(20 * time.Millisecond) {
		// Some network disks have no locks. Work goes on there without one.
		if busy, _ := tryLock(f); !busy {
			return func() { f.Close() }, nil
		}
		if time.Now().After(end) {
			f.Close()
			return nil, errors.New("another ruleseal has been working in this repository for a minute; try again, or end it")
		}
	}
}

// workDir is inside .git, so an agent running "git add" never sees what is in it.
func workDir(root string) (string, error) {
	common, err := pinKey(root)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(common, "ruleseal")
	return dir, os.MkdirAll(dir, 0o755)
}

// contentAt reads one file from disk, whatever it is now.
func contentAt(full string) (Content, error) {
	fi, err := os.Lstat(full)
	if errors.Is(err, os.ErrNotExist) {
		return Content{Kind: kindDeleted}, nil
	}
	if err != nil {
		return Content{}, err
	}
	t := &Tree{root: filepath.Dir(full), disk: true, files: map[string]treeFile{
		filepath.Base(full): {symlink: fi.Mode()&os.ModeSymlink != 0}}}
	return t.Content(filepath.Base(full))
}

// patiently tries again while another program has the file open. On Windows an
// editor, a virus scanner or another ruleseal can be in the way for a moment.
func patiently(do func() error) error {
	for end := time.Now().Add(3 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if err := do(); err == nil || !inUse(err) || time.Now().After(end) {
			return err
		}
	}
}

func move(from, to string) error { return patiently(func() error { return os.Rename(from, to) }) }

func remove(name string) error { return patiently(func() error { return os.Remove(name) }) }

func same(a, b Content) bool { return a.Kind == b.Kind && a.Hash() == b.Hash() }

// replace puts text into a rule file that held seen when it was last read. An
// agent may save the file at this very moment. So the old file is moved aside
// rather than overwritten, and if it holds something else by now, save gets it.
func replace(root, p string, seen, to Content, save func(Content) error) error {
	full := filepath.Join(root, filepath.FromSlash(p))
	dir, err := workDir(root)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return err
	}
	aside, err := swap(dir, full, to)
	if err != nil { // .git can be on another disk, where files cannot be moved in one step
		if aside, err = swap(filepath.Dir(full), full, to); err != nil {
			return fmt.Errorf("cannot replace %s: %w", visible(p), err)
		}
	}
	for _, name := range aside {
		fi, err := os.Lstat(name)
		if err != nil {
			return err
		}
		old, err := contentAt(name)
		if err == nil && !same(old, seen) && !same(old, to) {
			err = save(old)
		}
		if err != nil {
			return errors.Join(err, move(name, full))
		}
		if fi.Mode().IsRegular() && old.Kind == kindFile && filepath.Dir(name) == dir {
			if err := watch(root, p, name, fi, old); err != nil {
				return err
			}
		} else if err := remove(name); err != nil {
			return err
		}
	}
	return nil
}

// swap makes full hold the given text and returns where the old file is now.
// When it fails, full is unchanged. New files are prepared in dir.
func swap(dir, full string, to Content) (aside []string, err error) {
	scratch, err := os.CreateTemp(dir, ".tmp-*") // makes the names below ours
	if err != nil {
		return nil, err
	}
	scratch.Close()
	defer os.Remove(scratch.Name())
	next := scratch.Name() + ".new"
	defer os.Remove(next)
	switch to.Kind {
	case kindDeleted:
	case kindSymlink:
		err = os.Symlink(filepath.FromSlash(string(to.Text)), next)
	default:
		text, mode := asOnDisk(full, to.Text)
		err = writeAtomic(next, text, mode)
	}
	if err != nil {
		return nil, err
	}
	if to.Kind != kindDeleted && exchange(next, full) == nil {
		old := scratch.Name() + ".old"
		return []string{old}, move(next, old)
	}
	// No such call here, or no old file. Move the old one away, then put the new
	// one where nothing is. If an agent was faster, move its file away as well.
	for n := 0; ; n++ {
		old := fmt.Sprintf("%s.old%d", scratch.Name(), n)
		if err = move(full, old); err == nil {
			aside = append(aside, old)
		} else if !errors.Is(err, os.ErrNotExist) {
			break
		}
		if to.Kind == kindDeleted {
			return aside, nil
		}
		if to.Kind == kindSymlink {
			err = os.Symlink(filepath.FromSlash(string(to.Text)), full)
		} else if err = patiently(func() error { return os.Link(next, full) }); err != nil && !errors.Is(err, os.ErrExist) {
			err = move(next, full) // this disk has no second names for files
		}
		if err == nil {
			return aside, nil
		}
		if !errors.Is(err, os.ErrExist) || n > 100 {
			break
		}
	}
	if len(aside) == 0 {
		return nil, err
	}
	if _, e := os.Lstat(full); errors.Is(e, os.ErrNotExist) && len(aside) == 1 {
		return nil, errors.Join(err, move(aside[0], full))
	}
	return aside, nil // the newest text is in full; the caller saves the others
}
