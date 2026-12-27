package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// A pin remembers which approver list this clone started with. Pins live in the
// person's own folder, so nothing in the repository can change them.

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
