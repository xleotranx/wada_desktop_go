"""Seed a throwaway Wada data folder with many folders, chats and messages,
to see how the window holds up with them. `make demo` seeds a temporary folder
and runs the app on it.

Usage: python3 -I scripts/seed.py [--heavy] ROOT

--heavy adds what real use accumulates and the plain seed leaves out: session
change baselines (12 files of 64 KB per chat), image attachments (one
5120 x 2880 screenshot in the longest chat, 1600 x 1000 images in every fourth
chat), 100 KB tool outputs, and a 200 MB project of 5,000 files in the first
folder.

Writes project folders, Wada's settings database, and PiG durable SQLite
conversations (pig/durable.sqlite). Run with WADA_DATA_DIR=ROOT/data. The
embedded SDK reads these conversations without an agent executable or a model
request.
"""

import base64
import json
import os
import random
import sqlite3
import struct
import subprocess
import sys
import time
import uuid
import zlib

args = sys.argv[1:]
heavy = "--heavy" in args
args = [a for a in args if a != "--heavy"]
if len(args) != 1:
    sys.exit("usage: seed.py [--heavy] ROOT")
root = os.path.abspath(args[0])
repo = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
projects = os.path.join(root, "projects")
data = os.path.join(root, "data")
pig_dir = os.path.join(data, "pig")
for d in (projects, pig_dir, data):
    os.makedirs(d, exist_ok=True)

rng = random.Random(7)
now_ms = int(time.time() * 1000)

# Twelve folders with a falling number of chats; one long name.
FOLDERS = [
    ("wada_desktop_go", 14), ("onevra", 9), ("billing-service", 7), ("mobile-app", 6),
    ("infra", 5), ("design-system", 4), ("data-pipeline", 3), ("docs-site", 3),
    ("a-folder-with-a-really-quite-long-name", 2), ("scratch", 2), ("cli", 1), ("empty-project", 0),
]

TOPICS = [
    "Fix the flaky parser test", "Add a --verbose flag", "Why does the build fail on CI?",
    "Refactor the settings store", "Explain the kernel scopes", "Speed up the transcript",
    "Write tests for the workspace record", "Rename the sessions plugin", "Review the tab strip",
    "Port the sidebar search to All chats", "Add dark mode tokens", "Investigate the memory spike",
    "Draft release notes for 0.3", "Update the agent integration", "Clean up unused helpers",
    "Make the composer keep its focus", "Add a retry button to failed steps",
    "Find where the tooltip flickers", "Document the agent contract", "Bump dependencies",
]

PARAGRAPHS = [
    "I looked through the code paths involved. The problem comes from the order in which the "
    "listeners run: the second one reads state the first has not written yet.",
    "Here is what I changed:\n\n- moved the read after the write\n- added a test that fails "
    "without the fix\n- kept the public API as it was",
    "The cause is a stale cache. Each frame rebuilds the list, but the cache key ignores the "
    "query, so a new search shows the old rows until something else invalidates it.",
    "```go\nfunc (p *Plugin) layout() []item {\n\tif p.stale || p.query != p.lastQuery {\n"
    "\t\tp.rows, p.lastQuery, p.stale = p.items(), p.query, false\n\t}\n\treturn p.rows\n}\n```",
    "| Case | Before | After |\n|---|---:|---:|\n| empty | 236 µs | 144 µs |\n| long | 862 µs | 398 µs |",
    "That should be all. Run `make check` to confirm; it passes here. Let me know if you want the "
    "same change in the other plugins too.",
    "> Note: the backend never retries a mutation, so a failed rename is reported and the user "
    "decides what to do next.",
    "## Summary\n\nThe fix is small, but the test around it is the important part: it pins the "
    "ordering so this can't come back quietly.",
]

USER_LINES = [
    "can you look at this?", "ok, go ahead", "what about the dark theme?", "run the tests again",
    "that looks wrong, the count is off by one", "great, now the docs", "why is it slow?",
    "show me the diff", "keep the old behaviour for drafts", "commit it",
]


hrng = random.Random(11)  # --heavy draws from its own generator, so the plain seed stays as it was

WORDS = ("func return if err != nil { } p.rows ctx kernel.Go state := range for _, item "
         "ui.Column(c).Children(func() string int64 append(out, len( strings.TrimSpace defer "
         "// a comment on the next line, which explains why").split()


def code_text(size):
    """Source-like text of about size bytes."""
    out, n = [], 0
    while n < size:
        line = "\t" * hrng.randint(0, 3) + " ".join(hrng.choice(WORDS) for _ in range(hrng.randint(3, 12)))
        out.append(line)
        n += len(line) + 1
    return "\n".join(out)[:size]


def png(width, height):
    """An RGB PNG that looks like a window: a title bar, a sidebar and text lines."""
    def chunk(kind, data):
        return struct.pack(">I", len(data)) + kind + data + struct.pack(">I", zlib.crc32(kind + data) & 0xffffffff)
    bar = b"\xe8\xe8\xec" * width
    side = int(width * .2)
    plain = b"\xf4\xf4\xf6" * side + b"\xff\xff\xff" * (width - side)
    lines = [b"\xf4\xf4\xf6" * side + b"\xff\xff\xff" * 40 + b"\x30\x30\x38" * w + b"\xff\xff\xff" * (width - side - 40 - w)
             for w in (int((width - side - 80) * f) for f in (.9, .7, .82, .4, .66))]
    rows = []
    for y in range(height):
        if y < 56:
            row = bar
        elif y % 36 < 14:
            row = lines[(y // 36) % len(lines)]
        else:
            row = plain
        rows.append(b"\x00" + row)
    data = zlib.compress(b"".join(rows), 6)
    return (b"\x89PNG\r\n\x1a\n" + chunk(b"IHDR", struct.pack(">IIBBBBB", width, height, 8, 2, 0, 0, 0)) +
            chunk(b"IDAT", data) + chunk(b"IEND", b""))


def b64(data):
    return base64.b64encode(data).decode()


def entry_id():
    return uuid.uuid4().hex[:8]


def build_session(cwd, title, turns, updated_ms, image=None):
    sid = str(uuid.uuid4())
    messages = []
    tokens = 4000
    for t in range(turns):
        ts = updated_ms - (turns - t) * 60000
        text = title if t == 0 else rng.choice(USER_LINES)
        user_msg = {"role": "user", "text": text, "timestampMs": ts}
        if t == 0 and image:
            user_msg["imageMime"] = "image/png"
            user_msg["imageData"] = b64(image)
        messages.append(user_msg)

        thinking = "Let me check the relevant files first." if rng.random() < 0.3 else ""
        tool_calls = []
        tool_results = []
        for _ in range(rng.choice([0, 0, 1, 2, 3])):
            call = "call_" + entry_id()
            kind = rng.choice(["bash", "read", "edit", "grep"])
            call_args = {"command": rng.choice(["go test ./...", "make check", "git status", "rg Sidebar internal/"])} \
                if kind == "bash" else {"path": rng.choice(["internal/plugins/tabs/strip.go", "main.go", "docs/design/shell-and-plugins.md"])}
            tool_calls.append({"id": call, "name": kind, "arguments": call_args})
            out = "ok  \twada-desktop-go/internal/plugins/tabs\t0.41s\nPASS" if kind == "bash" else "(42 lines)"
            if heavy and kind == "read" and hrng.random() < .5:
                out = code_text(100 << 10)
            tool_results.append({
                "role": "toolResult", "toolCallId": call, "toolName": kind,
                "toolOutput": out, "isError": False, "timestampMs": ts,
            })

        body = "\n\n".join(rng.sample(PARAGRAPHS, rng.randint(1, 3)))
        tokens += rng.randint(800, 6000)
        messages.append({
            "role": "assistant",
            "text": body,
            "thinking": thinking,
            "toolCalls": tool_calls,
            "provider": "anthropic",
            "model": "claude-sonnet-5-5",
            "input": rng.randint(200, 2000),
            "output": rng.randint(200, 1500),
            "cacheRead": tokens,
            "cacheWrite": rng.randint(0, 800),
            "cost": round(rng.uniform(0.002, 0.08), 4),
            "timestampMs": ts,
        })
        messages.extend(tool_results)

    attachments = {}
    if image:
        attachments["0"] = {"text": title, "files": [{"name": "screenshot.png", "mime": "image/png", "data": b64(image)}]}
    if heavy:
        baselines = {}
        for k in range(12):
            baselines[f"internal/pkg{k}/file{k}.go"] = {"Exists": True, "Data": b64(code_text(64 << 10).encode())}
        baselines_dir = os.path.join(pig_dir, "baselines")
        os.makedirs(baselines_dir, exist_ok=True)
        with open(os.path.join(baselines_dir, sid + ".json"), "w") as bf:
            json.dump(baselines, bf)

    spec = {
        "id": sid,
        "title": title,
        "directory": cwd,
        "updatedMs": updated_ms,
        "provider": "anthropic",
        "model": "claude-sonnet-5-5",
        "mode": "ask",
        "attachments": attachments,
        "messages": messages,
    }
    return sid, spec


small_image = png(1600, 1000) if heavy else None
folders, convs, specs = [], [], []
for i, (name, chats) in enumerate(FOLDERS):
    path = os.path.join(projects, name)
    os.makedirs(path, exist_ok=True)
    folders.append((path, now_ms - (40 - i) * 86400000))
    for j in range(chats):
        # Mostly short chats, some long ones; the first chats are the newest.
        turns = rng.choice([1, 2, 3, 4, 6, 8, 12]) if rng.random() > 0.12 else rng.choice([60, 120, 200])
        updated = now_ms - (i * 7 + j) * 3600000 - rng.randint(0, 3000000)
        title = rng.choice(TOPICS) + ("" if j < len(TOPICS) else f" ({j})")
        image = small_image if heavy and len(convs) % 4 == 3 else None
        sid, spec = build_session(path, title, turns, updated, image)
        convs.append((sid, path, title, updated - turns * 60000, updated, len(spec["messages"])))
        specs.append(spec)

if heavy:
    # A large project in the first folder: 5,000 files of about 40 KB.
    corpus = code_text(96 << 10)
    for d in range(50):
        sub = os.path.join(folders[0][0], "src", f"pkg{d:02}")
        os.makedirs(sub, exist_ok=True)
        for k in range(100):
            at = hrng.randint(0, len(corpus) - (40 << 10))
            with open(os.path.join(sub, f"file{k:03}.go"), "w") as f:
                f.write(f"// pkg{d:02}/file{k:03}\n" + corpus[at:at + (40 << 10)])
    # The longest chat starts with a full-size Retina screenshot.
    longest_spec = max(specs, key=lambda s: len(s["messages"]))
    shot = png(5120, 2880)
    first = next(m for m in longest_spec["messages"] if m["role"] == "user")
    first["imageMime"] = "image/png"
    first["imageData"] = b64(shot)
    longest_spec["attachments"]["0"] = {
        "text": first["text"],
        "files": [{"name": "screenshot.png", "mime": "image/png", "data": b64(shot)}],
    }

# Populate pig/durable.sqlite through the real PiG/durable runtime schema.
env = dict(os.environ, GOWORK="off")
subprocess.run(
    ["go", "run", "./scripts/seed_pig", pig_dir],
    cwd=repo,
    env=env,
    input=json.dumps(specs).encode(),
    check=True,
)

# The backend adds a project for each chat's folder the first time it lists them.

# Open tabs: the newest chats of the first eight folders, 24 in all, grouped as the strip groups them.
open_tabs = []
for path, _ in folders[:8]:
    mine = sorted((c for c in convs if c[1] == path), key=lambda c: -c[4])[:4]
    open_tabs += [{"kind": 0, "session": c[0], "folder": path, "title": c[2]} for c in mine]
open_tabs = open_tabs[:24]

st = sqlite3.connect(os.path.join(data, "settings.db"))
st.executescript("""
CREATE TABLE settings (namespace TEXT NOT NULL, key TEXT NOT NULL, value TEXT NOT NULL, PRIMARY KEY (namespace, key));
PRAGMA user_version = 1;
""")
st.executemany("INSERT INTO settings VALUES (?, ?, ?)", [
    ("tabs", "open", json.dumps(open_tabs)),
    ("tabs", "active", "0"),
])
st.commit()

longest = max(convs, key=lambda c: c[5])
print(f"{len(folders)} folders, {len(convs)} chats, {len(open_tabs)} open tabs; longest chat: {longest[2]!r}")
print(f"WADA_DATA_DIR={data}")
