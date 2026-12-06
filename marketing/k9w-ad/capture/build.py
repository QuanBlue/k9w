#!/usr/bin/env python3
"""Generates the k9w ad composition from the footage marks.

    python capture/build.py            -> index.html (4K, 3840x2160, layout zoomed 2x)
    python capture/build.py --draft    -> draft.html (1920x1080) for quick 24 fps previews

Inputs: assets/footage-v2/<clip>.marks.json (marks with focus boxes, keys, speedups),
assets/vo2/vo*.wav (voice lines). Times in a scene are relative to the scene start (T).
"""
import json
import sys
import wave
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
DRAFT = "--draft" in sys.argv
import os
FOOT = ROOT / os.environ.get("K9W_FOOT", "assets/footage-v2")
VO = ROOT / "assets/vo2"

# ---------------------------------------------------------------- helpers

def wav_len(p):
    with wave.open(str(p)) as w:
        return w.getnframes() / w.getframerate()

def vo_len(i):
    return wav_len(VO / f"vo{i}.wav")

def marks(clip):
    return json.loads((FOOT / f"{clip}.marks.json").read_text())

def r(x):
    return round(x, 3)

# frame geometry (stage px, 1920x1080 stage)
FR_X, FR_Y, FR_W, BAR = 300, 34, 1320, 40
APP_W, APP_H = 1440, 855
VP_W = FR_W - 2
K = VP_W / APP_W
VP_H = round(APP_H * K, 1)
VP_X, VP_Y = FR_X + 1, FR_Y + BAR + 1
CAP_Y = VP_Y + VP_H + 22

html, js, audio = ['<div id="backdrop"></div>'], [], []
t = 0.0  # running film time

def add_audio(id_, src, start, dur, vol=None):
    v = f' data-volume="{vol}"' if vol is not None else ""
    audio.append(f'<audio id="{id_}" src="{src}" data-start="{r(start)}" data-duration="{r(dur)}"{v}></audio>')

def vo(i, start):
    add_audio(f"vo{i}", f"assets/vo2/vo{i}.wav", start, vo_len(i))
    return start + vo_len(i)

SFX_LEN = {"key-press": 0.4, "click-soft": 0.37, "whoosh-short": 0.6, "whoosh": 0.57, "error": 1.62, "chime": 2.5,
           "ping": 1.32, "pop": 0.5, "notification": 2.46, "glitch-1": 2.64, "impact-bass-1": 2.12,
           "impact-bass-2": 2.59, "riser": 10.0, "typing": 1.5}
_sfx_n = [0]

def sfx(name, start, vol=0.3):
    _sfx_n[0] += 1
    add_audio(f"sx{_sfx_n[0]}", f"assets/sfx/{name}.mp3", start, SFX_LEN[name], vol)

def section(id_, start, dur, inner, cls="clip"):
    html.append(f'<section id="{id_}" class="{cls}" data-start="{r(start)}" data-duration="{r(dur)}">{inner}</section>')

def scene_js(T, code):
    js.append(f"((T) => {{\n{code}\n}})({r(T)});")

KEYNAMES = {"Enter": "⏎", "Escape": "Esc", "Shift+X": "⇧ X", "Shift+x": "⇧ X", "Control+d": "Ctrl D",
            "Control+D": "Ctrl D", "Tab": "Tab", "Backspace": "⌫", "space": "Space", " ": "Space"}

def keyname(k):
    return KEYNAMES.get(k, k)

# ---------------------------------------------------------------- act 1: the incident (0 - 16)

TERM = [  # (command, output, output class)
    ("vpn connect prod-eu", "✓ connected (attempt 2)", "dim"),
    ("kubectl get pods -n payments", "error: You must be logged in to the server (Unauthorized)", "err"),
    ("export KUBECONFIG=~/Downloads/prod-final-v2(1).yaml", "", ""),
    ("kubectl config current-context", "staging-eu", "warn"),
    ("kubectl config use-context prod-eu", "Switched to context \"prod-eu\".", "dim"),
    ("kubectl logs payments-sync-7d9f -n payments -p", "Error from server (Forbidden): pods \"payments-sync-7d9f\" is forbidden", "err"),
    ("kubectl describe pod payments-sync-7d9f -n payments", "Warning  BackOff  Back-off restarting failed container", "err"),
]
TOASTS = [
    ("#incident", "Mai", "any update?? checkout is failing", 3.7),
    ("#incident", "CEO", "Is checkout down? Customers are emailing.", 4.9),
    ("DM", "Lead", "which cluster are you even on?", 6.0),
    ("DM", "Dev", "can you share your screen?", 7.0),
]

def act1():
    term_lines = "".join(
        f'<div class="tl" id="tl{i}"><span class="pr">❯</span> <span class="cmd" id="cmd{i}"></span><span class="caret" id="ca{i}"></span></div>'
        + (f'<div class="to {cls}" id="to{i}">{out}</div>' if out else "")
        for i, (c, out, cls) in enumerate(TERM))
    toasts = "".join(
        f'<div class="toast" id="ts{i}"><div class="av">{who[0]}</div><div><div class="tw"><b>{who}</b> <span>{ch}</span></div><div class="tt">{txt}</div></div></div>'
        for i, (ch, who, txt, _) in enumerate(TOASTS))
    inner = f'''
<div id="hook">
  <div id="alertp">
    <div id="clock" class="mono">03:07<small>AM</small></div>
    <div id="alert"><div class="ring"></div><span class="dot"></span><span><b>P1</b> · prod-eu · payments-sync · <b>CrashLoopBackOff</b></span></div>
  </div>
  <div id="termp">
    <div id="term">
      <div class="tbar"><i></i><i></i><i></i><span>oncall@laptop — zsh — 120×40</span></div>
      <div class="tbody mono">{term_lines}</div>
    </div>
    <div id="side">
      <div class="kpi"><div class="kl">time</div><div class="kv mono" id="tclock">03:07</div></div>
      <div class="kpi bad"><div class="kl">failed payments</div><div class="kv mono" id="fails">0</div></div>
      <div id="toasts">{toasts}</div>
    </div>
  </div>
  <div id="vignette"></div>
  <div id="flash"></div>
</div>'''
    section("s1", 0, 8.6, inner)
    code = ['''
tl.fromTo("#clock", { scale: 1.15, opacity: 1 }, { scale: 1, duration: 1.4, ease: "power2.out" }, T);
tl.fromTo("#alert", { opacity: 0, y: 50 }, { opacity: 1, y: 0, duration: 0.35, ease: "back.out(2)" }, T + 0.45);
tl.fromTo("#alert .ring", { scale: 1, opacity: 0.8 }, { scale: 1.25, opacity: 0, duration: 0.6, repeat: 2, ease: "power1.out" }, T + 0.5);
tl.fromTo("#alertp", { x: 0 }, { x: 9, duration: 0.05, repeat: 9, yoyo: true, ease: "none" }, T + 0.5);
tl.fromTo("#vignette", { opacity: 0 }, { opacity: 0.55, duration: 0.25, repeat: 3, yoyo: true, ease: "sine.inOut" }, T + 0.4);
tl.to("#alertp", { opacity: 0, scale: 0.92, duration: 0.25, ease: "power2.in" }, T + 2.15);
tl.fromTo("#termp", { opacity: 0, scale: 1.04 }, { opacity: 1, scale: 1, duration: 0.3, ease: "power2.out" }, T + 2.35);
const clk = { m: 7 };
tl.fromTo(clk, { m: 7 }, { m: 41, duration: 5.6, ease: "power1.in", onUpdate: () => { document.getElementById("tclock").textContent = "03:" + String(Math.round(clk.m)).padStart(2, "0"); } }, T + 2.5);
const fl = { n: 0 };
tl.fromTo(fl, { n: 0 }, { n: 4812, duration: 5.6, ease: "power2.in", onUpdate: () => { document.getElementById("fails").textContent = Math.round(fl.n).toLocaleString("en-US"); } }, T + 2.5);
''']
    for i, (c, out, cls) in enumerate(TERM):
        st = 2.55 + i * 0.72
        code.append(f'''
tl.fromTo("#tl{i}", {{ opacity: 0 }}, {{ opacity: 1, duration: 0.01 }}, T + {r(st)});
const c{i} = {{ n: 0 }}; const s{i} = {json.dumps(c)};
tl.fromTo(c{i}, {{ n: 0 }}, {{ n: s{i}.length, duration: 0.32, ease: "none", onUpdate: () => {{ document.getElementById("cmd{i}").textContent = s{i}.slice(0, Math.round(c{i}.n)); }} }}, T + {r(st + 0.02)});
tl.fromTo("#ca{i}", {{ opacity: 1 }}, {{ opacity: 0, duration: 0.01 }}, T + {r(st + 0.6)});''')
        if out:
            code.append(f'tl.fromTo("#to{i}", {{ opacity: 0, x: -8 }}, {{ opacity: 1, x: 0, duration: 0.12 }}, T + {r(st + 0.4)});')
            if cls == "err":
                code.append(f'tl.fromTo("#term", {{ x: 0 }}, {{ x: {4 + i}, duration: 0.04, repeat: 5, yoyo: true, ease: "none", immediateRender: false }}, T + {r(st + 0.4)});')
                code.append(f'tl.fromTo("#vignette", {{ opacity: 0 }}, {{ opacity: {r(0.25 + i * 0.07)}, duration: 0.15, yoyo: true, repeat: 1, immediateRender: false }}, T + {r(st + 0.4)});')
    for i, (_, _, _, at) in enumerate(TOASTS):
        code.append(f'tl.fromTo("#ts{i}", {{ opacity: 0, x: 380 }}, {{ opacity: 1, x: 0, duration: 0.35, ease: "back.out(1.6)" }}, T + {at});')
    code.append('''
tl.fromTo("#hook", { scale: 1 }, { scale: 1.06, duration: 5.6, ease: "power1.in" }, T + 2.5);
tl.fromTo("#hook", { x: 0 }, { x: 12, duration: 0.04, repeat: 9, yoyo: true, ease: "none", immediateRender: false }, T + 7.9);
tl.fromTo("#flash", { opacity: 0 }, { opacity: 0.85, duration: 0.06, yoyo: true, repeat: 3, ease: "none" }, T + 8.1);
''')
    scene_js(0, "\n".join(code))
    # sound: dread hit, alert, riser into the reveal, typing bursts, toasts, glitch, then silence
    sfx("impact-bass-2", 0.15, 0.4)
    sfx("notification", 0.45, 0.45)
    sfx("riser", 1.6, 0.22)
    for i in range(len(TERM)):
        sfx("key-press", 2.57 + i * 0.72, 0.18)
        if TERM[i][2] == "err":
            sfx("error", 2.95 + i * 0.72, 0.16)
    for (_, _, _, at) in TOASTS:
        sfx("pop", at, 0.35)
    sfx("glitch-1", 8.05, 0.35)
    vo("01", 0.7)

    # the line, on black
    section("s2", 8.6, 3.0, '<div id="pain-line"><div id="pl1">Your best tool lives in one terminal.</div><div id="pl2" class="brand">Your team doesn\'t.</div></div>', "clip")
    scene_js(8.6, '''
tl.fromTo("#pl1", { opacity: 0, y: 24, filter: "blur(10px)" }, { opacity: 1, y: 0, filter: "blur(0px)", duration: 0.5, ease: "power3.out" }, T + 0.25);
tl.fromTo("#pl2", { opacity: 0, y: 24, filter: "blur(10px)" }, { opacity: 1, y: 0, filter: "blur(0px)", duration: 0.5, ease: "power3.out" }, T + 1.55);
tl.to("#pain-line", { opacity: 0, duration: 0.2 }, T + 2.75);''')
    vo("02", 8.8)

    # the reveal
    section("s3", 11.6, 5.0, '<div id="wipe"></div><div id="rv" class="center"><img id="logo" src="assets/logo.svg" alt="k9w logo" /><div id="name">k9w</div><div id="tag">The k9s workflow. <span class="brand">In a browser tab.</span></div></div>', "clip")
    scene_js(11.6, '''
tl.fromTo("#wipe", { xPercent: -100 }, { xPercent: 0, duration: 0.3, ease: "power3.in" }, T);
tl.to("#wipe", { xPercent: 100, duration: 0.35, ease: "power3.out" }, T + 0.32);
tl.fromTo("#logo", { opacity: 0, scale: 0.2, rotation: -25 }, { opacity: 1, scale: 1, rotation: 0, duration: 0.6, ease: "back.out(2)" }, T + 0.4);
tl.fromTo("#name", { opacity: 0, y: 40, scale: 1.25 }, { opacity: 1, y: 0, scale: 1, duration: 0.6, ease: "power3.out" }, T + 0.7);
tl.fromTo("#tag", { opacity: 0, y: 30 }, { opacity: 1, y: 0, duration: 0.45, ease: "power3.out" }, T + 1.3);
tl.fromTo("#rv", { scale: 1 }, { scale: 1.05, duration: 4.2, ease: "none" }, T + 0.4);
tl.to("#rv", { opacity: 0, y: -30, duration: 0.25 }, T + 4.7);''')
    sfx("impact-bass-1", 11.95, 0.55)
    vo("03", 12.1)
    return 16.6

# ---------------------------------------------------------------- footage scenes

def footage(sid, clip, T, url, title, sub, keep=None, extra_html="", extra_js="", vo_lines=(), shots=()):
    """keep: source ranges to show, in order (jump cuts between them); times in marks map through it."""
    m = marks(clip)
    keep = keep or [(0.0, m["duration"])]
    # keep items: (a, b) = a source range of the video; ("still", name, seconds, sfx) = a freeze frame from
    # assets/footage-v2/stills, used to slow down a moment the app runs through too fast (OTP entry, AI thinking)
    seg_len = lambda it: it[2] if it[0] == "still" else it[1] - it[0]
    dur = sum(seg_len(it) for it in keep)
    still_at = {}

    def ft(s):  # source time -> scene time, None if cut out
        off = 0.0
        for it in keep:
            if it[0] != "still" and it[0] <= s <= it[1]:
                return off + s - it[0]
            off += seg_len(it)
        return None

    inner = (f'<div class="frame" id="{sid}f"><div class="bar"><i></i><i></i><i></i><span>{url}</span></div></div>'
             f'<div class="cap" id="{sid}c">{title}<div class="sub">{sub}</div></div>'
             f'<div class="ff" id="{sid}x">⏩ 4×</div>' + extra_html)
    section(sid, T, dur, inner)
    vids, off = [], 0.0
    fdir = FOOT.relative_to(ROOT).as_posix()
    for j, it in enumerate(keep):
        if it[0] == "still":
            still_at[it[1]] = off
            vids.append(f'<img id="{sid}i{j}" class="clip fv" data-start="{r(T + off)}" data-duration="{r(it[2])}" src="{fdir}/stills/{it[1]}.jpg" alt="" />')
            if it[3]:
                sfx(it[3], T + off, 0.3)
        else:
            vids.append(f'<video id="{sid}v{j}" class="clip fv" data-start="{r(T + off)}" data-duration="{r(it[1] - it[0])}" data-media-start="{r(it[0])}" src="{fdir}/{clip}.mp4" muted playsinline></video>')
        off += seg_len(it)
    html.append(f'<div class="vp" id="{sid}vp"><div class="cam" id="{sid}cam">{"".join(vids)}</div></div>')
    code = [f'''
tl.fromTo(["#{sid}f", "#{sid}vp"], {{ opacity: 0, y: 40, scale: 0.97 }}, {{ opacity: 1, y: 0, scale: 1, duration: 0.4, ease: "power3.out" }}, T);
tl.fromTo("#{sid}cam", {{ x: 0, y: 0, scale: 1 }}, {{ x: 0, y: 0, scale: 1, duration: 0.01 }}, T);
tl.fromTo("#{sid}c", {{ opacity: 0, y: 24 }}, {{ opacity: 1, y: 0, duration: 0.35, ease: "power3.out" }}, T + 0.2);
tl.to(["#{sid}f", "#{sid}vp", "#{sid}c"], {{ opacity: 0, duration: 0.22 }}, T + {r(dur - 0.22)});''']
    # jump cuts between two video ranges: a quick blink hides the seam
    off = 0.0
    for i, it in enumerate(keep[:-1]):
        off += seg_len(it)
        if it[0] != "still" and keep[i + 1][0] != "still" and keep[i + 1][0] - it[1] > 0.1:
            code.append(f'tl.fromTo("#{sid}vp", {{ filter: "brightness(1.8)" }}, {{ filter: "brightness(1)", duration: 0.2, immediateRender: false }}, T + {r(off)});')
            sfx("whoosh-short", T + off - 0.05, 0.2)
    # camera: hand-placed shots (source time, centre x, centre y in app px, zoom). The move starts just
    # before the action, takes 0.9 s, and every shot holds long enough to watch the action happen.
    for (st, cx, cy, z) in shots:
        at = still_at.get(st) if isinstance(st, str) else ft(st)
        if at is None:
            continue
        tx = min(0, max(VP_W - z * VP_W, VP_W / 2 - z * cx * K))
        ty = min(0, max(VP_H - z * VP_H, VP_H / 2 - z * cy * K))
        code.append(f'tl.to("#{sid}cam", {{ x: {r(tx)}, y: {r(ty)}, scale: {r(z)}, duration: 0.9, ease: "power2.inOut" }}, T + {r(max(0.0, at))});')
    if shots and shots[-1][3] != 1:
        code.append(f'tl.to("#{sid}cam", {{ x: 0, y: 0, scale: 1, duration: 0.5, ease: "power2.inOut" }}, T + {r(max(0.1, dur - 0.6))});')
    # keystroke HUD (left margin). A ":" or "/" followed by typed text becomes one cap that types along
    # (":overview", "/pay"); the Enter that runs it appends a ⏎ to the same cap.
    raw = []
    for k in m.get("keys", []):
        at = ft(k.get("at", 0))
        name = str(k.get("key", ""))
        if name.startswith("<") and name.endswith(">"):
            name = name[1:-1]
        if at is not None and at < dur - 0.2:
            raw.append((at, name))
    caps, i = [], 0  # (start, text, type_until, enter_at)
    while i < len(raw):
        at, name = raw[i]
        if name in (":", "/") and i + 1 < len(raw) and len(raw[i + 1][1]) > 1 and raw[i + 1][1] not in KEYNAMES and raw[i + 1][0] - at < 0.8:
            txt, t_end, ent, j = name + raw[i + 1][1], raw[i + 1][0] + 0.06 * len(raw[i + 1][1]), None, i + 2
            if j < len(raw) and raw[j][1] == "Enter" and raw[j][0] - raw[i + 1][0] < 2.5:
                t_end, ent, j = min(raw[j][0] - 0.05, raw[i + 1][0] + 1.2), raw[j][0], j + 1
            caps.append((at, txt, t_end, ent))
            i = j
            continue
        if len(name) <= 14:
            caps.append((at, keyname(name), None, None))
        i += 1
    for i, (at, label, t_end, ent) in enumerate(caps):
        kid = f"{sid}k{i}"
        nxt = caps[i + 1][0] if i + 1 < len(caps) else dur
        hold_from = ent if ent is not None else (t_end or at)
        kd = min(nxt - at, hold_from - at + 1.0, dur - at)
        if kd < 0.12:  # a key pressed together with the next one: show only the next
            continue
        if t_end is None:
            html.append(f'<div class="kc clip" id="{kid}" data-start="{r(T + at)}" data-duration="{r(kd)}"><span>{label}</span></div>')
        else:
            html.append(f'<div class="kc clip" id="{kid}" data-start="{r(T + at)}" data-duration="{r(kd)}"><span><b id="{kid}t">{label[0]}</b><i id="{kid}e"> ⏎</i></span></div>')
            code.append(f'''const {kid}s = {json.dumps(label)}; const {kid}o = {{ n: 1 }};
tl.fromTo({kid}o, {{ n: 1 }}, {{ n: {kid}s.length, duration: {r(max(0.1, t_end - at - 0.15))}, ease: "none", onUpdate: () => {{ document.getElementById("{kid}t").textContent = {kid}s.slice(0, Math.round({kid}o.n)); }} }}, T + {r(at + 0.15)});
tl.fromTo("#{kid}e", {{ opacity: 0 }}, {{ opacity: {1 if ent is not None else 0}, duration: 0.08 }}, T + {r(ent if ent is not None else at)});''')
            if ent is not None:
                code.append(f'tl.fromTo("#{kid} span", {{ scale: 1.12 }}, {{ scale: 1, duration: 0.25, ease: "power2.out", immediateRender: false }}, T + {r(ent)});')
                sfx("key-press", T + ent, 0.22)
        code.append(f'tl.fromTo("#{kid} span", {{ opacity: 0, scale: 0.6, y: 20 }}, {{ opacity: 1, scale: 1, y: 0, duration: 0.16, ease: "back.out(3)" }}, T + {r(at)});')
        sfx("key-press", T + at, 0.22)
    # speed-ups long enough to notice
    for sp in m.get("speedups", []):
        f0, f1 = ft(sp["from"]), ft(sp["to"])
        if f0 is None or f1 is None or f1 - f0 < 0.4:
            continue
        code.append(f'tl.fromTo("#{sid}x", {{ opacity: 0, scale: 0.8 }}, {{ opacity: 1, scale: 1, duration: 0.15 }}, T + {r(f0)});')
        code.append(f'tl.to("#{sid}x", {{ opacity: 0, duration: 0.15 }}, T + {r(min(dur - 0.2, f1))});')
    for mk in m.get("marks", []):
        at = ft(mk["at"])
        if at is not None and ("click" in mk["label"].lower() or "mouse on" in mk["label"].lower()):
            sfx("click-soft", T + at, 0.35)
    code.append(extra_js)
    scene_js(T, "\n".join(code))
    for (i, at) in vo_lines:
        vo(i, T + at)
    sfx("whoosh-short", T - 0.1, 0.25)
    footage.ft = ft
    return T + dur

def kt(keep, s):
    """source time -> scene time for a keep list (see footage)."""
    off = 0.0
    for it in keep:
        if it[0] != "still" and it[0] <= s <= it[1]:
            return off + s - it[0]
        off += it[2] if it[0] == "still" else it[1] - it[0]
    raise SystemExit(f"time {s} is cut out")

def otp(prefix, frames, hold=1.1):
    """freeze frames of the OTP boxes filling up, then a hold on the full code."""
    out = [("still", f"{prefix}-otp0", 0.35, None)]
    for i, n in enumerate(frames):
        out.append(("still", f"{prefix}-otp{n}", hold if i == len(frames) - 1 else 0.22, "key-press"))
    return out

def mark_at(clip, *words, default=None):
    for mk in marks(clip)["marks"]:
        if all(w in mk["label"].lower() for w in words):
            return mk["at"]
    if default is None:
        raise SystemExit(f"{clip}: no mark with {words}: " + ", ".join(m["label"] for m in marks(clip)["marks"]))
    return default

def key_at(clip, pred, default):
    for k in marks(clip).get("keys", []):
        if pred(str(k.get("key", k.get("text", "")))):
            return k.get("at", k.get("start", default))
    return default

# ---------------------------------------------------------------- static scenes

def icon(name, cls="ic"):
    svg = (ROOT / f"assets/icons/{name}.svg").read_text()
    body = svg[svg.index(">", svg.index("<svg")) + 1: svg.rindex("</svg>")]
    return f'<svg class="{cls}" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round">{body}</svg>'

def rbac(T):
    dur = 7.8
    inner = f'''
<div id="rb-title">k9w doesn't invent permissions.<br /><span class="brand">Kubernetes RBAC decides.</span></div>
<div class="node" id="n-user">{icon("user-check", "nic")}<h3>alice</h3><p>password + 2FA</p><p>role here: <span class="mono hl">viewer</span></p></div>
<div class="wire" id="w1"><div class="pkt" id="p1"></div></div>
<div class="node" id="n-k9w"><img src="assets/logo.svg" class="nlogo" alt="" /><h3 class="brand">k9w</h3><p>impersonates with</p><p class="mono hl">group k9w:viewer</p><p class="dim">her name: audit only</p></div>
<div class="wire" id="w2"><div class="pkt" id="p2"></div></div>
<div class="node" id="n-api">{icon("server", "nic")}<h3>API server</h3><p>your RBAC rules,</p><p>unchanged</p></div>
<div class="verdict" id="v-ok">✓ get pods</div>
<div class="verdict" id="v-no">✗ delete pods</div>
<div id="rb-foot">k9w can only narrow what Kubernetes allows, never widen it.</div>'''
    section("s6", T, dur, inner)
    scene_js(T, '''
tl.fromTo("#rb-title", { opacity: 0, y: 30, filter: "blur(8px)" }, { opacity: 1, y: 0, filter: "blur(0px)", duration: 0.45, ease: "power3.out" }, T + 0.1);
tl.fromTo("#n-user", { opacity: 0, y: 40 }, { opacity: 1, y: 0, duration: 0.4, ease: "back.out(1.6)" }, T + 0.9);
tl.fromTo("#w1", { scaleX: 0 }, { scaleX: 1, duration: 0.35, ease: "power2.out" }, T + 1.5);
tl.fromTo("#n-k9w", { opacity: 0, y: 40 }, { opacity: 1, y: 0, duration: 0.4, ease: "back.out(1.6)" }, T + 1.8);
tl.fromTo("#w2", { scaleX: 0 }, { scaleX: 1, duration: 0.35, ease: "power2.out" }, T + 3.0);
tl.fromTo("#n-api", { opacity: 0, y: 40 }, { opacity: 1, y: 0, duration: 0.4, ease: "back.out(1.6)" }, T + 3.3);
tl.fromTo("#p1", { x: 0, opacity: 1 }, { x: 96, duration: 0.5, ease: "power1.inOut", repeat: 3 }, T + 2.0);
tl.fromTo("#p2", { x: 0, opacity: 1 }, { x: 96, duration: 0.5, ease: "power1.inOut", repeat: 3 }, T + 3.6);
tl.fromTo("#v-ok", { opacity: 0, x: -30 }, { opacity: 1, x: 0, duration: 0.3, ease: "power3.out" }, T + 4.6);
tl.fromTo("#v-no", { opacity: 0, x: -30 }, { opacity: 1, x: 0, duration: 0.3, ease: "power3.out" }, T + 5.3);
tl.fromTo("#v-no", { x: 0 }, { x: 8, duration: 0.05, repeat: 5, yoyo: true, ease: "none", immediateRender: false }, T + 5.65);
tl.fromTo("#rb-foot", { opacity: 0 }, { opacity: 1, duration: 0.35 }, T + 6.0);
tl.to("#s6 > *", { opacity: 0, duration: 0.25 }, T + 7.55);''')
    vo("06", T + 0.35)
    sfx("whoosh", T, 0.3)
    sfx("ping", T + 4.6, 0.25)
    sfx("error", T + 5.3, 0.3)
    return T + dur

def checklist(T):
    dur = 5.2
    items = [("eye", "Read-only until you say so"), ("terminal", "Shell off"), ("key-round", "Secrets masked"),
             ("smartphone", "2FA or passkey"), ("server", "Kubernetes RBAC decides"), ("scroll-text", "Audit log")]
    rows = "".join(f'<div class="check">{icon(i, "cic")}<span>{txt}</span><b>✓</b></div>' for i, txt in items)
    section("s11", T, dur, f'<div id="sec-title">Secure by default.<br /><span class="brand">Not retrofitted.</span></div><div id="checks">{rows}</div>{icon("shield-check", "shield")}')
    scene_js(T, '''
tl.fromTo("#sec-title", { opacity: 0, x: -40 }, { opacity: 1, x: 0, duration: 0.4, ease: "power3.out" }, T + 0.05);
tl.fromTo("#s11 .shield", { opacity: 0, scale: 0.5, rotation: -15 }, { opacity: 1, scale: 1, rotation: 0, duration: 0.5, ease: "back.out(1.8)" }, T + 0.2);
tl.fromTo("#checks .check", { opacity: 0, x: -50 }, { opacity: 1, x: 0, duration: 0.25, stagger: 0.38, ease: "power3.out" }, T + 0.5);
tl.fromTo("#checks .check b", { scale: 0 }, { scale: 1, duration: 0.2, stagger: 0.38, ease: "back.out(3)" }, T + 0.65);
tl.to("#s11 > *", { opacity: 0, duration: 0.25 }, T + 4.9);''')
    for i in range(6):
        sfx("click-soft", T + 0.65 + i * 0.38, 0.25)
    vo("10", T + 0.3)
    return T + dur

def ai_title(T):
    dur = 2.5
    section("s12", T, dur, f'<div class="center" id="ait">{icon("scan-eye", "bigic")}<div id="ai-title">An on-call assistant. <span class="brand">With guardrails.</span></div><div id="ai-sub">off by default · you turn it on</div></div>')
    scene_js(T, '''
tl.fromTo("#ait .bigic", { opacity: 0, scale: 0.4 }, { opacity: 1, scale: 1, duration: 0.4, ease: "back.out(2)" }, T);
tl.fromTo("#ai-title", { opacity: 0, y: 30, filter: "blur(8px)" }, { opacity: 1, y: 0, filter: "blur(0px)", duration: 0.4, ease: "power3.out" }, T + 0.15);
tl.fromTo("#ai-sub", { opacity: 0 }, { opacity: 1, duration: 0.25 }, T + 0.5);
tl.to("#ait", { opacity: 0, scale: 1.08, duration: 0.25 }, T + 2.25);''')
    vo("11", T + 0.2)
    sfx("whoosh", T, 0.3)
    return T + dur

def guardrails(T):
    dur = 7.4
    cards = [("eye", "Reads only", "GET requests, as you. No shell, no writes."),
             ("hand", "You approve every fix", "A proposal with the real diff. Confirm or reject."),
             ("shield-ban", "Refuses escalation", "Enforced by the server, not by a prompt."),
             ("lock-keyhole", "Never touches RBAC", "No Roles, bindings, webhooks or tokens."),
             ("house", "Your model", "Anthropic, OpenAI, or Ollama / vLLM in your network."),
             ("key-round", "Secrets filtered", "Masked values. Credential patterns stripped."),
             ("coins", "Token budgets", "Limits, so an incident isn't a bill."),
             ("scroll-text", "Audited", "Every refused proposal is in the audit log.")]
    cs = "".join(f'<div class="g{" hot" if i in (2, 3) else ""}">{icon(ic, "gic")}<h4>{h}</h4><p>{p}</p></div>' for i, (ic, h, p) in enumerate(cards))
    section("s14", T, dur, f'<div id="gr-title">An AI that <span class="brand">can\'t</span> touch prod.</div><div id="gr">{cs}</div><div id="gr-foot">Off by default. Data you can read goes to the model provider you choose; credential filtering is best effort.</div>')
    scene_js(T, '''
tl.fromTo("#gr-title", { opacity: 0, y: 30 }, { opacity: 1, y: 0, duration: 0.4, ease: "power3.out" }, T + 0.05);
tl.fromTo("#gr .g", { opacity: 0, y: 60, rotationX: -40 }, { opacity: 1, y: 0, rotationX: 0, duration: 0.35, stagger: 0.07, ease: "power3.out" }, T + 0.3);
const G = (i) => `#gr .g:nth-child(${i + 1})`;
const spot = (on, at) => {
  tl.to("#gr .g", { opacity: 0.32, scale: 0.97, borderColor: "rgba(255,255,255,0.1)", boxShadow: "0 0 0 rgba(255,165,0,0)", duration: 0.3 }, at);
  tl.to(on.map(G), { opacity: 1, scale: 1.04, borderColor: "rgba(255,165,0,0.9)", boxShadow: "0 0 50px rgba(255,165,0,0.35)", duration: 0.3 }, at);
};
spot([0], T + 1.2);
spot([2, 3], T + 1.75);
spot([4], T + 4.35);
tl.to("#gr .g", { opacity: 1, scale: 1, borderColor: "rgba(255,255,255,0.1)", boxShadow: "0 0 0 rgba(255,165,0,0)", duration: 0.35 }, T + 6.5);
tl.fromTo("#gr-foot", { opacity: 0 }, { opacity: 1, duration: 0.3 }, T + 3.0);
tl.fromTo("#gr", { scale: 1 }, { scale: 1.02, duration: 3.6, ease: "none", transformOrigin: "50% 0%" }, T + 3.5);
tl.to("#s14 > *", { opacity: 0, duration: 0.25 }, T + 7.1);''')
    for at in (0.6, 1.75, 4.35):
        sfx("click-soft", T + at, 0.3)
    vo("14", T + 0.5)
    return T + dur

def callback(T):
    dur = 2.6
    section("s13b", T, dur, '<div class="center" id="cb"><div id="cb-clock" class="mono">03:09<small>AM</small></div>'
            '<div id="cb-line"><span class="ok">✓</span> Root cause found. <span class="dim">Not at 03:41.</span></div></div>')
    scene_js(T, '''
tl.fromTo("#cb-clock", { opacity: 0, scale: 1.2, filter: "blur(10px)" }, { opacity: 1, scale: 1, filter: "blur(0px)", duration: 0.45, ease: "power3.out" }, T);
tl.fromTo("#cb-line", { opacity: 0, y: 30 }, { opacity: 1, y: 0, duration: 0.4, ease: "back.out(1.8)" }, T + 0.45);
tl.to("#cb", { opacity: 0, duration: 0.25 }, T + 2.35);''')
    sfx("chime", T + 0.45, 0.35)
    return T + dur

def stats(T):
    dur = 5.0
    section("s15", T, dur, '''<div id="stats-title">Small enough to forget about.</div><div id="stats">
<div class="stat"><div class="v">~<span id="n1">0</span> MB</div><div class="l">container image</div></div>
<div class="stat"><div class="v">~<span id="n2">0</span> MB</div><div class="l">RAM on the Overview</div></div>
<div class="stat"><div class="v"><span id="n3">0</span> KB</div><div class="l">initial JavaScript</div></div>
<div class="stat"><div class="v">0</div><div class="l">database · CDN · telemetry</div></div></div>
<div id="stats-foot">amd64 image · RAM measured in dev mode on a 1-node kind cluster, 39 pods · JS gzipped</div>''')
    scene_js(T, '''
tl.fromTo("#stats-title", { opacity: 0, y: 30 }, { opacity: 1, y: 0, duration: 0.35, ease: "power3.out" }, T + 0.05);
tl.fromTo("#stats .stat", { opacity: 0, y: 60, scale: 0.9 }, { opacity: 1, y: 0, scale: 1, duration: 0.4, stagger: 0.2, ease: "back.out(1.6)" }, T + 0.3);
[["n1", 16], ["n2", 41], ["n3", 111]].forEach(([id, v], i) => { const o = { n: 0 }; tl.fromTo(o, { n: 0 }, { n: v, duration: 1.0, ease: "power2.out", onUpdate: () => { document.getElementById(id).textContent = Math.round(o.n); } }, T + 0.35 + i * 0.2); });
tl.fromTo("#stats-foot", { opacity: 0 }, { opacity: 1, duration: 0.3 }, T + 1.2);
tl.fromTo("#stats", { scale: 1 }, { scale: 1.04, duration: 3.5, ease: "none" }, T + 1.3);
tl.to("#s15 > *", { opacity: 0, duration: 0.25 }, T + 4.75);''')
    vo("15", T + 0.4)
    sfx("whoosh-short", T, 0.25)
    return T + dur

def cta(T):
    dur = 6.0
    section("s16", T, dur, '''<div class="center" id="cta"><img id="cta-logo" src="assets/logo.svg" alt="k9w logo" /><div id="cta-url">k9w<span class="brand">.dev</span></div>
<div id="cta-line">Fast for you. <span class="brand">Safe for your team.</span></div><div id="cta-cmd" class="mono"><span class="ok">$</span> <span id="cmd"></span><span class="caret on"></span></div>
<div id="cta-meta">Open source · Apache-2.0 · <span class="brand">★</span> github.com/QuanBlue/k9w</div></div>
<div id="cta-legal">Inspired by k9s. Not affiliated with k9s. Early development (v0.1).</div>''')
    scene_js(T, '''
tl.fromTo("#cta-logo", { opacity: 0, scale: 0.3, rotation: 20 }, { opacity: 1, scale: 1, rotation: 0, duration: 0.5, ease: "back.out(2)" }, T);
tl.fromTo("#cta-url", { opacity: 0, y: 30, scale: 1.2 }, { opacity: 1, y: 0, scale: 1, duration: 0.5, ease: "power3.out" }, T + 0.25);
tl.fromTo("#cta-line", { opacity: 0, y: 20 }, { opacity: 1, y: 0, duration: 0.4, ease: "power3.out" }, T + 1.0);
tl.fromTo("#cta-cmd", { opacity: 0 }, { opacity: 1, duration: 0.2 }, T + 1.6);
const cmd = "helm install k9w deploy/helm/k9w -n k9w --create-namespace"; const c = { n: 0 };
tl.fromTo(c, { n: 0 }, { n: cmd.length, duration: 1.2, ease: "none", onUpdate: () => { document.getElementById("cmd").textContent = cmd.slice(0, Math.round(c.n)); } }, T + 1.7);
tl.fromTo("#cta-meta", { opacity: 0, y: 20 }, { opacity: 1, y: 0, duration: 0.35 }, T + 3.0);
tl.fromTo("#cta-legal", { opacity: 0 }, { opacity: 1, duration: 0.3 }, T + 2.4);
tl.fromTo("#cta", { scale: 1 }, { scale: 1.03, duration: 5.5, ease: "none" }, T + 0.3);''')
    vo("16", T + 0.9)
    sfx("impact-bass-2", T - 0.3, 0.45)
    return T + dur

# ---------------------------------------------------------------- build the film

t = act1()
music_from = 11.6

TL, FULL = (500, 300, 1.4), (720, 427, 1.0)

# act 2: speed. Each clip drops its idle first 0.3-0.5 s; S0 is that offset.
k, S0 = "keys", 0.5
colon = key_at(k, lambda s: s.startswith(":"), 0.8) - S0
slash = key_at(k, lambda s: s.startswith("/"), 4.0) - S0
lkey = key_at(k, lambda s: s == "l", 6.5) - S0
xkey = key_at(k, lambda s: "x" in s.lower() and "shift" in s.lower(), 9.0) - S0
t = footage("s4", k, t, "https://k9w.example.com/ns/shop/pods", "The k9s keys you already know.", "<span class=\"mono\">:</span> anything · <span class=\"mono\">/</span> filter · <span class=\"mono\">l</span> logs · <span class=\"mono\">⇧X</span> xray",
            keep=[(S0, 9.4)], shots=[(0.55, *TL), (3.7, *FULL)], vo_lines=[("04a", max(0.15, colon - 0.1)), ("04b", slash), ("04c", lkey), ("04d", xkey)])
t = footage("s5", "overview", t, "https://k9w.example.com/overview", "Opens on what needs attention.", "crash loops · OOM kills · pending pods · failing nodes",
            keep=[(0.3, 5.78)], shots=[(0.3, *TL), (1.75, *FULL), (2.5, 440, 360, 1.35), (3.25, *FULL)], vo_lines=[("05", 0.2)])

# act 3: permissions
perm_from = t
t = rbac(t)
T0 = t
RK = [(3.6, 5.95), (6.84, 8.6)]  # from the selected pod row: delete, confirm, 403
deny = kt(RK, mark_at("rbac-denied", "forbid"))
t = footage("s7", "rbac-denied", t, "signed in as demo-viewer · k9w:viewer", "A viewer tries to delete a pod.", "The refusal comes from <span class=\"brand\">Kubernetes RBAC</span>, not from a hidden button.",
            keep=RK, extra_html='<div id="deny"><b>✗ Forbidden (403)</b><span>decided by Kubernetes RBAC, not by k9w</span></div>',
            extra_js=f'tl.fromTo("#deny", {{ opacity: 0, scale: 0.7, y: 20 }}, {{ opacity: 1, scale: 1, y: 0, duration: 0.35, ease: "back.out(2.2)" }}, T + {r(deny + 0.25)});',
            shots=[(3.6, 720, 430, 1.45), (6.85, 520, 835, 1.6)], vo_lines=[("07", 0.55)])
sfx("error", T0 + deny, 0.35)
T0 = t
SK = [(3.9, 5.50)] + otp("stepup", [1, 3, 4, 5, 6]) + [(5.94, 6.9)]  # from the scale key
ok = kt(SK, mark_at("stepup", "accepted"))
t = footage("s8", "stepup", t, "signed in as demo-editor · k9w:editor", "Every write: prove it's you.", "a fresh TOTP code or a passkey, checked by the server",
            keep=SK, shots=[(3.9, 720, 430, 1.5), (5.95, *TL)], vo_lines=[("08", 0.5)])
sfx("chime", T0 + ok, 0.3)

SHOW_CANI = False  # cut for length: the permissions act only shows that access control exists and is safe
if SHOW_CANI:
    # can-i side by side
    ci, ce = marks("can-i"), marks("can-i-editor")
    cdur = min(ci["duration"], ce["duration"]) - 0.3
    T = t
    section("s8b", T, cdur, '<div id="ci-title">Same screen. <span class="brand">Different rights.</span></div>'
            '<div class="half" id="h1"><div class="bar"><i></i><i></i><i></i><span>:can-i · demo-viewer</span></div></div>'
            '<div class="half" id="h2"><div class="bar"><i></i><i></i><i></i><span>:can-i · demo-editor</span></div></div>'
            '<div class="cap" id="cap8b"><span class="mono">:can-i</span> shows exactly what you\'re allowed to do.<div class="sub">viewer: <span class="ok">get · list · watch</span>, every write <span class="bad">✗</span> &nbsp;·&nbsp; editor: writes <span class="ok">✓</span> and <span class="mono">secrets</span></div></div>')
    html.append(f'<div class="hvp" id="hv1"><div class="hcam" id="hc1"><video id="v8b1" class="clip hv" data-start="{r(T)}" data-duration="{r(cdur)}" data-media-start="0.3" src="{FOOT.relative_to(ROOT).as_posix()}/can-i.mp4" muted playsinline></video></div></div>')
    html.append(f'<div class="hvp" id="hv2"><div class="hcam" id="hc2"><video id="v8b2" class="clip hv" data-start="{r(T)}" data-duration="{r(cdur)}" data-media-start="0.3" src="{FOOT.relative_to(ROOT).as_posix()}/can-i-editor.mp4" muted playsinline></video></div></div>')
    scene_js(T, f'''
    tl.fromTo("#ci-title", {{ opacity: 0, y: 24 }}, {{ opacity: 1, y: 0, duration: 0.35 }}, T);
    tl.fromTo("#hc1", {{ y: -150 }}, {{ y: -150, duration: 0.01 }}, T);
    tl.fromTo("#hc2", {{ y: -150 }}, {{ y: -150, duration: 0.01 }}, T);
    tl.fromTo(["#h1", "#hv1"], {{ opacity: 0, x: -80 }}, {{ opacity: 1, x: 0, duration: 0.45, ease: "power3.out" }}, T + 0.1);
    tl.fromTo(["#h2", "#hv2"], {{ opacity: 0, x: 80 }}, {{ opacity: 1, x: 0, duration: 0.45, ease: "power3.out" }}, T + 0.2);
    tl.fromTo("#cap8b", {{ opacity: 0, y: 24 }}, {{ opacity: 1, y: 0, duration: 0.35 }}, T + 0.4);
    tl.fromTo(["#hc1", "#hc2"], {{ y: -150 }}, {{ y: -255, duration: 0.9, ease: "power2.inOut", immediateRender: false }}, T + {r(mark_at("can-i", "filtered") - 0.3 - 0.9)});
    tl.to(["#ci-title", "#h1", "#h2", "#hv1", "#hv2", "#cap8b"], {{ opacity: 0, duration: 0.25 }}, T + {r(cdur - 0.25)});''')
    vo("08b", T + 0.4)
    sfx("whoosh-short", T - 0.1, 0.25)
    t = T + cdur

t = footage("s9", "access", t, ":admin · clusters · access", "Access per cluster.", "viewer · editor · cluster admins who manage only their own clusters",
            keep=[(4.0, 7.3)], shots=[(4.0, 720, 430, 1.3)], vo_lines=[("09", 0.2)])
t = footage("s10", "audit", t, ":admin · audit log", "Every action, audited.", "who, what, where, allowed or denied", keep=[(4.3, 6.9)], shots=[(4.3, *TL)])
t = checklist(t)

# act 4: AI. The question is typed for 3.6 s: jump-cut most of the typing.
ai_from = t
t = ai_title(t)
# the scripted model answers in 0.25 s: freeze on each step of the app's "thinking" stream instead
AK = [(0.3, 5.2), (7.7, 8.15)] + [("still", f"ai-think{i}", 0.6, None) for i in range(1, 5)] + [("still", "ai-think5", 0.5, None), (8.29, 13.2)]
adur = sum(it[2] if it[0] == "still" else it[1] - it[0] for it in AK)
card = kt(AK, mark_at("ai", "proposal"))
T0 = t
t = footage("s13", "ai", t, ":ai · payments-sync", "It investigates with <span class=\"brand\">your</span> permissions.", "objects · events · logs · metrics · Helm history · <span class=\"dim\">shown with a scripted model</span>",
            keep=AK, shots=[(0.35, *TL), (4.05, 850, 470, 1.45), ("ai-think1", 720, 330, 1.4), (8.3, 840, 500, 1.35), (10.6, 650, 600, 1.6), (12.2, *FULL)],
            extra_html='<div class="cap" id="s13c2">It proposes the exact change.<div class="sub"><span class="ok">You confirm</span> or <span class="bad">reject</span>. It never applies anything itself.</div></div>',
            extra_js=f'tl.to("#s13c", {{ opacity: 0, duration: 0.2 }}, T + {r(card - 0.3)});\ntl.fromTo("#s13c2", {{ opacity: 0, y: 24 }}, {{ opacity: 1, y: 0, duration: 0.35 }}, T + {r(card - 0.1)});\ntl.to("#s13c2", {{ opacity: 0, duration: 0.22 }}, T + {r(adur - 0.22)});',
            vo_lines=[("12", 0.3), ("13", max(0.3 + vo_len("12") + 0.1, card - 0.2))])
sfx("ping", T0 + card, 0.3)
t = callback(t)
t = guardrails(t)

# act 5
t = stats(t)
t = cta(t)
TOTAL = r(t)

# music: one bed from the reveal, with breaks at the permissions and AI acts
add_audio("bgm", "assets/bgm/track2.wav", music_from, TOTAL - music_from, 0.16)
BGM_ARGS = [TOTAL - music_from + 0.5, perm_from - music_from - 0.2, perm_from - music_from + 3.0, ai_from - music_from - 0.2, ai_from - music_from + 2.2]

# ---------------------------------------------------------------- write

W, H, Z = (1920, 1080, 1) if DRAFT else (3840, 2160, 2)
fonts = "\n".join(
    f'@font-face {{ font-family: "{fam}"; src: url("assets/fonts/{file}") format("woff2"); font-weight: {w}; font-style: normal; }}'
    for fam, file, w in [("Inter", f"inter-latin-{w}-normal.woff2", w) for w in (400, 500, 600, 700, 800)]
    + [("JetBrains Mono", f"jetbrains-mono-latin-{w}-normal.woff2", w) for w in (400, 500, 700)])
css = (ROOT / "capture/style.css").read_text()
page = f'''<!doctype html>
<html lang="en">
<head>
<meta charset="UTF-8" />
<meta name="viewport" content="width={W}, height={H}" />
<script src="https://cdn.jsdelivr.net/npm/gsap@3.15.0/dist/gsap.min.js"></script>
<style>
{fonts}
html, body {{ margin: 0; width: {W}px; height: {H}px; overflow: hidden; background: #08090a; }}
#root {{ position: relative; width: {W}px; height: {H}px; overflow: hidden; }}
#stage {{ position: absolute; left: 0; top: 0; width: 1920px; height: 1080px; zoom: {Z}; }}
:root {{ --fr-x: {FR_X}px; --fr-y: {FR_Y}px; --fr-w: {FR_W}px; --bar: {BAR}px; --vp-x: {VP_X}px; --vp-y: {VP_Y}px; --vp-w: {VP_W}px; --vp-h: {VP_H}px; --cap-y: {CAP_Y}px; }}
{css}
</style>
</head>
<body>
<div id="root" data-composition-id="main" data-start="0" data-duration="{TOTAL}" data-width="{W}" data-height="{H}">
<div id="stage">
{chr(10).join(html)}
</div>
{chr(10).join(audio)}
</div>
<script>
const tl = gsap.timeline({{ paused: true }});
{chr(10).join(js)}
window.__timelines = window.__timelines || {{}};
window.__timelines["main"] = tl;
tl.seek(0);
</script>
</body>
</html>
'''
out = ROOT / "index.html"  # one root composition; --draft only changes the frame size
out.write_text(page)
(ROOT / "capture/bgm-args.txt").write_text(" ".join(str(r(x)) for x in BGM_ARGS))
print(f"wrote {out.name} ({W}x{H}): {TOTAL} s; music args: {' '.join(str(r(x)) for x in BGM_ARGS)}")
