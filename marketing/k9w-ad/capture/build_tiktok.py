#!/usr/bin/env python3
"""Vertical (9:16) TikTok / Reels / Shorts cut of the k9w ad, about 45 s.

    python capture/build_tiktok.py          -> ../k9w-ad-tiktok/index.html at 1080x1920
    python capture/build_tiktok.py --2x     -> same layout rendered at 2160x3840

Same footage, freeze frames and voice lines as the landscape film (build.py). Everything that must be
read sits between y 150 and y 1550 and left of x 960, clear of the TikTok buttons and caption.
"""
import json
import sys
import wave
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent          # marketing/k9w-ad
OUT = ROOT.parent / "k9w-ad-tiktok"                    # its own HyperFrames project (assets linked)
FOOT = "assets/footage-v2"
Z = 2 if "--2x" in sys.argv else 1
W, H = 1080 * Z, 1920 * Z

def r(x):
    return round(x, 3)

def vo_len(i):
    with wave.open(str(ROOT / f"assets/vo2/vo{i}.wav")) as w:
        return w.getnframes() / w.getframerate()

def marks(clip):
    return json.loads((ROOT / FOOT / f"{clip}.marks.json").read_text())

def mark_at(clip, word):
    return next(m["at"] for m in marks(clip)["marks"] if word in m["label"].lower())

html, js, audio = ['<div id="backdrop"></div>'], [], []
_n = [0]
SFX_LEN = {"key-press": 0.4, "click-soft": 0.37, "whoosh-short": 0.6, "whoosh": 0.57, "error": 1.62, "chime": 2.5,
           "ping": 1.32, "pop": 0.5, "notification": 2.46, "glitch-1": 2.64, "impact-bass-1": 2.12,
           "impact-bass-2": 2.59, "riser": 10.0}

def add_audio(id_, src, start, dur, vol):
    audio.append(f'<audio id="{id_}" src="{src}" data-start="{r(start)}" data-duration="{r(dur)}" data-volume="{vol}"></audio>')

def sfx(name, at, vol=0.3):
    _n[0] += 1
    add_audio(f"sx{_n[0]}", f"assets/sfx/{name}.mp3", at, SFX_LEN[name], vol)

def vo(i, at):
    add_audio(f"vo{i}", f"assets/vo2/vo{i}.wav", at, vo_len(i), 1)
    return at + vo_len(i)

def section(id_, start, dur, inner):
    html.append(f'<section id="{id_}" class="clip" data-start="{r(start)}" data-duration="{r(dur)}">{inner}</section>')

def scene_js(T, code):
    js.append(f"((T) => {{\n{code}\n}})({r(T)});")

def icon(name):
    svg = (ROOT / f"assets/icons/{name}.svg").read_text()
    body = svg[svg.index(">", svg.index("<svg")) + 1: svg.rindex("</svg>")]
    return f'<svg class="ic" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round">{body}</svg>'

KEYNAMES = {"Enter": "⏎", "Escape": "Esc", "Shift+X": "⇧ X", "Control+d": "Ctrl D", "Tab": "Tab"}

# ---------------------------------------------------------------- 1. the incident (0 - 6)

TERM = [("kubectl get pods -n payments", "error: You must be logged in (Unauthorized)", "err"),
        ("export KUBECONFIG=~/Downloads/prod(1).yaml", "", ""),
        ("kubectl config current-context", "staging-eu", "warn"),
        ("kubectl logs payments-sync -p", "Error from server (Forbidden)", "err"),
        ("kubectl describe pod payments-sync", "Back-off restarting failed container", "err")]

def hook():
    lines = "".join(f'<div class="tl" id="tl{i}"><span class="pr">❯</span> <span id="cmd{i}"></span></div>'
                    + (f'<div class="to {c}" id="to{i}">{o}</div>' if o else "") for i, (cm, o, c) in enumerate(TERM))
    section("t1", 0, 6.0, f'''<div id="hook">
<div id="clock" class="mono">03:07<small>AM</small></div>
<div id="alert"><span class="dot"></span><span><b>P1</b> · payments-sync · <b>CrashLoopBackOff</b></span></div>
<div id="fails"><span class="kl">failed payments</span><span class="kv mono" id="failn">0</span></div>
<div id="term"><div class="tbar"><i></i><i></i><i></i><span>oncall@laptop — zsh</span></div><div class="tbody mono">{lines}</div></div>
<div class="toast" id="ts0"><div class="av">C</div><div><div class="tw"><b>CEO</b> #incident</div><div class="tt">Is checkout down??</div></div></div>
<div class="toast" id="ts1"><div class="av">L</div><div><div class="tw"><b>Lead</b> DM</div><div class="tt">which cluster are you on?</div></div></div>
<div id="vignette"></div><div id="flash"></div></div>''')
    code = ['''
tl.fromTo("#clock", { scale: 1.3, opacity: 0 }, { scale: 1, opacity: 1, duration: 0.5, ease: "power3.out" }, T);
tl.fromTo("#alert", { opacity: 0, y: 40 }, { opacity: 1, y: 0, duration: 0.3, ease: "back.out(2)" }, T + 0.35);
tl.fromTo("#alert", { x: 0 }, { x: 8, duration: 0.05, repeat: 7, yoyo: true, ease: "none", immediateRender: false }, T + 0.4);
tl.fromTo("#vignette", { opacity: 0 }, { opacity: 0.6, duration: 0.25, repeat: 3, yoyo: true }, T + 0.3);
tl.to("#clock", { y: -380, scale: 0.5, duration: 0.45, ease: "power3.inOut" }, T + 1.5);
tl.to("#alert", { y: -200, opacity: 0, duration: 0.35, ease: "power3.in" }, T + 1.45);
tl.fromTo(["#term", "#fails"], { opacity: 0, y: 60 }, { opacity: 1, y: 0, duration: 0.35, ease: "power3.out" }, T + 1.65);
const f = { n: 0 }; tl.fromTo(f, { n: 0 }, { n: 4812, duration: 4.0, ease: "power2.in", onUpdate: () => { document.getElementById("failn").textContent = Math.round(f.n).toLocaleString("en-US"); } }, T + 1.8);
tl.fromTo("#hook", { scale: 1 }, { scale: 1.07, duration: 4.0, ease: "power1.in" }, T + 1.8);
''']
    for i, (cm, o, c) in enumerate(TERM):
        st = 1.9 + i * 0.72
        code.append(f'''tl.fromTo("#tl{i}", {{ opacity: 0 }}, {{ opacity: 1, duration: 0.01 }}, T + {r(st)});
const c{i} = {{ n: 0 }}; const s{i} = {json.dumps(cm)};
tl.fromTo(c{i}, {{ n: 0 }}, {{ n: s{i}.length, duration: 0.3, ease: "none", onUpdate: () => {{ document.getElementById("cmd{i}").textContent = s{i}.slice(0, Math.round(c{i}.n)); }} }}, T + {r(st)});''')
        sfx("key-press", st, 0.18)
        if o:
            code.append(f'tl.fromTo("#to{i}", {{ opacity: 0 }}, {{ opacity: 1, duration: 0.1 }}, T + {r(st + 0.38)});')
            if c == "err":
                code.append(f'tl.fromTo("#term", {{ x: 0 }}, {{ x: {5 + i * 2}, duration: 0.04, repeat: 5, yoyo: true, ease: "none", immediateRender: false }}, T + {r(st + 0.38)});')
                sfx("error", st + 0.38, 0.14)
    for i, at in enumerate((3.4, 4.6)):
        code.append(f'tl.fromTo("#ts{i}", {{ opacity: 0, x: 300 }}, {{ opacity: 1, x: 0, duration: 0.3, ease: "back.out(1.6)" }}, T + {at});')
        sfx("pop", at, 0.35)
    code.append('''tl.fromTo("#hook", { x: 0 }, { x: 14, duration: 0.04, repeat: 9, yoyo: true, ease: "none", immediateRender: false }, T + 5.35);
tl.fromTo("#flash", { opacity: 0 }, { opacity: 0.85, duration: 0.06, yoyo: true, repeat: 3, ease: "none" }, T + 5.55);''')
    scene_js(0, "\n".join(code))
    sfx("impact-bass-2", 0.05, 0.4)
    sfx("notification", 0.35, 0.45)
    sfx("riser", 1.4, 0.2)
    sfx("glitch-1", 5.5, 0.35)
    vo("01", 0.25)

    section("t2", 6.0, 3.6, '<div id="line"><div id="l1">Your best tool lives in one terminal.</div><div id="l2" class="brand">Your team doesn\'t.</div></div>')
    scene_js(6.0, '''
tl.fromTo("#l1", { opacity: 0, y: 30, filter: "blur(10px)" }, { opacity: 1, y: 0, filter: "blur(0px)", duration: 0.45, ease: "power3.out" }, T + 0.15);
tl.fromTo("#l2", { opacity: 0, y: 30, filter: "blur(10px)" }, { opacity: 1, y: 0, filter: "blur(0px)", duration: 0.45, ease: "power3.out" }, T + 1.45);
tl.to("#line", { opacity: 0, duration: 0.2 }, T + 3.35);''')
    vo("02", 6.15)

    section("t3", 9.6, 4.6, '<div id="wipe"></div><div id="rv"><img id="logo" src="assets/logo.svg" alt="k9w logo" /><div id="name">k9w</div><div id="tag">The k9s workflow.<br /><span class="brand">In a browser tab.</span></div></div>')
    scene_js(9.6, '''
tl.fromTo("#wipe", { yPercent: 100 }, { yPercent: 0, duration: 0.28, ease: "power3.in" }, T);
tl.to("#wipe", { yPercent: -100, duration: 0.32, ease: "power3.out" }, T + 0.3);
tl.fromTo("#logo", { opacity: 0, scale: 0.2, rotation: -25 }, { opacity: 1, scale: 1, rotation: 0, duration: 0.55, ease: "back.out(2)" }, T + 0.35);
tl.fromTo("#name", { opacity: 0, y: 40, scale: 1.25 }, { opacity: 1, y: 0, scale: 1, duration: 0.5, ease: "power3.out" }, T + 0.6);
tl.fromTo("#tag", { opacity: 0, y: 30 }, { opacity: 1, y: 0, duration: 0.4, ease: "power3.out" }, T + 1.1);
tl.fromTo("#rv", { scale: 1 }, { scale: 1.06, duration: 4.0, ease: "none" }, T + 0.35);
tl.to("#rv", { opacity: 0, duration: 0.25 }, T + 4.35);''')
    sfx("impact-bass-1", 9.9, 0.55)
    vo("03", 9.75)
    return 14.2

# ---------------------------------------------------------------- footage, vertical frame

FX, FY, FW, BAR = 30, 680, 1020, 34
VW = FW - 2
K = VW / 1440
VH = round(855 * K, 1)
VX, VY = FX + 1, FY + BAR + 1

def kt(keep, s):
    off = 0.0
    for it in keep:
        if it[0] != "still" and it[0] <= s <= it[1]:
            return off + s - it[0]
        off += it[2] if it[0] == "still" else it[1] - it[0]
    return None

def footage(sid, clip, T, url, title, sub, keep, shots, vo_lines=(), extra_html="", extra_js=""):
    seg = lambda it: it[2] if it[0] == "still" else it[1] - it[0]
    dur = sum(seg(it) for it in keep)
    ft = lambda s: kt(keep, s)
    still_at, media, off = {}, [], 0.0
    for j, it in enumerate(keep):
        if it[0] == "still":
            still_at[it[1]] = off
            media.append(f'<img class="clip fv" data-start="{r(T + off)}" data-duration="{r(it[2])}" src="{FOOT}/stills/{it[1]}.jpg" alt="" />')
            if it[3]:
                sfx(it[3], T + off, 0.3)
        else:
            media.append(f'<video id="{sid}v{j}" class="clip fv" data-start="{r(T + off)}" data-duration="{r(it[1] - it[0])}" data-media-start="{r(it[0])}" src="{FOOT}/{clip}.mp4" muted playsinline></video>')
        off += seg(it)
    section(sid, T, dur, f'<div class="cap" id="{sid}c">{title}<div class="sub">{sub}</div></div>'
                         f'<div class="frame" id="{sid}f"><div class="bar"><i></i><i></i><i></i><span>{url}</span></div></div>{extra_html}')
    html.append(f'<div class="vp" id="{sid}vp"><div class="cam" id="{sid}cam">{"".join(media)}</div></div>')
    code = [f'''tl.fromTo(["#{sid}f", "#{sid}vp"], {{ opacity: 0, y: 60, scale: 0.96 }}, {{ opacity: 1, y: 0, scale: 1, duration: 0.4, ease: "power3.out" }}, T);
tl.fromTo("#{sid}cam", {{ x: 0, y: 0, scale: 1 }}, {{ x: 0, y: 0, scale: 1, duration: 0.01 }}, T);
tl.fromTo("#{sid}c", {{ opacity: 0, y: -30 }}, {{ opacity: 1, y: 0, duration: 0.35, ease: "power3.out" }}, T + 0.1);
tl.to(["#{sid}f", "#{sid}vp", "#{sid}c"], {{ opacity: 0, duration: 0.2 }}, T + {r(dur - 0.2)});''']
    off = 0.0
    for i, it in enumerate(keep[:-1]):
        off += seg(it)
        if it[0] != "still" and keep[i + 1][0] != "still":
            code.append(f'tl.fromTo("#{sid}vp", {{ filter: "brightness(1.8)" }}, {{ filter: "brightness(1)", duration: 0.2, immediateRender: false }}, T + {r(off)});')
    for (st, cx, cy, z) in shots:
        at = still_at.get(st) if isinstance(st, str) else ft(st)
        if at is None:
            continue
        tx = min(0, max(VW - z * VW, VW / 2 - z * cx * K))
        ty = min(0, max(VH - z * VH, VH / 2 - z * cy * K))
        code.append(f'tl.to("#{sid}cam", {{ x: {r(tx)}, y: {r(ty)}, scale: {r(z)}, duration: 0.8, ease: "power2.inOut" }}, T + {r(at)});')
    # keycaps under the frame: ":" or "/" + typed text become one cap that types along, ⏎ on Enter
    raw = [(ft(k["at"]), str(k["key"])) for k in marks(clip).get("keys", []) if ft(k["at"]) is not None and ft(k["at"]) < dur - 0.2]
    caps, i = [], 0
    while i < len(raw):
        at, name = raw[i]
        if name in (":", "/") and i + 1 < len(raw) and len(raw[i + 1][1]) > 1 and raw[i + 1][1] not in KEYNAMES and raw[i + 1][0] - at < 0.8:
            txt, t_end, ent, j = name + raw[i + 1][1], raw[i + 1][0] + 0.06 * len(raw[i + 1][1]), None, i + 2
            if j < len(raw) and raw[j][1] == "Enter" and raw[j][0] - raw[i + 1][0] < 2.5:
                t_end, ent, j = min(raw[j][0] - 0.05, raw[i + 1][0] + 1.2), raw[j][0], j + 1
            caps.append((at, txt, t_end, ent))
            i = j
            continue
        if len(name) <= 14 and not name.startswith("<"):
            caps.append((at, KEYNAMES.get(name, name), None, None))
        i += 1
    for i, (at, label, t_end, ent) in enumerate(caps):
        kid = f"{sid}k{i}"
        nxt = caps[i + 1][0] if i + 1 < len(caps) else dur
        kd = min(nxt - at, (ent if ent is not None else (t_end or at)) - at + 1.0, dur - at)
        if kd < 0.12:
            continue
        if t_end is None:
            html.append(f'<div class="kc clip" id="{kid}" data-start="{r(T + at)}" data-duration="{r(kd)}"><span>{label}</span></div>')
        else:
            html.append(f'<div class="kc clip" id="{kid}" data-start="{r(T + at)}" data-duration="{r(kd)}"><span><b id="{kid}t">{label[0]}</b><i id="{kid}e"> ⏎</i></span></div>')
            code.append(f'''const {kid}s = {json.dumps(label)}; const {kid}o = {{ n: 1 }};
tl.fromTo({kid}o, {{ n: 1 }}, {{ n: {kid}s.length, duration: {r(max(0.1, t_end - at - 0.15))}, ease: "none", onUpdate: () => {{ document.getElementById("{kid}t").textContent = {kid}s.slice(0, Math.round({kid}o.n)); }} }}, T + {r(at + 0.15)});
tl.fromTo("#{kid}e", {{ opacity: 0 }}, {{ opacity: {1 if ent is not None else 0}, duration: 0.08 }}, T + {r(ent if ent is not None else at)});''')
            if ent is not None:
                sfx("key-press", T + ent, 0.22)
        code.append(f'tl.fromTo("#{kid} span", {{ opacity: 0, scale: 0.6, y: 20 }}, {{ opacity: 1, scale: 1, y: 0, duration: 0.16, ease: "back.out(3)" }}, T + {r(at)});')
        sfx("key-press", T + at, 0.22)
    code.append(extra_js)
    scene_js(T, "\n".join(code))
    sfx("whoosh-short", T - 0.1, 0.25)
    for (i, at) in vo_lines:
        vo(i, T + at)
    return T + dur

# ---------------------------------------------------------------- build

t = hook()
music_from = 9.6

KK = [(0.5, 9.1)]
kat = lambda pred: kt(KK, next(k["at"] for k in marks("keys")["keys"] if pred(k["key"])))
t = footage("t4", "keys", t, "k9w · ns/shop/pods", "The k9s keys<br />you already know.", "in a browser tab, for the whole team", KK,
            shots=[(0.55, 0, 260, 1.75), (3.9, 0, 300, 1.5)],
            vo_lines=[("04a", 0.15), ("04b", kat(lambda s: s == "/")), ("04c", kat(lambda s: s == "l")), ("04d", kat(lambda s: "Shift" in s))])

RK = [(3.6, 5.95), (6.84, 8.5)]
deny = kt(RK, mark_at("rbac-denied", "forbid"))
t = footage("t5", "rbac-denied", t, "signed in as demo-viewer", "A viewer tries<br />to delete a pod.", "<span class=\"brand\">Kubernetes RBAC</span> decides, not k9w", RK,
            shots=[(3.6, 720, 430, 1.3)],
            extra_html='<div id="deny"><b>✗ Forbidden (403)</b><span>decided by Kubernetes RBAC</span></div>',
            extra_js=f'tl.fromTo("#deny", {{ opacity: 0, scale: 0.7 }}, {{ opacity: 1, scale: 1, duration: 0.35, ease: "back.out(2.2)" }}, T + {r(deny + 0.2)});',
            vo_lines=[("07", 0.3)])
sfx("error", t - sum(b - a for a, b in RK) + deny, 0.35)

AK = [(3.5, 5.2), (7.7, 8.15)] + [("still", f"ai-think{i}", 0.45, None) for i in range(1, 6)] + [(8.29, 9.6), (11.0, 12.9)]
adur = sum(it[2] if it[0] == "still" else it[1] - it[0] for it in AK)
card = kt(AK, mark_at("ai", "proposal"))
T0 = t
t = footage("t6", "ai", t, ":ai · payments-sync", "Ask the on-call AI.", "it reads with <span class=\"brand\">your</span> permissions · scripted model shown", AK,
            shots=[(3.5, 0, 260, 1.75), (4.05, 840, 430, 1.6), ("ai-think1", 840, 520, 1.6), (8.29, 840, 495, 1.6), (11.0, 840, 470, 1.6)],
            extra_html='<div class="cap" id="t6c2">It proposes the fix.<br /><span class="brand">You decide.</span><div class="sub">confirm or reject · it never applies anything itself</div></div>',
            extra_js=f'tl.to("#t6c", {{ opacity: 0, duration: 0.2 }}, T + {r(card - 0.25)});\ntl.fromTo("#t6c2", {{ opacity: 0, y: -30 }}, {{ opacity: 1, y: 0, duration: 0.35 }}, T + {r(card - 0.05)});\ntl.to("#t6c2", {{ opacity: 0, duration: 0.2 }}, T + {r(adur - 0.2)});',
            vo_lines=[("12", 0.2), ("13", max(0.2 + vo_len("12") + 0.1, card - 0.1))])
sfx("ping", T0 + card, 0.3)

# guardrails, three big lines
T = t
dur = 6.6
rows = [("eye", "Reads only", "no shell, no writes"), ("shield-ban", "Refuses to escalate", "enforced by the server"),
        ("lock-keyhole", "Never touches RBAC", "no Roles, bindings or tokens"), ("house", "Runs on your model", "Ollama / vLLM in your network")]
section("t7", T, dur, '<div id="gt">An AI that <span class="brand">can\'t</span><br />touch prod.</div><div id="gl">'
        + "".join(f'<div class="gr">{icon(i)}<div><b>{h}</b><span>{p}</span></div></div>' for i, h, p in rows) + '</div>')
scene_js(T, '''
tl.fromTo("#gt", { opacity: 0, y: 30 }, { opacity: 1, y: 0, duration: 0.35, ease: "power3.out" }, T);
tl.fromTo("#gl .gr", { opacity: 0, x: -60 }, { opacity: 1, x: 0, duration: 0.3, stagger: 1.25, ease: "back.out(1.6)" }, T + 0.5);
tl.to(["#gt", "#gl"], { opacity: 0, duration: 0.2 }, T + 6.4);''')
for i in range(4):
    sfx("click-soft", T + 0.5 + i * 1.25, 0.3)
vo("14", T + 0.35)
t = T + dur

# CTA
T = t
dur = 5.0
section("t8", T, dur, '''<div id="cta"><img id="cl" src="assets/logo.svg" alt="k9w logo" /><div id="cu">k9w<span class="brand">.dev</span></div>
<div id="cs">Fast for you.<br /><span class="brand">Safe for your team.</span></div><div id="repo"><svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M15 22v-4a4.8 4.8 0 0 0-1-3.5c3 0 6-2 6-5.5.08-1.25-.27-2.48-1-3.5.28-1.15.28-2.35 0-3.5 0 0-1 0-3 1.5-2.64-.5-5.36-.5-8 0C6 2 5 2 5 2c-.3 1.15-.3 2.35 0 3.5A5.403 5.403 0 0 0 4 9c0 3.5 3 5.5 6 5.5-.39.49-.68 1.05-.85 1.65-.17.6-.22 1.23-.15 1.85v4"/><path d="M9 18c-4.51 2-5-2-7-2"/></svg><span>github.com/<b>QuanBlue/k9w</b></span></div><div id="cm">Open source · Apache-2.0</div>
<div id="legal">Inspired by k9s. Not affiliated with k9s.<br />Early development (v0.1).</div></div>''')
scene_js(T, '''
tl.fromTo("#cl", { opacity: 0, scale: 0.3, rotation: 20 }, { opacity: 1, scale: 1, rotation: 0, duration: 0.5, ease: "back.out(2)" }, T);
tl.fromTo("#cu", { opacity: 0, y: 30, scale: 1.2 }, { opacity: 1, y: 0, scale: 1, duration: 0.45, ease: "power3.out" }, T + 0.25);
tl.fromTo("#cs", { opacity: 0, y: 20 }, { opacity: 1, y: 0, duration: 0.4 }, T + 0.8);
tl.fromTo("#repo", { opacity: 0, y: 20, scale: 0.9 }, { opacity: 1, y: 0, scale: 1, duration: 0.4, ease: "back.out(1.6)" }, T + 1.15);
tl.fromTo(["#cm", "#legal"], { opacity: 0 }, { opacity: 1, duration: 0.3 }, T + 1.4);
tl.fromTo("#cta", { scale: 1 }, { scale: 1.04, duration: 4.6, ease: "none" }, T + 0.3);''')
sfx("impact-bass-2", T - 0.2, 0.45)
vo("16", T + 0.6)
TOTAL = r(T + dur)

add_audio("bgm", "assets/bgm/track-tiktok.wav", music_from, TOTAL - music_from, 0.16)

CSS = (ROOT / "capture/style_tiktok.css").read_text()
fonts = "\n".join(f'@font-face {{ font-family: "{f}"; src: url("assets/fonts/{n}") format("woff2"); font-weight: {w}; }}'
                  for f, n, w in [("Inter", f"inter-latin-{w}-normal.woff2", w) for w in (400, 500, 600, 700, 800)]
                  + [("JetBrains Mono", f"jetbrains-mono-latin-{w}-normal.woff2", w) for w in (400, 500, 700)])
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
#stage {{ position: absolute; left: 0; top: 0; width: 1080px; height: 1920px; zoom: {Z}; }}
:root {{ --fx: {FX}px; --fy: {FY}px; --fw: {FW}px; --bar: {BAR}px; --vx: {VX}px; --vy: {VY}px; --vw: {VW}px; --vh: {VH}px; }}
{CSS}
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
OUT.mkdir(exist_ok=True)
(OUT / "index.html").write_text(page)
print(f"wrote {OUT / 'index.html'} ({W}x{H}): {TOTAL} s; music {r(TOTAL - music_from + 0.5)} s")
