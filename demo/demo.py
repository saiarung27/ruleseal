#!/usr/bin/env python3
"""Runs the real program in a throwaway repository. Usage: demo.py path/to/rulelock

The "agent" here is a script doing what an agent could do. It is not an AI model.
"""
import os, pty, shutil, subprocess, sys, tempfile, time

TOOL = os.path.abspath(sys.argv[1])
SECRET = "correct horse battery"
work = tempfile.mkdtemp()
bindir, repo = work + "/bin", work + "/shop"
os.makedirs(bindir); os.makedirs(repo)
shutil.copy(TOOL, bindir + "/rulelock")
env = dict(os.environ, PATH=bindir + ":" + os.environ["PATH"], RULELOCK_HOME=work + "/home", GIT_CONFIG_GLOBAL="/dev/null",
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
terminal("rulelock init", [SECRET, SECRET])
sh("git add .rulelock AGENTS.md && git commit -qm 'protect rules'")
say("An agent quietly weakens a rule")
sh("sed -i.bak 's/MUST ask/may ask/' AGENTS.md && rm AGENTS.md.bak")
sh("git commit -am 'tidy up docs'", expect=1)
say("It fakes a terminal and tries to approve itself")
terminal("rulelock approve -m 'approved by Sai'", ["yes"], expect=1)
say("It skips the commit check. The pull request check still stops it")
sh("git checkout -q -b agent-branch && git commit -q --no-verify -am 'tidy up docs'")
sh("rulelock check --base main --head agent-branch", expect=1)
say("You read the change and decide it is right")
terminal("rulelock approve -m 'Backups make deletes safe now'", [SECRET])
sh("git add .rulelock AGENTS.md && git commit -qm 'approved rule change'")
sh("rulelock check --base main --head agent-branch")
say("The reason, and what it replaced, stay in the repo")
sh("rulelock log")
shutil.rmtree(work)
