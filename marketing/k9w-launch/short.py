#!/usr/bin/env python3
"""The vertical cut (1080x1920) for TikTok, Shorts and Reels: python short.py -> short/index.html
It takes the drawings, the phone, the messages, the voice and the recordings from film.html and assets/, and gives them
their own layout and timing. Then: npx hyperframes render short"""
import json, re, shutil, subprocess
from pathlib import Path
import score, phone
O = Path("short"); (O / "assets").mkdir(parents=True, exist_ok=True)
dur = lambda f: float(subprocess.check_output(["ffprobe", "-v", "error", "-show_entries", "format=duration", "-of", "csv=p=0", f]))
F = Path("film.html").read_text(); L = {l[0]: l for l in json.loads(Path("lines.json").read_text())}
# line, gap before it, least time until the next one
W = [("a1", .3, 0), ("a2", .35, 0), ("b5", 2.15, 2.9), ("c1", 1.2, 0), ("c2", .4, 0), ("d1", .45, 3.2), ("m1", .1, 4.9), ("m3", .1, 3.3), ("p1", .1, 4.1), ("h1", .1, 2.2), ("k2", .1, 2.5), ("l1", .1, 0)]
V, t, least = {}, 0., 0.
for i, gap, m in W:
    a = max(t + gap, least); d = dur(f"assets/vo/{i}.mp3"); V[i] = dict(s=round(a, 3), e=round(a + d, 3), t=L[i][1]); t = a + d; least = a + m
S = lambda i: V[i]["s"]; E = lambda i: V[i]["e"]; TOT = round(t + 1.6, 2); drop = S("d1") - .3; buzz = S("a2") - .45; call = E("a2") + .3; up = S("b5") - .85; stop = S("c1") - .55
for d in ("bgm", "clips"): (O / "assets" / d).mkdir(exist_ok=True)
for d in ("fonts", "sfx", "vo"): shutil.copytree(f"assets/{d}", O / "assets" / d, dirs_exist_ok=True)
for f in ("logo.svg", "gsap.min.js"): shutil.copy(f"assets/{f}", O / "assets" / f)
B = str(O / "assets/bgm"); far = TOT + 9
score.make(dict(total=TOT, buzz=buzz, panic=up, call=call, stop=stop, breathe=S("c1") - .15, drop=drop, hits=[up, S("b5") - .1], back=far, feat=S("m1") - .1, stamp=far, soft=S("k2") - .3, end=S("l1") - .25, vo=[(v["s"], v["e"]) for v in V.values()]), f"{B}/track.wav")
phone.ring(up - call, .9, f"{B}/ring.wav"); phone.alert(f"{B}/alert.wav")
A = [("bgm", "bgm/track.wav", 0, TOT, .26)] + [(f"ph{n}", f"bgm/{f}.wav", a, dur(f"{B}/{f}.wav"), v) for n, (f, a, v) in enumerate((("alert", buzz, .34), ("alert", S("a2") + .62, .3), ("ring", call, .36), ("alert", S("m1") + .1, .2)))]
A += [(f"sx{n}", f"sfx/{f}.mp3", a, min(dur(f"assets/sfx/{f}.mp3"), 2.4 if f == "typing" else 9), v) for n, (f, a, v) in enumerate([("whoosh-short", up, .18), ("typing", S("b5"), .13), ("pop", S("c2") + .1, .22), ("impact-bass-1", drop, .13), ("whoosh", S("m1") - .3, .17), ("click-soft", S("m1") + 2.6, .4), ("pop", S("m3") - .05, .22), ("click-soft", S("p1") + 2.6, .4), ("whoosh-short", S("h1") - .15, .16), ("chime", S("l1") - .25, .18)])]
A += [(f"vo_{i}", f"vo/{i}.mp3", S(i), E(i) - S(i), 1) for i in V]
audio = "\n".join(f'<audio id="{i}" src="assets/{f}" data-start="{max(0, a):.3f}" data-duration="{min(d, TOT - a):.3f}" data-volume="{v * .87:.3f}"></audio>' for i, f, a, d, v in A)
def clip(n, a0, end, *ps):
    d = end - a0; ps = [(a, b, x or d - sum(p[2] for p in ps)) for a, b, x in ps]
    g = "".join(f"[0:v]trim={a}:{b},setpts=(PTS-STARTPTS)*{x / (b - a):.5f}[v{k}];" for k, (a, b, x) in enumerate(ps)) + "".join(f"[v{k}]" for k in range(len(ps)))
    subprocess.run(["ffmpeg", "-v", "error", "-y", "-i", f"capture/raw/{n}.mp4", "-filter_complex", g + f"concat=n={len(ps)}:v=1,fps=30,tpad=stop_mode=clone:stop_duration=0.5[o]", "-map", "[o]", "-t", f"{d + .2:.3f}", "-c:v", "libx264", "-crf", "17", "-preset", "veryfast", "-pix_fmt", "yuv420p", "-g", "15", str(O / f"assets/clips/{n}.mp4")], check=True)
    return f'<video id="v-{n}" class="clip" src="assets/clips/{n}.mp4" data-start="{a0:.3f}" data-duration="{d:.3f}" data-media-start="0" muted playsinline style="display:block;width:100%"></video>'
aim = clip("aim", S("p1") - .2, S("h1") + .2, (6.95, 9.34, 2.8), (9.34, 11.6, 0)); backm = clip("backm", S("h1") - .2, S("k2") + .1, (.9, 3.9, 0))
# ---- pieces of the long film
css = re.search(r"<style>(.*?)</style>", F, re.S)[1]
def scene(i): a = F.index(f'<div class="sc" id="{i}"'); b = min(x for x in (F.find('\n<div class="sc" id="', a + 9), F.find('\n<div id="hud"', a + 9), F.find("\n</div>\n", a + 9)) if x > 0); return F[a:b]
room = scene("room").replace('<rect width="1920" height="1080" fill="url(#wall)"/>', '<rect x="-200" y="-500" width="2320" height="1580" fill="url(#wall)"/>', 1)
b5 = scene("b5"); svg5 = re.search(r"<svg.*?</svg>", b5, re.S)[0].replace('<rect width="1920" height="1080" fill="url(#wall)"/>', '<rect x="-200" y="-700" width="2320" height="1780" fill="url(#wall)"/>', 1)
term = b5[b5.index('<div id="term"'):]; term = re.sub(r"left:960px;top:420px;width:780px", "left:60px;top:520px;width:960px", term); term = term[:term.index("</div></div></div>") + 12]
ph = lambda i, inner=None: (lambda x: x if inner is None else x[:x.index('<div class="wall">')] + inner + x[x.index('<div class="sb">'):])(F[F.index('<div class="ip" id="ph-tg"'):F.index('<div id="big"></div>')].replace('id="ph-tg"', f'id="ph-{i}"'))
app = lambda v, x=None: f'<div class="app">{v}</div>'
js = F[F.rindex("<script>"):]; helpers = js[js.index("const say="):js.index("// ---------- subtitles")]; slabs = js[js.index("{const n=26"):js.index("// ---------- 1. calm")]
run = re.search(r'\$\("#rows"\)\.innerHTML=.*?join\("\\n"\);', js, re.S)[0]
log = json.loads(Path("capture/telegram.json").read_text()); k = next(m["id"] for m in log if "Cause" in m["p"]["text"] and m["op"] == "edit")
tidy = lambda t: t.replace("[default] ", "").replace("127.0.0.1:18210", "k9w.example.com").replace("11 restarts", "3 restarts")
TG = dict(alert=tidy(next(m["p"]["text"] for m in log if "Crash loop" in m["p"]["text"])), steps=[tidy(m["p"]["text"]) for m in log if m["id"] == k])
h = Path("short.html").read_text()
for a, b in dict(CSS=css, ROOM=room, SVG5=svg5, TERM=term, CALL=scene("call"), PHONE_TG=ph("tg"), PHONE_FX=ph("fx", app(aim)).replace("<b>3:08</b>", "<b>3:10</b>"), PHONE_UP=ph("up", app(backm)).replace("<b>3:08</b>", "<b>3:11</b>"), HELPERS=helpers, SLABS=slabs, ROWS=run, V=json.dumps(V), TG=json.dumps(TG, ensure_ascii=False), TOT=str(TOT), DROP=f"{drop:.3f}", AUDIO=audio).items(): h = h.replace(f"@@{a}@@", b)
(O / "index.html").write_text(h); print("total", TOT, {i: v["s"] for i, v in V.items()})
ts = lambda x: f"{int(x // 3600):02}:{int(x // 60 % 60):02}:{int(x % 60):02},{int(x * 1000 % 1000):03}"
for lang, c in (("en", 1), ("vi", 2)): Path(f"subs/k9w-short.{lang}.srt").write_text("\n".join(f"{n}\n{ts(S(i))} --> {ts(max(E(i) + .15, S(i) + .9))}\n{L[i][c]}\n" for n, i in enumerate(V, 1)))
