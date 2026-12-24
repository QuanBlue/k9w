#!/usr/bin/env python3
"""The vertical cut (1080x1920) for TikTok, Shorts and Reels: python short.py -> short/index.html
It takes the drawings, the phone, the messages, the voice and the recordings from film.html and assets/, and gives them
their own layout and timing. Then: npx hyperframes render short
With --full it has every feature of the long film (short-full.html): python short.py --full -> short-full/index.html
With --minute: the story and five features in about a minute -> short-minute/index.html"""
import json, re, shutil, subprocess, sys
from pathlib import Path
import score, phone
MINUTE = "--minute" in sys.argv; FULL = MINUTE or "--full" in sys.argv; O = Path("short-minute" if MINUTE else "short-full" if FULL else "short"); (O / "assets").mkdir(parents=True, exist_ok=True)
dur = lambda f: float(subprocess.check_output(["ffprobe", "-v", "error", "-show_entries", "format=duration", "-of", "csv=p=0", f]))
F = Path("film.html").read_text(); L = {l[0]: l for l in json.loads(Path("lines.json").read_text())}
# line, gap before it, least time until the next one
W = [("a1", .3, 0), ("a2", .35, 0), ("b5", 2.15, 2.9), ("c1", 1.2, 0), ("c2", .4, 0), ("d1", .45, 3.2), ("m1", .1, 4.9), ("m3", .1, 3.3), ("p1", .1, 4.1), ("h1", .1, 2.2), ("k2", .1, 2.5), ("l1", .1, 0)]
if MINUTE:
    L["t1"][1:3] = ["The traffic map shows who calls who, and where it breaks.", "Traffic map cho thấy ai gọi ai, và đứt ở đâu."]
    W = [(i, g, dict(b5=2.7, d1=3.1, m1=4.7, m3=3.1, p1=3.9, h1=2.3, k2=2.4).get(i, m)) for i, g, m in W[:10]] + [("t1", .1, 4.3), ("f1", .1, 3.5), ("i1", .1, 2.1), ("i1b", .1, 2.), ("i1c", .1, 3.1), ("i2", .1, 5.6), ("j1", .1, 0), ("k2", .5, 2.4), ("l1", .1, 0)]
elif FULL:
    MIN = json.loads(re.search(r"^MIN = (.*)$", Path("build.py").read_text(), re.M)[1]) | {"q1": 6.6}
    W = [(i, l[4], MIN.get(i, 0)) for i, l in L.items()]
V, t, least = {}, 0., 0.
for i, gap, m in W:
    a = max(t + gap, least); d = dur(f"assets/vo/{i}.mp3"); V[i] = dict(s=round(a, 3), e=round(a + d, 3), t=L[i][1]); t = a + d; least = a + m
S = lambda i: V[i]["s"]; E = lambda i: V[i]["e"]; TOT = round(t + 1.6, 2); drop = S("d1") - .3; buzz = S("a2") - .45; call = E("a2") + .3; up = S("b1") - .12 if "b1" in V else S("b5") - .85; soft = S("k1") - .35 if "k1" in V else S("k2") - .3; stop = S("c1") - .55
for d in ("bgm", "clips"): (O / "assets" / d).mkdir(exist_ok=True)
for d in ("fonts", "sfx", "vo"): shutil.copytree(f"assets/{d}", O / "assets" / d, dirs_exist_ok=True)
for f in ("logo.svg", "gsap.min.js"): shutil.copy(f"assets/{f}", O / "assets" / f)
B = str(O / "assets/bgm"); far = TOT + 9
score.make(dict(total=TOT, buzz=buzz, panic=up, call=call, stop=stop, breathe=S("c1") - .15, drop=drop, hits=[S(x) - .12 for x in ("b1", "b2", "b3", "b4", "b5")] if "b1" in V else [up, S("b5") - .1], back=S("h1") - .2 if FULL else far, feat=S("e1" if "e1" in V else "t1" if FULL else "m1") - .1, stamp=S("j1") - .1 if FULL else far, soft=soft, end=S("l1") - .25, vo=[(v["s"], v["e"]) for v in V.values()]), f"{B}/track.wav")
phone.ring(up - call, .9, f"{B}/ring.wav"); phone.alert(f"{B}/alert.wav")
A = [("bgm", "bgm/track.wav", 0, TOT, .26)] + [(f"ph{n}", f"bgm/{f}.wav", a, dur(f"{B}/{f}.wav"), v) for n, (f, a, v) in enumerate((("alert", buzz, .34), ("alert", S("a2") + .62, .3), ("ring", call, .36), ("alert", S("m1") + .1, .2)))]
A += [(f"sx{n}", f"sfx/{f}.mp3", a, min(dur(f"assets/sfx/{f}.mp3"), 2.4 if f == "typing" else 9), v) for n, (f, a, v) in enumerate([("whoosh-short", up, .18), ("typing", S("b5"), .13), ("pop", S("c2") + .1, .22), ("impact-bass-1", drop, .13), ("whoosh", S("m1") - .3, .17), ("click-soft", S("m1") + 2.6, .4), ("pop", S("m3") - .05, .22), ("click-soft", S("p1") + 2.6, .4), ("whoosh-short", S("h1") - .15, .16), ("chime", S("l1") - .25, .18)] + [(f, S(i) + d, v) for f, i, d, v in [("error", "b3", 1.25, .13), ("typing", "b4", 0, .13), ("error", "b4", 1.5, .12), ("typing", "q1", .1, .12), ("pop", "q2", .1, .18), ("pop", "q2", 2, .18), ("error", "t1", 2.4, .13), ("typing", "i2", 1.8, .12), ("typing", "i2", 3.3, .12)] + [("whoosh-short", i, -.15, .1) for i in ("d2", "e1", "q1", "t0", "f1", "i0", "i2")] + [("impact-bass-2", "j1", x, .075) for x in (-.1, 1.2, 2.5)] if i in V])]
A += [(f"vo_{i}", f"vo/{i}.mp3", S(i), E(i) - S(i), 1) for i in V]
audio = "\n".join(f'<audio id="{i}" src="assets/{f}" data-start="{max(0, a):.3f}" data-duration="{min(d, TOT - a):.3f}" data-volume="{v * .87:.3f}"></audio>' for i, f, a, d, v in A)
def clip(n, a0, end, *ps, src=None):
    d = end - a0; ps = [(a, b, x or d - sum(p[2] for p in ps)) for a, b, x in ps]
    g = "".join(f"[0:v]trim={a}:{b},setpts=(PTS-STARTPTS)*{x / (b - a):.5f}[v{k}];" for k, (a, b, x) in enumerate(ps)) + "".join(f"[v{k}]" for k in range(len(ps)))
    subprocess.run(["ffmpeg", "-v", "error", "-y", "-i", f"capture/raw/{src or n}.mp4", "-filter_complex", g + f"concat=n={len(ps)}:v=1,fps=30,tpad=stop_mode=clone:stop_duration=0.5[o]", "-map", "[o]", "-t", f"{d + .2:.3f}", "-c:v", "libx264", "-crf", "17", "-preset", "veryfast", "-pix_fmt", "yuv420p", "-g", "15", str(O / f"assets/clips/{n}.mp4")], check=True)
    return f'<video id="v-{n}" class="clip" src="assets/clips/{n}.mp4" data-start="{a0:.3f}" data-duration="{d:.3f}" data-media-start="0" muted playsinline style="display:block;width:100%"></video>'
aim = clip("aim", S("p1") - .2, S("h1") + .2, (6.95, 9.34, 2.8), (9.34, 11.6, 0)); backm = clip("backm", S("h1") - .2, S(list(V)[list(V).index("h1") + 1]) + .1, (.9, 3.9, 0))
# ---- pieces of the long film
css = re.search(r"<style>(.*?)</style>", F, re.S)[1]
def scene(i): a = F.index(f'<div class="sc" id="{i}"'); b = min(x for x in (F.find('\n<div class="sc" id="', a + 9), F.find('\n<div id="hud"', a + 9)) if x > 0); return F[a:b]
room = scene("room").replace('<rect width="1920" height="1080" fill="url(#wall)"/>', '<rect x="-200" y="-500" width="2320" height="1580" fill="url(#wall)"/>', 1)
b5 = scene("b5"); svg5 = re.search(r"<svg.*?</svg>", b5, re.S)[0].replace('<rect width="1920" height="1080" fill="url(#wall)"/>', '<rect x="-200" y="-700" width="2320" height="1780" fill="url(#wall)"/>', 1)
term = b5[b5.index('<div id="term"'):]; term = re.sub(r"left:960px;top:420px;width:780px", "left:60px;top:520px;width:960px", term); term = term[:term.index("</div></div></div>") + 12]
ph = lambda i, inner=None: (lambda x: x if inner is None else x[:x.index('<div class="wall">')] + inner + x[x.index('<div class="sb">'):])(F[F.index('<div class="ip" id="ph-tg"'):F.index('<div id="big"></div>')].replace('id="ph-tg"', f'id="ph-{i}"'))
app = lambda v, x=None: f'<div class="app">{v}</div>'
extra = {"HTML": "", "JS": ""}
js = F[F.rindex("<script>"):]; helpers = js[js.index("const say="):js.index("// ---------- subtitles")]; slabs = js[js.index("{const n=26"):js.index("// ---------- 1. calm")]
run = re.search(r'\$\("#rows"\)\.innerHTML=.*?join\("\\n"\);', js, re.S)[0]
log = json.loads(Path("capture/telegram.json").read_text()); k = next(m["id"] for m in log if "Cause" in m["p"]["text"] and m["op"] == "edit")
tidy = lambda t: t.replace("[default] ", "").replace("127.0.0.1:18210", "k9w.example.com").replace("11 restarts", "3 restarts")
TG = dict(alert=tidy(next(m["p"]["text"] for m in log if "Crash loop" in m["p"]["text"])), steps=[tidy(m["p"]["text"]) for m in log if m["id"] == k])
if FULL:
    x = Path("short-full.html").read_text(); extra = dict(HTML=x[:x.index("<!--JS-->")], JS=x[x.index("<!--JS-->") + 9:])
    box = lambda R, y: f'<div class="abs" style="left:{R[0]}px;top:{R[1]}px;width:{R[2] - R[0]}px">{y}</div>'
    img = lambda n, i="": f'<img src="assets/ui/{n}.webp" alt="" {i} style="display:block;width:100%">'
    shutil.copytree("assets/ui", O / "assets/ui", dirs_exist_ok=True)
    tm = clip("tm", S("t1") - .2, S("f1") + .3, (.2, 1.7, 2.15), (1.7, 3.2, 1.1), (3.2, 4.4, 0)); dbg = clip("dbgm", S("i2") - .2, S("j1") + .3, (.05, .4, 1.65), (.4, 6.2, 0))
    nx = lambda i: S(list(V)[list(V).index(i) + 1]); aimq = "" if "q1" not in V else clip("aimq", S("q1") - .2, S("q2") + .3, (.15, 1.15, 1.5), (1.15, 5.2, 2.9), (5.2, 6.4, 0), src="aim")
    ask = [m for m in json.loads(Path("capture/telegram-ask.json").read_text()) if m["op"] != "typing"]
    b2 = scene("b2").replace('<rect width="1920" height="1080" fill="url(#wall)"/>', '<rect x="-200" y="-900" width="2320" height="1700" fill="url(#wall)"/>', 1).replace('<path d="M0 770H1920V1080H0Z" fill="url(#wood)"/>', '<path d="M0 770H1920V2000H0Z" fill="url(#wood)"/>', 1)
    dev = scene("dev"); pc = dev[dev.index('<div id="pc"'):dev.index('<div id="mob"')]; mob = dev[dev.index('<div id="mob"'):]; mob = mob[:mob.rindex("</div></div>")]
    slabs += js[js.index("{const n=34"):js.index("const q=e(")] + "}"
    two = ph("ak").replace('id="chat"', 'id="chat2"').replace('id="mem"', 'id="mem2"').replace('id="typ"', 'id="typ2"').replace("<b>3:08</b>", "<b>9:02</b>")
    R = dict(B2=b2, PC=pc, MOB=mob, PHONE_AK=two, PHONE_AI=ph("ai", app(aimq)).replace("<b>3:08</b>", "<b>9:01</b>"), OV=f'<img src="assets/ui/ov.webp" alt="" style="display:block;width:2240px">', TM=box((486, 386, 2046), tm), XR=box((24, 326, 1600), img("xray")),
             F1=box((1064, 498, 1550), img("rs-table", 'id="rs1"')) + box((480, 356, 1602), img("rs-apply", 'id="rs2"')), F2=box((0, 0, 860), dbg) + box((0, 0, 860), img("dbgm-form", 'id="dbf"')), ASK=json.dumps(dict(q=ask[0]["p"]["text"], steps=[tidy(m["p"]["text"]) for m in ask[1:]]), ensure_ascii=False))
    for a, b in R.items(): extra = {k: v.replace(f"@@{a}@@", b) for k, v in extra.items()}
h = Path("short.html").read_text()
h = h.replace("@@EXTRA_HTML@@", extra["HTML"]).replace("@@EXTRA_JS@@", extra["JS"])
for a, b in dict(CSS=css, ROOM=room, SVG5=svg5, TERM=term, CALL=scene("call"), PHONE_TG=ph("tg"), PHONE_FX=ph("fx", app(aim)).replace("<b>3:08</b>", "<b>3:10</b>"), PHONE_UP=ph("up", app(backm)).replace("<b>3:08</b>", "<b>3:11</b>"), HELPERS=helpers, SLABS=slabs, ROWS=run, V=json.dumps(V), TG=json.dumps(TG, ensure_ascii=False), TOT=str(TOT), DROP=f"{drop:.3f}", AUDIO=audio).items(): h = h.replace(f"@@{a}@@", b)
(O / "index.html").write_text(h); print("total", TOT, {i: v["s"] for i, v in V.items()})
ts = lambda x: f"{int(x // 3600):02}:{int(x // 60 % 60):02}:{int(x % 60):02},{int(x * 1000 % 1000):03}"
for lang, c in (("en", 1), ("vi", 2)): Path(f"subs/{O}.{lang}.srt".replace("subs/", "subs/k9w-")).write_text("\n".join(f"{n}\n{ts(S(i))} --> {ts(max(E(i) + .15, S(i) + .9))}\n{L[i][c]}\n" for n, i in enumerate(V, 1)))
