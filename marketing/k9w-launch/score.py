"""Original score for the film, written around the cut: calm, panic, silence, release.
make(T, out) - T holds the cue times in seconds, and T["vo"] the spoken ranges (the music ducks there)."""
import numpy as np, soundfile as sf
from scipy.signal import butter, sosfilt
SR = 44100
rng = np.random.default_rng(9)
hz = lambda m: 440 * 2 ** ((m - 69) / 12)
def flt(x, f, kind="low", o=2): return sosfilt(butter(o, np.array(f) / (SR / 2), kind, output="sos"), x)
def make(T, out):
    N = int(T["total"] * SR); mix = np.zeros((N, 2)); wet = np.zeros((N, 2))
    def put(x, at, g=1, pan=0, rev=0):
        i = int(at * SR)
        if i < 0 or i >= N: return
        x = x[: N - i] * g; st = np.stack([x * (1 - max(0, pan)), x * (1 + min(0, pan))], 1)
        mix[i:i + len(x)] += st
        if rev: wet[i:i + len(x)] += st * rev
    tt = lambda d: np.arange(int(d * SR)) / SR
    env = lambda d, a=.005, r=.1: np.minimum(1, np.minimum(tt(d) / a, (d - tt(d)) / r).clip(0))
    saw = lambda f, d: sum(2 * ((tt(d) * f * x + p) % 1) - 1 for x, p in ((1, 0), (1.006, .3), (.994, .7))) / 3
    def kick(g=1, lo=46): t = tt(.32); return g * np.sin(2 * np.pi * (lo * t + 9 * (1 - np.exp(-t * 28)))) * np.exp(-t * 11)
    def hat(d=.05): return flt(rng.normal(size=int(d * SR)), 7500, "high") * np.exp(-tt(d) * 70)
    def clap(): return flt(rng.normal(size=int(.2 * SR)), [900, 5200], "band") * np.exp(-tt(.2) * 22)
    def pluck(m, d=.5): t = tt(d); return (np.sin(2 * np.pi * hz(m) * t) + .45 * np.sin(4 * np.pi * hz(m) * t) + .2 * np.sin(6 * np.pi * hz(m) * t)) * np.exp(-t * 7) * env(d, .003)
    def pad(ms, d, f=1400, a=.5, r=.6): return flt(sum(saw(hz(m), d) for m in ms), f) / len(ms) * env(d, a, r)
    # calm street
    put(pad([50, 57, 62, 66], T["buzz"] + .5, 900, .8, .4), 0, .30, rev=.5)
    for k, m in enumerate([78, 74, 81, 78, 76]): put(pluck(m, .9), .3 + k * .62, .10, (-1) ** k * .3, .6)
    # the phone, then panic: a heartbeat that speeds up under a rising drone
    a, p, z = T["buzz"], T["panic"], T["stop"]; t = tt(z - a); u = t / (z - a)
    f = hz(38) * 2 ** (u * 7 / 12); ph = np.cumsum(f) / SR
    drone = flt((2 * (ph % 1) - 1) + (2 * (ph * 1.4142 % 1) - 1) * .7, 700) * (.12 + .5 * u ** 1.5)
    put(drone, a, .42, rev=.2)
    nz = rng.normal(size=len(t)); put(flt(nz, [1500, 6000], "band") * u ** 3 * .5, a, .30)
    for k in range(int((p - T["call"]) / .11)):   # the call: a small marimba ringtone
        if k % 8 < 6: put(pluck([88, 83, 88, 91, 88, 83][k % 8], .3), T["call"] + k * .11, .55, .2, .3)
    x = a
    while x < z - .05:
        q = (x - a) / (z - a); put(kick(1, 50), x, .55 + .4 * q); put(kick(.6, 44), x + .13, .5 + .3 * q); x += .62 - .33 * q
    st = 60 / 164 / 2; n = int((z - p) / st)
    for k in range(n):
        q = k / n; m = [38, 38, 50, 38, 39, 38, 50, 44][k % 8]
        put(flt(saw(hz(m), st * .9), 700 + 2600 * q) * env(st * .9, .004, .05), p + k * st, .34 + .16 * q, .2 * (-1) ** k)
        put(hat(), p + k * st, .10 + .14 * q, -.3); 
        if k % 2: put(clap(), p + k * st, .04 + .22 * q)
    for s in T["hits"]: put(pad([50, 51, 56, 62], .5, 3000, .004, .4), s, .5, rev=.5); put(kick(1, 40), s, .9)
    put(kick(1, 34), z, .9, rev=1.2)
    # one breath
    put(pad([57, 62, 66], T["drop"] - T["breathe"] + .2, 700, .7, .3), T["breathe"], .16, rev=.8)
    # release: D A Bm G, 124 bpm
    b = 60 / 124; D = T["drop"]; prog = [(38, [62, 66, 69]), (45, [61, 64, 69]), (47, [62, 66, 71]), (43, [62, 67, 71])]
    put(kick(1, 38), D, 1.1, rev=.6); put(pad([50, 62, 66, 69, 74], 2.2, 5000, .004, 1.6), D, .5, rev=.8)
    B = int((T["soft"] - D) / b)
    for k in range(B):
        at = D + k * b; root, ch = prog[k // 4 % 4]; feat = at > T["feat"] - .1; hold = T["back"] - .1 < at < T["feat"] - .1; calm = at > T["stamp"]
        if k % 4 == 0: put(pad(ch + [root + 12], 4 * b + .1, 2600 if feat else 1700, .02, .2), at, .30, rev=.35)
        if not hold or k % 2 == 0: put(kick(), at, .95)
        if not hold:
            put(hat(.09), at + b / 2, .24, .25)
            if k % 2: put(clap(), at, .34, rev=.2)
            for h in (.5, .75): put(flt(saw(hz(root), b * .24), 900) * env(b * .24, .004, .04), at + h * b, .42)
            if feat and not calm:
                for h in (0, .25, .75): put(hat(), at + h * b, .11, -.3)
        for h in range(4 if feat else 2):
            m = (ch + [ch[0] + 12])[(k * 3 + h * 2) % 4] + 12; put(pluck(m, .4), at + h * b / (4 if feat else 2), .11, (-1) ** h * .45, .35)
    # the bowl again, then the last chord
    s = T["soft"]; put(pad([50, 57, 62, 66], T["end"] - s + .3, 1000, .4, .4), s, .26, rev=.6)
    for k, m in enumerate([78, 74, 81]): put(pluck(m, .9), s + .2 + k * .6, .12, (-1) ** k * .3, .7)
    e = T["end"]; put(kick(1, 36), e, 1, rev=.6); L = T["total"] - e; put(pad([38, 50, 57, 62, 66, 74], L, 2600, .01, min(2.5, L * .7)), e, .42, rev=.6)
    for k in range(8): put(pluck([74, 78, 81, 86][k % 4], .6), e + k * b / 2, .12 * (1 - k / 10), (-1) ** k * .4, .5)
    # room, duck under the voice, master
    ir = rng.normal(size=(int(1.6 * SR), 2)) * np.exp(-tt(1.6) * 4.2)[:, None]; n2 = 2 ** int(np.ceil(np.log2(N + len(ir))))
    w = np.fft.irfft(np.fft.rfft(wet, n2, 0) * np.fft.rfft(ir, n2, 0), n2, 0)[:N]; w = flt(w[:, 0], 5000), flt(w[:, 1], 5000)
    mix += np.stack(w, 1) * .035
    i, j = int((z + .02) * SR), int(T["breathe"] * SR); mix[i:j] *= np.linspace(1, 0, j - i)[:, None] ** 3   # the silence is the point
    duck = np.ones(N)
    for a0, b0 in T["vo"]: duck[int(max(0, a0 - .06) * SR): int((b0 + .05) * SR)] = .4
    w = int(.09 * SR); c = np.cumsum(np.concatenate([np.ones(w), duck])); duck = (c[w:] - c[:-w]) / w
    mix = np.tanh(mix * 2.6); sf.write(out, mix / np.abs(mix).max() * .9 * duck[:, None], SR)
