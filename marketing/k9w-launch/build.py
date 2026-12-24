#!/usr/bin/env python3
"""film.html + lines.json + assets/vo/*.mp3 -> index.html, the music and the subtitle files.

    python build.py        (needs ffprobe, numpy, scipy, soundfile)

Every scene, sound and subtitle is placed from the length of the spoken lines."""
import json, subprocess
from pathlib import Path
import score, phone
dur = lambda f: float(subprocess.check_output(["ffprobe", "-v", "error", "-show_entries", "format=duration", "-of", "csv=p=0", f]))
L = json.loads(Path("lines.json").read_text()); V, t, prev = {}, 0.0, None
MIN = {"b1": 1.15, "b2": 1.3, "b3": 1.6, "b5": 3.7, "d1": 3.3, "m1": 3.9, "m2": 3.3, "m3": 3.7, "p1": 4.9, "h1": 2.5, "d2": 3.4, "e1": 3.0, "q1": 5.0, "q2": 5.2, "t0": 2.7, "t1": 4.4, "f1": 4.0, "i0": 3.9, "i1": 2.1, "i1b": 2.0, "i1c": 3.4, "i2": 5.8, "i3": 3.1, "i4": 2.6, "i5": 2.6, "i6": 2.8, "j1": 4.1}
for i, text, vi, _sp, gap, _say in L:
    s = t + gap
    if prev in MIN: s = max(s, V[prev]["s"] + MIN[prev])
    d = dur(f"assets/vo/{i}.mp3"); V[i] = {"s": round(s, 3), "e": round(s + d, 3), "t": text}; t = s + d; prev = i
TOT = round(t + 2.0, 2); S = lambda i: V[i]["s"]; E = lambda i: V[i]["e"]
drop = S("d1") - .3
score.make(dict(total=TOT, buzz=S("a2") - .45, panic=S("b1") - .12, call=E("a2") + .45, stop=S("c1") - .6, breathe=S("c1") - .15, drop=drop, hits=[S(x) - .12 for x in ("b1", "b2", "b3", "b4", "b5")],
                back=S("h1") - .2, feat=S("e1") - .1, stamp=S("j1") - .1, soft=S("k1") - .45, end=S("l1") - .25, vo=[(v["s"], v["e"]) for v in V.values()]), "assets/bgm/track.wav")
A = [("bgm", "assets/bgm/track.wav", 0, TOT, .26)]
fx = [("whoosh-short", S("b1") - .12, .4), ("error", S("b3") + 1.25, .28), ("typing", S("b4"), .3), ("error", S("b4") + 1.5, .26), ("typing", S("b5") + .1, .3), ("typing", S("b5") + 1.5, .26)]
fx += [("pop", S("c2") + .1, .5), ("impact-bass-1", drop, .6), ("whoosh", S("m1") - .35, .4), ("click-soft", S("m1") + 2.9, .9), ("pop", S("m3") - .05, .5), ("whoosh-short", S("p1") - .2, .35), ("click-soft", S("p1") + 3.02, .9), ("whoosh-short", S("d2") - .35, .35), ("whoosh-short", S("e1") - .2, .35), ("typing", S("q1") + .2, .28), ("pop", S("q2") + .1, .4), ("pop", S("q2") + 2.0, .4), ("whoosh-short", S("t0") - .2, .35), ("error", S("t1") + 2.5, .3), ("whoosh-short", S("f1") - .2, .35), ("chime", S("h1") - .2, .5), ("typing", S("i2") + 1.8, .28), ("typing", S("i2") + 3.3, .28)]
fx += [("whoosh-short", S(f"i{k}") - .15, .18) for k in range(1, 7)] + [("impact-bass-2", S("j1") + x, .34) for x in (-.1, 1.2, 2.5)] + [("chime", S("l1") - .25, .4)]
# the phone: the first alert, the second, the call that goes on while they sit up, and the message in Telegram
call = E("a2") + .45; phone.ring(S("b1") - .12 - call, 1.1, "assets/bgm/ring.wav"); phone.alert("assets/bgm/alert.wav")
A += [(f"ph{n}", f"assets/bgm/{f}.wav", at, dur(f"assets/bgm/{f}.wav"), v) for n, (f, at, v) in enumerate((("alert", S("a2") - .45, .34), ("alert", S("a2") + .62, .3), ("ring", call, .36), ("alert", S("m1") + .15, .2)))]
A += [(f"sx{n}", f"assets/sfx/{f}.mp3", at, min(dur(f"assets/sfx/{f}.mp3"), 1.1 if f == "typing" else 9), round(v * (.22 if "impact" in f else .45), 3)) for n, (f, at, v) in enumerate(fx)]
A += [(f"vo_{i}", f"assets/vo/{i}.mp3", S(i), E(i) - S(i), 1) for i in V]
audio = "\n".join(f'<audio id="{i}" src="{f}" data-start="{round(max(0, a), 3)}" data-duration="{round(min(d, TOT - a), 3)}" data-volume="{round(v * .87, 3)}"></audio>' for i, f, a, d, v in A)
# The app on screen is always a recording of the real thing (capture/README.md). Each scene takes parts of a
# recording, [from, to, seconds on screen], so that what happens lands on the words.
def parts(i, end, *p):
    left = end - (S(i) - .15) - sum(x[2] for x in p if x[2]); return [(a, b, d or max(.2, left)) for a, b, d in p]
CLIPS = {"tm": ("tm", "t1", parts("t1", S("f1") + .32, (.3, 1.25, 2.0), (1.25, 3.0, 1.1), (3.0, 4.2, 0))),
         "ai": ("ai", "q1", parts("q1", S("q2") + .32, (.3, 2.15, 1.75), (2.15, 4.4, 1.3), (6.1, 7.3, 0))),
         "xray": ("xray", "f1", parts("f1", S("i0") + .32, (1.4, 3.6, 0))),
         "aim": ("aim", "p1", parts("p1", S("h1") + .05, (6.5, 7.2, .7), (7.2, 9.4, 2.55), (9.4, 11.6, 0))),
         "aim2": ("aim", "p1", parts("p1", S("h1") + .05, (6.5, 7.2, .7), (7.2, 9.4, 2.55), (9.4, 11.6, 0))),
         "backm": ("backm", "h1", parts("h1", S("d2") + .12, (.9, 3.9, 0))),
         "rs": ("rs", "i1", parts("i1", S("i2") + .32, (1.35, 1.95, S("i1c") - S("i1") + .74), (1.95, 4.4, 0))),
         "dbg": ("dbg", "i2", parts("i2", S("i3") + .32, (.6, 1.7, 1.7), (2.9, 6.3, 2.1), (6.4, 9.6, 0))),
         "term": ("term", "i3", parts("i3", S("i4") + .32, (.95, 4.9, 0))), "helm": ("helm", "i4", parts("i4", S("i5") + .32, (1.9, 3.2, 0))),
         "al": ("al", "i5", parts("i5", S("i6") + .32, (.7, 2.1, 0))), "hist": ("hist", "i6", parts("i6", S("j1") + .32, (.6, 2.9, 0)))}
Path("assets/clips").mkdir(exist_ok=True); vid = {}
for n, (src, i, ps) in CLIPS.items():
    f = "".join(f"[0:v]trim={a}:{b},setpts=(PTS-STARTPTS)*{d / (b - a):.5f}[v{k}];" for k, (a, b, d) in enumerate(ps)); d = sum(p[2] for p in ps)
    subprocess.run(["ffmpeg", "-v", "error", "-y", "-i", f"capture/raw/{src}.mp4", "-filter_complex", f + "".join(f"[v{k}]" for k in range(len(ps))) + f"concat=n={len(ps)}:v=1,fps=30,tpad=stop_mode=clone:stop_duration=0.4[o]", "-map", "[o]", "-t", f"{d + .2:.3f}", "-c:v", "libx264", "-crf", "17", "-preset", "veryfast", "-pix_fmt", "yuv420p", "-g", "15", f"assets/clips/{n}.mp4"], check=True)
    vid[n] = f'<video id="v-{n}" class="clip" src="assets/clips/{n}.mp4" data-start="{S(i) - .15:.3f}" data-duration="{d:.3f}" data-media-start="0" muted playsinline style="display:block;width:100%"></video>'
h = Path("film.html").read_text()
log = json.loads(Path("capture/telegram.json").read_text()); k = next(n for n, m in enumerate(log) if "Thinking" in m["p"]["text"] and any("Cause" in x["p"]["text"] for x in log if x["id"] == m["id"]))
tidy = lambda t: t.replace("[default] ", "").replace("127.0.0.1:18210", "k9w.example.com").replace("11 restarts", "3 restarts")
tg = {"alert": tidy(next(m["p"]["text"] for m in log if "Crash loop" in m["p"]["text"])), "before": tidy(next(m["p"]["text"] for m in log if "Workload unavailable" in m["p"]["text"])), "steps": [tidy(m["p"]["text"]) for m in log if m["id"] == log[k]["id"]]}
ask = [m for m in json.loads(Path("capture/telegram-ask.json").read_text()) if m["op"] != "typing"]
h = h.replace("__ASK__", json.dumps({"q": ask[0]["p"]["text"], "steps": [tidy(m["p"]["text"]) for m in ask[1:]]}, ensure_ascii=False))
h = h.replace("__TG__", json.dumps(tg, ensure_ascii=False))
for n, v in vid.items(): h = h.replace(f"<!--V:{n}-->", v)
h = h.replace("__TOT__", str(TOT)).replace("__V__", json.dumps(V)).replace("__DROP__", str(round(drop, 3))).replace("<!--AUDIO-->", audio)
Path("index.html").write_text(h)
def ts(x): return f"{int(x//3600):02}:{int(x//60%60):02}:{int(x%60):02},{int(x*1000%1000):03}"
Path("subs").mkdir(exist_ok=True)
for lang, col in (("en", 1), ("vi", 2)):
    Path(f"subs/k9w-launch.{lang}.srt").write_text("\n".join(f"{n}\n{ts(S(l[0]))} --> {ts(max(E(l[0]) + .15, S(l[0]) + .9) if n == len(L) else min(max(E(l[0]) + .15, S(l[0]) + .9), S(L[n][0]) - .01))}\n{l[col]}\n" for n, l in enumerate(L, 1)))
print("total", TOT); print({k: v["s"] for k, v in V.items()})
