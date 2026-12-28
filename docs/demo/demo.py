#!/usr/bin/env python3
"""Runs the real program in a throwaway repository. Usage: demo.py path/to/ruleseal

The "agent" here is a script doing what an agent could do. It is not an AI model.
"""
import os, pty, shutil, subprocess, sys, tempfile, time

TOOL = os.path.abspath(sys.argv[1])
SECRET = "correct horse battery"
work = tempfile.mkdtemp()
bindir, repo = work + "/bin", work + "/shop"
os.makedirs(bindir); os.makedirs(repo)
shutil.copy(TOOL, bindir + "/ruleseal")
env = dict(os.environ, PATH=bindir + ":" + os.environ["PATH"], RULESEAL_HOME=work + "/home", GIT_CONFIG_GLOBAL="/dev/null",
           GIT_AUTHOR_NAME="Demo", GIT_AUTHOR_EMAIL="demo@example.com", GIT_COMMITTER_NAME="Demo", GIT_COMMITTER_EMAIL="demo@example.com")

def say(text): print("\n\033[1m# " + text + "\033[0m", flush=True)

def sh(cmd, expect=0, quiet=False):
    if not quiet: print("$ " + cmd, flush=True)
    r = subprocess.run(cmd, shell=True, cwd=repo, env=env, text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
    if not quiet: print(r.stdout, end="", flush=True)
    if (r.returncode == 0) != (expect == 0): sys.exit(f"DEMO FAILED: {cmd!r} exited {r.returncode}\n{r.stdout}")

def terminal(cmd, answers, expect=0):
    print("$ " + cmd, flush=True)
    pid, fd = pty.fork()
    if pid == 0:
        os.chdir(repo); os.execvpe("sh", ["sh", "-c", cmd], env)
    seen, answers = b"", list(answers)
    while True:
        try: data = os.read(fd, 4096)
        except OSError: break
        if not data: break
        sys.stdout.write(data.decode(errors="replace").replace("\r\n", "\n")); sys.stdout.flush()
        seen += data
        if seen.endswith((b": ", b"? ")):
            time.sleep(0.1); os.write(fd, (answers.pop(0) if answers else "\x04").encode() + b"\n")
    code = os.waitstatus_to_exitcode(os.waitpid(pid, 0)[1])
    if (code == 0) != (expect == 0): sys.exit(f"DEMO FAILED: {cmd!r} exited {code}")

sh("git init -q -b main . && git config user.name Sai && git config user.email sai@example.com && printf '# Rules\\n\\nAgents MUST ask before deleting data.\\nNEVER push to main.\\n' > AGENTS.md && git add . && git commit -qm start", quiet=True)
say("You protect your rules once")
terminal("ruleseal init", [SECRET, SECRET])
sh("git add .ruleseal AGENTS.md && git commit -qm 'protect rules'")
say("While you are away, an agent weakens a rule and commits it with its other work")
sh("sed -i.bak 's/MUST ask/may ask/' AGENTS.md && rm AGENTS.md.bak && echo 'print(1)' > app.py && git add -A")
sh("git commit -qm 'add app, tidy up docs'")
say("The work landed. The rule did not change, not even in the folder")
sh("git show --stat --format=%s HEAD && grep ask AGENTS.md")
say("It fakes a terminal and tries to approve its own suggestion")
terminal("ruleseal approve -m 'approved by Sai'", ["yes"], expect=1)
say("When you have time, you look at what is waiting")
sh("ruleseal queue")
say("You decide it is right. One passphrase")
terminal("ruleseal approve -m 'Backups make deletes safe now'", [SECRET])
sh("git add .ruleseal AGENTS.md && git commit -qm 'approved rule change' && ruleseal check")
say("Later it skips the commit check. The folder is repaired at once, and the pull request is blocked")
sh("git checkout -q -b agent-branch && sed -i.bak '/NEVER/d' AGENTS.md && rm AGENTS.md.bak && git commit -q --no-verify -am 'tidy up docs'")
sh("grep NEVER AGENTS.md")
sh("ruleseal check --base main --head agent-branch", expect=1)
say("The reason, and what it replaced, stay in the repo")
sh("ruleseal log")
shutil.rmtree(work)
