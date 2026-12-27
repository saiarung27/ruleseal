"""Records the real program and draws it as demo.gif. Usage: gif.py path/to/ruleseal out.gif

Every line of output comes from the program. Only the pauses and typing are staged.
Needs Pillow and a monospace font.
"""
import os, pty, subprocess, sys, tempfile, time
from PIL import Image, ImageDraw, ImageFont

TOOL, OUT = os.path.abspath(sys.argv[1]), sys.argv[2]
SECRET = "correct horse battery"
work = tempfile.mkdtemp(); repo, bindir = work + "/shop", work + "/bin"
os.makedirs(repo); os.makedirs(bindir); os.symlink(TOOL, bindir + "/ruleseal")
env = dict(os.environ, PATH=bindir + ":" + os.environ["PATH"], RULESEAL_HOME=work + "/home", GIT_CONFIG_GLOBAL="/dev/null", NO_COLOR="1",
           GIT_AUTHOR_NAME="Demo", GIT_AUTHOR_EMAIL="d@example.com", GIT_COMMITTER_NAME="Demo", GIT_COMMITTER_EMAIL="d@example.com")

def sh(cmd):
    r = subprocess.run(cmd, shell=True, cwd=repo, env=env, text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
    if r.returncode: sys.exit(f"{cmd}: {r.stdout}")
    return r.stdout

def tty(args, answers):
    pid, fd = pty.fork()
    if pid == 0: os.chdir(repo); os.execvpe(args[0], args, env)
    out, answers = b"", list(answers)
    while True:
        try: d = os.read(fd, 4096)
        except OSError: break
        if not d: break
        out += d
        if out.endswith((b": ", b"? ")) and answers: time.sleep(.05); os.write(fd, answers.pop(0).encode() + b"\n")
    if os.waitstatus_to_exitcode(os.waitpid(pid, 0)[1]): sys.exit(out.decode())
    import re; return re.sub(r"\x1b\[[0-9;]*m", "", out.decode()).replace("\r", "")

sh("git init -q -b main . && printf '# Rules\\n\\nAgents MUST ask before deleting data.\\nNEVER push to main.\\n' > AGENTS.md && git add . && git commit -qm start")
tty(["ruleseal", "init"], [SECRET, SECRET]); sh("git add -A && git commit -qm protect")
sh("sed -i.bak 's/MUST ask/may ask/' AGENTS.md && rm AGENTS.md.bak && echo 'print(1)' > app.py && git add -A")
parked = sh("git commit -qm 'add app, tidy up docs'").split("\n\nAgent:")[0].strip().splitlines()
kept = sh("grep ask AGENTS.md").strip()
queue = [l for l in sh("ruleseal queue").splitlines() if l.strip()]
queue = queue[:queue.index(next(l for l in queue if l.startswith("To approve all")))]
approved = [l for l in tty(["ruleseal", "approve", "-m", "Backups make deletes safe now"], [SECRET]).splitlines() if l.startswith("Approved")]

W, H, PAD, LH = 900, 350, 24, 28
font = next(ImageFont.truetype(f, 20) for f in ("/usr/share/fonts/truetype/dejavu/DejaVuSansMono.ttf", "/System/Library/Fonts/Menlo.ttc") if os.path.exists(f))
big = ImageFont.truetype(font.path, 30)
BG, FG, DIM, RED, GREEN, GOLD = "#12161c", "#d7dde5", "#8b95a3", "#ff8a80", "#8fd694", "#f2c14e"
frames, times = [], []

def color(l):
    t = l.strip()
    if t.startswith("PARKED"): return GOLD
    if t.startswith("Look closely"): return GOLD
    if l.startswith("  - ") and not l.startswith("  - AGENTS"): return RED
    if l.startswith("  + "): return GREEN
    if t.startswith(("Approved", "$")): return GREEN if t.startswith("Approved") else FG
    return FG if t.startswith("#!") else "#c3cad4"

def frame(clock, lines, ms, note=""):
    im = Image.new("RGB", (W, H), BG); d = ImageDraw.Draw(im)
    d.text((PAD, 20), clock, font=big, fill=GOLD); d.text((PAD + 130, 29), note, font=font, fill=DIM)
    for i, l in enumerate(lines): d.text((PAD, 74 + i * LH), l, font=font, fill=color(l))
    frames.append(im); times.append(ms)

def typed(clock, note, before, cmd, after, hold):
    for n in range(0, len(cmd) + 1, 5): frame(clock, before + ["$ " + cmd[:n] + "_"], 70, note)
    frame(clock, before + ["$ " + cmd], 350, note); frame(clock, before + ["$ " + cmd] + after, hold, note)

def wrap(ls): return [p for l in ls for p in ([l] if len(l) <= 70 else [l[:l.rfind(" ", 0, 70)], "  " + l[l.rfind(" ", 0, 70) + 1:]])]

typed("2:07", "your agent is working, you are asleep", [], "git commit -m 'add app, tidy up docs'", wrap(parked), 5200)
typed("2:08", "the next session still reads your rule", [], "grep ask AGENTS.md", [kept], 2300)
typed("8:30", "good morning", [], "ruleseal queue", wrap(queue), 4800)
typed("8:31", "your decision, one passphrase", [], "ruleseal approve", ["Passphrase to approve (or Ctrl+C to refuse):"] + approved, 2600)
end = Image.new("RGB", (W, H), BG); d = ImageDraw.Draw(end)
for y, text, f, c in ((95, "Your agent can work all night.", big, FG), (140, "It can't rewrite its own orders", big, GOLD), (180, "while you sleep.", big, GOLD), (255, "ruleseal: free, local, no account", font, DIM)):
    d.text(((W - d.textlength(text, font=f)) / 2, y), text, font=f, fill=c)
frames.append(end); times.append(2600)
frames[0].save(OUT, save_all=True, append_images=frames[1:], duration=times, loop=0)
print(f"{sum(times) / 1000:.1f} seconds, {len(frames)} frames, {os.path.getsize(OUT) // 1024} KB")
keep = [i for i, t in enumerate(times) if t > 2000]
sheet = Image.new("RGB", (W, H * len(keep)))
for k, i in enumerate(keep): sheet.paste(frames[i], (0, k * H))
if len(sys.argv) > 3: sheet.save(sys.argv[3])
