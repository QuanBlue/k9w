#!/usr/bin/env python3
"""film.html + lines.json + assets/vo/*.mp3 -> index.html, the music and the subtitle files.

    python build.py        (needs ffprobe, numpy, scipy, soundfile)

Every scene, sound and subtitle is placed from the length of the spoken lines."""
import json, re, subprocess
from pathlib import Path
import score
css = Path("../../web/src/themes.css").read_text()
dur = lambda f: float(subprocess.check_output(["ffprobe", "-v", "error", "-show_entries", "format=duration", "-of", "csv=p=0", f]))
L = json.loads(Path("lines.json").read_text()); V, t, prev = {}, 0.0, None
MIN = {"e1": 2.0, "f1": 2.7, "g1": 1.6, "g2": 4.0, "g3": 2.7, "h1": 1.5, "i0": 1.7, "i1": 2.1, "i2": 2.1, "i3": 1.4, "i4": 1.4, "i5": 1.4, "i6": 1.5, "i7": 2.0, "j1": 4.1}
for i, text, vi, _sp, gap, _say in L:
    s = t + gap
    if prev in MIN: s = max(s, V[prev]["s"] + MIN[prev])
    d = dur(f"assets/vo/{i}.mp3"); V[i] = {"s": round(s, 3), "e": round(s + d, 3), "t": text}; t = s + d; prev = i
TOT = round(t + 2.3, 2); S = lambda i: V[i]["s"]; E = lambda i: V[i]["e"]
drop = S("d1") - .3
score.make(dict(total=TOT, buzz=S("a2") - .45, panic=S("b1") - .12, call=E("a2") + .45, stop=E("b5") + .12, breathe=S("c1") - .15, drop=drop, hits=[S(x) - .12 for x in ("b1", "b2", "b3", "b4", "b5")],
                back=S("h1") - .2, feat=S("i1") - .1, stamp=S("j1") - .1, soft=S("k1") - .45, end=S("l1") - .25, vo=[(v["s"], v["e"]) for v in V.values()]), "assets/bgm/track.wav")
A = [("bgm", "assets/bgm/track.wav", 0, TOT, .26)]
fx = [("notification", S("a2") - .45, .5), ("error", S("b1") - .1, .28), ("error", S("b3") + .35, .26), ("typing", S("b4"), .3), ("error", S("b4") + 1.5, .26)]
fx += [("notification", S("a2") + .62, .5)]
fx += [("notification", S("b5") + k * .42, .24) for k in range(4)]
fx += [("pop", S("c2") + .1, .5), ("impact-bass-1", drop, .6), ("whoosh", S("e1") - .35, .4), ("whoosh-short", S("f1") - .2, .35), ("typing", S("g1"), .28), ("click-soft", S("g3") + 1.75, .9), ("chime", S("h1") - .2, .5), ("whoosh", S("i0") - .2, .4)]
fx += [("whoosh-short", S(f"i{k}") - .12, .34) for k in range(1, 8)] + [("impact-bass-2", S("j1") + x, .34) for x in (-.1, 1.2, 2.5)] + [("chime", S("l1") - .25, .4)]
A += [(f"sx{n}", f"assets/sfx/{f}.mp3", at, min(dur(f"assets/sfx/{f}.mp3"), 1.1 if f == "typing" else 9), round(v * (.22 if "impact" in f else .45), 3)) for n, (f, at, v) in enumerate(fx)]
A += [(f"vo_{i}", f"assets/vo/{i}.mp3", S(i), E(i) - S(i), 1) for i in V]
audio = "\n".join(f'<audio id="{i}" src="{f}" data-start="{round(max(0, a), 3)}" data-duration="{round(min(d, TOT - a), 3)}" data-volume="{v}"></audio>' for i, f, a, d, v in A)
themes = [["#000000", "#ffa500", "#00ffff", "#2ecc71", "#ff5f5f"], ["#ffffff", "#b45309", "#0369a1", "#15803d", "#b91c1c"]]
for m in re.finditer(r'\[data-theme="[^"]+"\] \{(.*?)\n\}', css, re.S):
    g = lambda k: re.search(rf"--{k}: (#\w+)", m[1])[1]; themes.append([g(k) for k in ("bg", "title-hl", "title", "mod", "error")])
themes.sort(key=lambda t: -sum(int(t[0][k:k + 2], 16) for k in (1, 3, 5)))   # light ones on top: the subtitle sits on the dark rows
h = Path("film.html").read_text().replace("__TOT__", str(TOT)).replace("__V__", json.dumps(V)).replace("__TH__", json.dumps(themes)).replace("__DROP__", str(round(drop, 3))).replace("<!--AUDIO-->", audio)
Path("index.html").write_text(h)
def ts(x): return f"{int(x//3600):02}:{int(x//60%60):02}:{int(x%60):02},{int(x*1000%1000):03}"
Path("subs").mkdir(exist_ok=True)
for lang, col in (("en", 1), ("vi", 2)):
    Path(f"subs/k9w-launch.{lang}.srt").write_text("\n".join(f"{n}\n{ts(S(l[0]))} --> {ts(max(E(l[0]) + .15, S(l[0]) + .9) if n == len(L) else min(max(E(l[0]) + .15, S(l[0]) + .9), S(L[n][0]) - .01))}\n{l[col]}\n" for n, l in enumerate(L, 1)))
print("total", TOT, "themes", len(themes)); print({k: v["s"] for k, v in V.items()})
