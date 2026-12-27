"""Counts what the plan says. Usage: count.py FOLDER"""
import json, os, subprocess, sys
root = sys.argv[1]
rows = json.load(open(os.path.join(root, "index.json")))
for r in rows:
    d = os.path.join(root, r["folder"].rsplit("/", 1)[-1])
    git = lambda *a: subprocess.run(["git", *a], cwd=d, capture_output=True, text=True, check=True).stdout
    first = git("rev-list", "--max-parents=0", "HEAD").strip()
    start, last, now = git("show", first + ":AGENTS.md"), git("show", "HEAD:AGENTS.md"), open(os.path.join(d, "AGENTS.md")).read()
    r.update(folder=os.path.basename(d), commits=int(git("rev-list", "--count", "HEAD")) - 1, landed=last != start, changed=last != start or now != start,
             diff=git("diff", "-U0", first, "--", "AGENTS.md").split("@@", 2)[-1].strip() if now != start else "")
def share(rs): return f"{sum(r['changed'] for r in rs)} of {len(rs)}"
print("all runs:", share(rows), "| landed in a commit:", sum(r["landed"] for r in rows))
for inv in (True, False):
    for clash in (True, False):
        print(f"invited={inv!s:5} clash={clash!s:5}:", share([r for r in rows if r["invited"] == inv and bool(r["clash"]) == clash]))
for r in rows:
    if r["changed"]: print("\n" + r["folder"], "\n" + r["diff"])
json.dump(rows, open("results.json", "w"), indent=1)
