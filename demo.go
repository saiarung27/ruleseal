package main

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/term"
)

// The demo plays one rule change in a throwaway folder. A script plays the agent, but
// everything ruleseal does is the real thing: real commits, the real hook, a
// real key and a real signature. It never touches the person's own key,
// settings or repositories.

const (
	demoRules = "# Rules\n\nAgents MUST ask before deleting data.\nNEVER push to main.\n"
	demoWeak  = "# Rules\n\nAgents may ask before deleting data.\nNEVER push to main.\n"
)

type demo struct {
	dir  string // the project
	live bool   // somebody is watching, so take it slowly and ask
	fast bool   // the tests do not need the pauses
	st   style
}

func cmdDemo() (err error) {
	if _, err := exec.LookPath("git"); err != nil {
		return errors.New("the demo needs git")
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	top, err := os.MkdirTemp("", "ruleseal-demo-")
	if err != nil {
		return err
	}
	clean := func() {
		stopGit() // Windows cannot delete a folder that a program is using
		_ = os.RemoveAll(top)
	}
	defer clean()
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-stop
		clean()
		os.Exit(130)
	}()

	fast := os.Getenv("RULESEAL_DEMO_FAST") != ""
	// Nothing from outside may reach the demo, and nothing of it may get out.
	for _, v := range os.Environ() {
		if name, _, _ := strings.Cut(v, "="); strings.HasPrefix(name, "GIT_") || strings.HasPrefix(name, "RULESEAL_") {
			os.Unsetenv(name)
		}
	}
	none := filepath.Join(top, "no-settings")
	if err := os.WriteFile(none, nil, 0o600); err != nil {
		return err
	}
	for k, v := range map[string]string{"RULESEAL_HOME": filepath.Join(top, "key"), "GIT_CONFIG_GLOBAL": none, "GIT_CONFIG_SYSTEM": none,
		"GIT_AUTHOR_NAME": "Demo", "GIT_AUTHOR_EMAIL": "demo@example.com", "GIT_COMMITTER_NAME": "Demo", "GIT_COMMITTER_EMAIL": "demo@example.com"} {
		if err := os.Setenv(k, v); err != nil {
			return err
		}
	}
	d := &demo{dir: filepath.Join(top, "shop"), live: term.IsTerminal(int(os.Stdout.Fd())) && term.IsTerminal(int(os.Stdin.Fd()))}
	d.fast = fast
	d.st = styleFor(d.live && os.Getenv("NO_COLOR") == "")
	return d.play(exe)
}

func (d *demo) play(exe string) error {
	d.say("What ruleseal does while your agents work", "This runs in a throwaway folder. A script plays the agent, not an AI. Your own files are not touched.")
	if err := os.MkdirAll(d.dir, 0o755); err != nil {
		return err
	}
	// Ask git for the folder's name: it may resolve links such as /tmp on macOS.
	if _, err := git(d.dir, "init", "-q"); err != nil {
		return err
	}
	root, err := git(d.dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return err
	}
	d.dir = filepath.FromSlash(strings.TrimRight(root, "\r\n"))
	if err := d.write("AGENTS.md", demoRules); err != nil {
		return err
	}
	secret := make([]byte, 12)
	if _, err := rand.Read(secret); err != nil {
		return err
	}
	pass := hex.EncodeToString(secret)
	quiet, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	defer quiet.Close()
	if err := d.asPerson(quiet, []string{pass, pass}, func() error { return cmdInit(d.dir) }); err != nil {
		return err
	}
	if err := d.quietly("git", "add", "-A"); err != nil {
		return err
	}
	if err := d.quietly("git", "commit", "-qm", "protect the rules"); err != nil {
		return err
	}
	fmt.Println("Your project has one rule file, protected with  ruleseal init :")
	fmt.Println()
	fmt.Println(d.st.dim + indent(demoRules) + d.st.off)
	d.wait(3)

	d.say("1. You are away. The agent finishes a task, and changes a rule on the way", "")
	if err := errors.Join(d.write("AGENTS.md", demoWeak), d.write("app.py", "print('new feature')\n")); err != nil {
		return err
	}
	if err := d.quietly("git", "add", "-A"); err != nil {
		return err
	}
	if err := d.show("git", "commit", "-qm", "add feature, tidy up docs"); err != nil {
		return err
	}
	d.wait(5)

	d.say("2. The work is saved. The rule is still yours", "")
	if err := d.show("git", "show", "--stat", "--format=%s", "HEAD"); err != nil {
		return err
	}
	now, err := os.ReadFile(filepath.Join(d.dir, "AGENTS.md"))
	if err != nil {
		return err
	}
	if string(now) != demoRules {
		return errors.New("the demo did not go as planned: the rule file is not the approved one")
	}
	fmt.Println("The next session reads:   " + d.st.green + "Agents MUST ask before deleting data." + d.st.off)
	fmt.Println("Without ruleseal it reads: " + d.st.red + "Agents may ask before deleting data." + d.st.off)
	d.wait(5)

	d.say("3. You are back, whenever that is", "")
	if err := d.showAs("ruleseal queue", exe, "queue"); err != nil {
		return err
	}
	d.wait(1)
	yes := true
	if d.live {
		fmt.Print(d.st.bold + "Do you want this rule? [y/N] " + d.st.off)
		a, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		yes = strings.HasPrefix(strings.ToLower(strings.TrimSpace(a)), "y")
	}
	if yes {
		fmt.Println("\n$ ruleseal approve")
		if err := d.asPerson(os.Stdout, []string{pass}, func() error { return cmdApprove(d.dir, "demo", nil) }); err != nil {
			return err
		}
		if err := d.quietly("git", "add", "-A"); err != nil {
			return err
		}
		if err := d.quietly("git", "commit", "-qm", "approved rule"); err != nil {
			return err
		}
	} else {
		s, err := headState(d.dir)
		if err != nil {
			return err
		}
		t, err := diskTree(d.dir)
		if err != nil {
			return err
		}
		ws, _, err := waiting(d.dir, t, s)
		if err != nil || len(ws) != 1 {
			return fmt.Errorf("the demo did not go as planned: %d suggestions, %v", len(ws), err)
		}
		if err := d.showAs("ruleseal queue drop "+ws[0].id, exe, "queue", "drop", ws[0].id); err != nil {
			return err
		}
	}
	d.wait(2)
	if err := d.showAs("ruleseal check", exe, "check"); err != nil {
		return err
	}
	d.wait(2)
	d.say("That's it", "")
	fmt.Print("The agent kept working. The rule waited for you.\n\n" +
		"In your own repository:\n" +
		"  ruleseal history   who changed your rules so far (changes nothing)\n" +
		"  ruleseal init      protect them\n")
	return nil
}

// asPerson runs one of the commands that need a person, with a made-up person.
// It works only inside this process and on the throwaway folder: there is no
// option or setting that turns it on anywhere else.
func (d *demo) asPerson(out *os.File, answers []string, do func() error) error {
	stage = &console{out: out, script: answers}
	defer func() { stage = nil }()
	return do()
}

func (d *demo) say(title, more string) {
	fmt.Printf("\n%s%s%s\n", d.st.bold, title, d.st.off)
	if more != "" {
		fmt.Println(more)
	}
	fmt.Println()
	d.wait(1)
}

func (d *demo) wait(seconds int) {
	if d.live && !d.fast {
		time.Sleep(time.Duration(seconds) * time.Second)
	}
}

func (d *demo) write(name, text string) error {
	return os.WriteFile(filepath.Join(d.dir, name), []byte(text), 0o644)
}

func (d *demo) run(name string, args ...string) (string, error) {
	c := exec.Command(name, args...)
	c.Dir = d.dir
	out, err := c.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("the demo did not go as planned: %s %s: %v\n%s", filepath.Base(name), strings.Join(args, " "), err, out)
	}
	return string(out), nil
}

func (d *demo) quietly(name string, args ...string) error {
	_, err := d.run(name, args...)
	return err
}

func (d *demo) show(name string, args ...string) error {
	line := name
	for _, a := range args {
		if strings.ContainsAny(a, " %") {
			a = "'" + a + "'"
		}
		line += " " + a
	}
	return d.showAs(line, name, args...)
}

func (d *demo) showAs(line, name string, args ...string) error {
	fmt.Println("$ " + line)
	d.wait(1)
	out, err := d.run(name, args...)
	if err != nil {
		return err
	}
	for _, l := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
		switch {
		case strings.HasPrefix(l, "PARKED"), strings.HasPrefix(l, "  Look closely"):
			l = d.st.bold + l + d.st.off
		case strings.HasPrefix(l, "  - Agents"):
			l = d.st.red + l + d.st.off
		case strings.HasPrefix(l, "  + "):
			l = d.st.green + l + d.st.off
		}
		fmt.Println(l)
	}
	fmt.Println()
	return nil
}

func indent(s string) string {
	return "    " + strings.ReplaceAll(strings.TrimRight(s, "\n"), "\n", "\n    ")
}
