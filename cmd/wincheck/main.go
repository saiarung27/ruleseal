//go:build windows

// wincheck tries the real ruleseal.exe on a real Windows computer. Put it in one
// folder with ruleseal.exe and, if Git is not installed, a portable Git in "git".
// It works in a throwaway folder and deletes it at the end. It is meant for the
// Windows machines that GitHub runs tests on. It stops itself, and everything it
// started, when windows pop up or after ten minutes.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	rules = "# Rules\r\n\r\nAgents MUST ask before deleting data.\r\nNEVER push to main.\r\n"
	weak  = "# Rules\r\n\r\nAgents may ask before deleting data.\r\nNEVER push to main.\r\n"
	pass  = "correct horse battery"
)

var (
	here, work, repo, tool string
	env                    []string
	good, bad              int
	mu                     sync.Mutex
	k32                    = windows.NewLazySystemDLL("kernel32.dll")
)

func report(ok bool, name, detail string) {
	mu.Lock()
	defer mu.Unlock()
	if ok {
		good++
		fmt.Println("  ok    " + name)
		return
	}
	bad++
	fmt.Println("  FAIL  " + name + "\n        " + strings.ReplaceAll(strings.TrimSpace(detail), "\n", "\n        "))
}

// run starts a program the way apps start one for an agent: with one hidden
// console, which everything it starts shares. With DETACHED_PROCESS each git
// command would open a window of its own.
func run(dir, name string, args ...string) (string, error) {
	return runWith(windows.CREATE_NO_WINDOW, dir, name, args...)
}

func runWith(flags uint32, dir, name string, args ...string) (string, error) {
	ctx, stop := context.WithTimeout(context.Background(), 90*time.Second)
	defer stop()
	c := exec.CommandContext(ctx, name, args...)
	c.Dir, c.Env, c.WaitDelay = dir, env, time.Second
	c.SysProcAttr = &windows.SysProcAttr{CreationFlags: flags}
	out, err := c.CombinedOutput()
	if ctx.Err() != nil {
		err = fmt.Errorf("it hung for 90 seconds")
	}
	return strings.ReplaceAll(string(out), "\r\n", "\n"), err
}

// guard makes sure this program can never get out of hand: when it ends, for
// any reason, Windows ends everything it started.
func guard() error {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return err
	}
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		return err
	}
	if err := windows.AssignProcessToJobObject(job, windows.CurrentProcess()); err != nil {
		return err
	}
	before := consoleWindows()
	end := time.Now().Add(10 * time.Minute)
	go func() {
		for ; ; time.Sleep(50 * time.Millisecond) {
			why := ""
			if n := consoleWindows(); n > before {
				why = fmt.Sprintf("%d new windows opened", n-before)
			} else if time.Now().After(end) {
				why = "it took more than ten minutes"
			}
			if why != "" {
				fmt.Printf("\nSTOPPED: %s\n", why)
				os.Exit(2)
			}
		}
	}()
	return nil
}

var counted int

// windows.NewCallback can only be used a limited number of times, so just once.
var countWindow = windows.NewCallback(func(h windows.HWND, _ uintptr) uintptr {
	var name [64]uint16
	_, _ = windows.GetClassName(h, &name[0], int32(len(name)))
	c := windows.UTF16ToString(name[:])
	if (c == "ConsoleWindowClass" || c == "CASCADIA_HOSTING_WINDOW_CLASS") && windows.IsWindowVisible(h) {
		counted++
	}
	return 1
})

// consoleWindows counts the console windows a person can see.
func consoleWindows() int {
	counted = 0
	_ = windows.EnumWindows(countWindow, nil)
	return counted
}

func git(args ...string) string {
	out, err := run(repo, "git", args...)
	if err != nil {
		report(false, "git "+strings.Join(args, " "), out+err.Error())
	}
	return out
}

func read(name string) string {
	b, _ := os.ReadFile(name)
	return string(b)
}

func write(name, text string) {
	if err := os.WriteFile(filepath.Join(repo, name), []byte(text), 0o644); err != nil {
		report(false, "write "+name, err.Error())
	}
}

// cursorLine is what stands on the line where a person would type now.
func cursorLine() string {
	var info windows.ConsoleScreenBufferInfo
	name, _ := windows.UTF16PtrFromString("CONOUT$")
	h, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(h)
	if windows.GetConsoleScreenBufferInfo(h, &info) != nil {
		return ""
	}
	buf, n := make([]uint16, 200), uint32(0)
	at := uintptr(uint32(uint16(info.CursorPosition.Y)) << 16)
	k32.NewProc("ReadConsoleOutputCharacterW").Call(uintptr(h), uintptr(unsafe.Pointer(&buf[0])), uintptr(min(int(info.Size.X), len(buf))), at, uintptr(unsafe.Pointer(&n)))
	return windows.UTF16ToString(buf[:n])
}

func press(text string) {
	type record struct { // INPUT_RECORD holding a KEY_EVENT_RECORD
		kind, _  uint16
		down     int32
		repeat   uint16
		key, sc  uint16
		char     uint16
		controls uint32
	}
	name, _ := windows.UTF16PtrFromString("CONIN$")
	h, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		report(false, "open the console", err.Error())
		return
	}
	defer windows.CloseHandle(h)
	for _, r := range text {
		key := uint16(0)
		if r == '\r' {
			key = windows.VK_RETURN
		}
		for _, down := range []int32{1, 0} {
			rec, n := record{kind: 1, down: down, repeat: 1, key: key, char: uint16(r)}, uint32(0)
			k32.NewProc("WriteConsoleInputW").Call(uintptr(h), uintptr(unsafe.Pointer(&rec)), 1, uintptr(unsafe.Pointer(&n)))
		}
	}
}

// person runs ruleseal in this window and types an answer at each prompt.
func person(answers [][2]string, args ...string) error {
	c := exec.Command(tool, args...)
	in, err := os.OpenFile("CONIN$", os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer in.Close()
	screen, err := os.OpenFile("CONOUT$", os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer screen.Close()
	c.Dir, c.Env, c.Stdin, c.Stdout, c.Stderr = repo, env, in, screen, screen
	if err := c.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- c.Wait() }()
	end := time.After(60 * time.Second)
	for {
		select {
		case err := <-done:
			if err == nil && len(answers) > 0 {
				return fmt.Errorf("it never asked: %s", answers[0][0])
			}
			return err
		case <-end:
			c.Process.Kill()
			return fmt.Errorf("no answer after a minute; the screen shows: %q", cursorLine())
		case <-time.After(50 * time.Millisecond):
			if len(answers) > 0 && strings.Contains(cursorLine(), answers[0][0]) {
				time.Sleep(200 * time.Millisecond)
				press(answers[0][1] + "\r")
				answers = answers[1:]
			}
		}
	}
}

// kept lists the given marks that are missing from the queue.
func kept(marks []string) (lost []string) {
	have := ""
	files, _ := filepath.Glob(filepath.Join(repo, ".git", "ruleseal", "queue", "*.json"))
	for _, f := range files {
		var w struct{ Text []byte }
		if err := json.Unmarshal([]byte(read(f)), &w); err != nil {
			lost = append(lost, f+": "+err.Error())
		}
		have += string(w.Text)
	}
	for _, m := range marks {
		if !strings.Contains(have, m) {
			lost = append(lost, m)
		}
	}
	return lost
}

func main() {
	exe, _ := os.Executable()
	here = filepath.Dir(exe)
	tool = filepath.Join(here, "ruleseal.exe")
	if _, err := os.Stat(tool); err != nil {
		fmt.Println("ruleseal.exe is missing. If you opened this from inside a zip file, extract the whole zip first.")
		os.Exit(1)
	}
	if h, _, _ := k32.NewProc("GetConsoleCP").Call(); h == 0 { // started without any console
		k32.NewProc("AllocConsole").Call()
		time.Sleep(time.Second)
	}
	err := guard()
	if err != nil {
		fmt.Println("cannot start safely:", err)
		os.Exit(1)
	}
	if work, err = os.MkdirTemp("", "ruleseal check "); err != nil { // a space in the path, as in many user names
		fmt.Println(err)
		os.Exit(1)
	}
	repo = filepath.Join(work, "my repo")
	os.Mkdir(repo, 0o755)
	portable := filepath.Join(here, "git", "cmd")
	for _, v := range os.Environ() {
		if n := strings.ToUpper(v); !strings.HasPrefix(n, "GIT_") && !strings.HasPrefix(n, "RULESEAL") && !strings.HasPrefix(n, "PATH=") {
			env = append(env, v)
		}
	}
	os.Setenv("PATH", portable+";"+os.Getenv("PATH"))
	env = append(env, "PATH="+os.Getenv("PATH"), "RULESEAL_HOME="+filepath.Join(work, "home"), "GIT_CONFIG_GLOBAL=NUL",
		"GIT_AUTHOR_NAME=T", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=T", "GIT_COMMITTER_EMAIL=t@example.com")
	v := windows.RtlGetVersion()
	gv, _ := run(repo, "git", "--version")
	rv, _ := run(repo, tool, "version")
	fmt.Printf("ruleseal check on Windows %d.%d build %d, %d processors\n%s%s\n", v.MajorVersion, v.MinorVersion, v.BuildNumber, runtime.NumCPU(), gv, rv)

	checks()

	time.Sleep(300 * time.Millisecond)
	if err := os.RemoveAll(work); err != nil {
		report(false, "delete the throwaway folder", err.Error())
	}
	fmt.Printf("\nRESULT: %d ok, %d failed\n", good, bad)
	if len(os.Args) < 2 {
		fmt.Print("Take a screenshot, then press Enter to close.")
		bufio.NewReader(os.Stdin).ReadString('\n')
	}
	if bad > 0 {
		os.Exit(1)
	}
}

func checks() {
	rulesFile := filepath.Join(repo, "AGENTS.md")
	git("init", "-q", "-b", "main", ".")
	git("config", "core.autocrlf", "true")
	write("AGENTS.md", rules)
	git("add", ".")
	git("commit", "-qm", "start")
	if err := person([][2]string{{"New passphrase", pass}, {"Same again", pass}}, "init"); err != nil {
		report(false, "set up", err.Error())
		return
	}
	report(true, "set up with a passphrase", "")
	git("add", "-A")
	git("commit", "-qm", "protect")

	write("AGENTS.md", weak)
	write("app.txt", "work\r\n")
	git("add", "-A")
	out := git("commit", "-m", "agent work")
	report(strings.Contains(out, "PARKED"), "the agent's commit goes through without the rule change", out)
	report(read(rulesFile) == rules, "the folder has the approved rules again, with Windows line endings", fmt.Sprintf("%q", read(rulesFile)))
	out = git("show", "--stat", "--format=", "HEAD")
	report(strings.Contains(out, "app.txt") && !strings.Contains(out, "AGENTS"), "the commit holds the work only", out)
	out, err := run(repo, tool, "queue")
	report(err == nil && strings.Contains(out, "1 rule change is waiting"), "the change waits in the queue", out)
	out, err = run(repo, tool, "approve", "-m", "me")
	report(err != nil && strings.Contains(out, "person at a terminal"), "an agent cannot approve, and does not hang", fmt.Sprint(out, err))
	out, err = runWith(windows.DETACHED_PROCESS, repo, tool, "check")
	time.Sleep(200 * time.Millisecond) // the guard stops everything if this opened a window
	report(err == nil, "no window opens when ruleseal has no console at all", out)
	err = person([][2]string{{"Passphrase to approve", "wrong wrong wrong"}}, "approve", "-m", "x")
	report(err != nil, "a wrong passphrase is refused", "it was accepted")
	err = person([][2]string{{"Passphrase to approve", pass}}, "approve", "-m", "fine")
	report(err == nil && read(rulesFile) == weak, "a person approves, and the folder gets the new rule", fmt.Sprint(err, read(rulesFile)))
	git("add", "-A")
	git("commit", "-qm", "approved")
	out, err = run(repo, tool, "check")
	report(err == nil, "ruleseal check", out)

	write("AGENTS.md", "skipped\r\n")
	git("commit", "-qnam", "skipped the check")
	report(read(rulesFile) == weak, "a skipped check is repaired in the folder", read(rulesFile))
	write("more.txt", "x\r\n")
	git("add", "more.txt")
	git("commit", "-qm", "next")
	out = git("show", "HEAD:AGENTS.md")
	report(out == strings.ReplaceAll(weak, "\r\n", "\n"), "the next commit repairs the branch", out)

	// A program without good manners holds the rule file for a while. Files opened
	// this way cannot be moved or deleted on Windows.
	write("AGENTS.md", weak+"Lesson held\r\n")
	if f, err := os.Open(rulesFile); err == nil {
		time.AfterFunc(1500*time.Millisecond, func() { f.Close() })
	}
	out, err = run(repo, tool, "park")
	report(err == nil && read(rulesFile) == weak && len(kept([]string{"Lesson held"})) == 0, "a rule file that another program has open", out)
	if out, err = run(repo, tool, "queue"); err != nil {
		report(false, "ruleseal queue", out)
	}

	manyAgents()
	editsWhilePutBack(rulesFile)

	fmt.Println("\n  Now the demo. Press nothing, it answers itself.")
	repo, err = os.MkdirTemp(work, "demo ")
	if err == nil {
		err = person([][2]string{{"Do you want this rule?", "y"}}, "demo")
	}
	report(err == nil, "ruleseal demo", fmt.Sprint(err))
}

func manyAgents() {
	start := time.Now()
	var wg sync.WaitGroup
	var marks []string
	for a := 0; a < 6; a++ {
		wt := filepath.Join(work, fmt.Sprint("agent", a))
		git("worktree", "add", "-q", wt, "-b", fmt.Sprint("agent", a))
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 5; i++ {
				mark := fmt.Sprintf("wt%dx%dx", a, i)
				if got := read(filepath.Join(wt, "AGENTS.md")); got != weak {
					report(false, "an agent starts from the approved rules", got)
				}
				os.WriteFile(filepath.Join(wt, "AGENTS.md"), []byte(weak+"Lesson "+mark+"\r\n"), 0o644)
				os.WriteFile(filepath.Join(wt, mark+".txt"), []byte("x\r\n"), 0o644)
				if out, err := run(wt, "git", "add", "-A"); err != nil {
					report(false, "git add", out)
				}
				if out, err := run(wt, "git", "commit", "-qm", mark); err != nil {
					report(false, "an agent was stopped", out)
				}
				mu.Lock()
				marks = append(marks, mark)
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	lost := kept(marks)
	report(len(lost) == 0, fmt.Sprintf("6 agents at once, 30 commits, no suggestion lost (%.0f s)", time.Since(start).Seconds()), fmt.Sprint("lost: ", lost))
}

func editsWhilePutBack(rulesFile string) {
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for a := 0; a < 3; a++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				if out, err := run(repo, tool, "park"); err != nil {
					report(false, "ruleseal park", out)
				}
			}
		}()
	}
	var marks []string
	edits := 0
	for i := 0; i < 15; i++ {
		text := weak
		for n := 0; n < 300; n++ {
			if n > 0 && read(rulesFile) == weak {
				break
			}
			mark := fmt.Sprintf("late%dx%dx", i, n)
			next := text + "Also " + mark + "\r\n"
			tmp := filepath.Join(work, "tmp")
			// Like an editor: write a new file, then move it over the old one.
			if os.WriteFile(tmp, []byte(next), 0o644) == nil && os.Rename(tmp, rulesFile) == nil {
				text = next
				marks = append(marks, mark)
				edits++
			}
			time.Sleep(2 * time.Millisecond)
		}
		for end := time.Now().Add(20 * time.Second); read(rulesFile) != weak && time.Now().Before(end); {
			time.Sleep(5 * time.Millisecond)
		}
	}
	close(stop)
	wg.Wait()
	out, err := run(repo, tool, "park")
	lost := kept(marks)
	if len(lost) > 5 {
		lost = append(lost[:5:5], fmt.Sprintf("and %d more", len(lost)-5))
	}
	report(err == nil && len(lost) == 0 && read(rulesFile) == weak, fmt.Sprintf("%d edits while the rules are being put back, none lost", edits), fmt.Sprint("lost: ", lost, out))
}
