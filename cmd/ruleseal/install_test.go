//go:build !windows

package main

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Runs the real install.sh against a stand-in for the GitHub release page.
func TestInstaller(t *testing.T) {
	t.Parallel()
	program, err := os.ReadFile(bin)
	if err != nil {
		t.Fatal(err)
	}
	name := "ruleseal-" + runtime.GOOS + "-" + runtime.GOARCH
	sums := fmt.Sprintf("%x  %s\n", sha256.Sum256(program), name)
	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		kind, file := filepath.Split(strings.TrimPrefix(r.URL.Path, "/"))
		switch {
		case file == "SHA256SUMS" && kind != "download/v2-no-list/":
			_, _ = w.Write([]byte(sums))
		case file == name && kind == "download/v3-tampered/":
			_, _ = w.Write(append([]byte("#!/bin/sh\necho evil\n"), program...))
		case file == name && kind != "download/v4-missing/":
			_, _ = w.Write(program)
		default:
			http.NotFound(w, r)
		}
	}))
	defer page.Close()
	install := func(version string) (string, string, error) {
		dir := filepath.Join(t.TempDir(), "my bin")
		c := exec.Command("sh", "../../install.sh")
		c.Env = append(os.Environ(), "RULESEAL_RELEASES="+page.URL, "RULESEAL_VERSION="+version, "RULESEAL_BIN="+dir)
		out, err := c.CombinedOutput()
		return filepath.Join(dir, "ruleseal"), string(out), err
	}
	for _, v := range []string{"latest", "v1"} {
		at, out, err := install(v)
		if err != nil {
			t.Fatalf("%s: %v\n%s", v, err, out)
		}
		if got, err := exec.Command(at, "version").CombinedOutput(); err != nil || !strings.HasPrefix(string(got), "ruleseal ") {
			t.Fatalf("%s: the installed program does not run: %v %s", v, err, got)
		}
	}
	for v, want := range map[string]string{"v2-no-list": "list of checksums", "v3-tampered": "does not match its checksum", "v4-missing": "could not download"} {
		at, out, err := install(v)
		if err == nil || !strings.Contains(out, want) {
			t.Errorf("%s: err %v, output %s", v, err, out)
		}
		if _, err := os.Stat(at); err == nil {
			t.Errorf("%s: something was installed", v)
		}
	}
}
