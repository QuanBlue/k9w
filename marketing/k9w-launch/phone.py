"""The phone's own sounds: a marimba ringtone (an original tune) and an alert, out of a phone's small speaker, with the
motor buzzing on a wooden nightstand and a little bedroom around it."""
import numpy as np, soundfile as sf
from scipy.signal import butter, sosfilt, fftconvolve
SR = 44100
rng = np.random.default_rng(4)
flt = lambda x, f, k="low", o=2: sosfilt(butter(o, np.array(f) / (SR / 2), k, output="sos"), x)
tt = lambda d: np.arange(int(d * SR)) / SR
hz = lambda m: 440 * 2 ** ((m - 69) / 12)
def bar(m, v=1, d=.75):
    """one struck wooden bar: tuned partials 1, 4 and 10, each dying faster, and the knock of the mallet"""
    t = tt(d); f = hz(m)
    x = np.sin(2 * np.pi * f * t) * np.exp(-t * 6.5) + .34 * v * np.sin(2 * np.pi * 3.98 * f * t + .4) * np.exp(-t * 19) + .10 * v * np.sin(2 * np.pi * 9.7 * f * t) * np.exp(-t * 46)
    k = flt(rng.normal(size=len(t)), [900, 3800], "band") * np.exp(-t * 260) * .5
    return v * (x + k) * np.minimum(1, t / .0012) * np.minimum(1, (d - t) / .05)
def motor(on, L):
    """the vibration motor: 168 Hz with a slow start, rattling against wood"""
    x = np.zeros(int(L * SR) + SR)
    for a, d in on:
        t = tt(d); e = np.minimum(1, t / .045) * np.minimum(1, (d - t) / .06).clip(0); ph = 2 * np.pi * 168 * (t - .012 * (1 - np.exp(-t / .03)))
        s = np.tanh(2.2 * np.sin(ph)); hit = np.maximum(0, np.sin(ph + .6)) ** 12
        r = flt(rng.normal(size=len(t)), [500, 2600], "band") * hit * 1.5
        i = int(a * SR); x[i:i + len(t)] += e * (.55 * flt(s, 900) + r) * (1 + .12 * np.sin(2 * np.pi * 7 * t))
    return x[: int(L * SR)]
def room(x, wet=.16):
    n = int(.32 * SR); ir = flt(rng.normal(size=(n)), 4200) * np.exp(-np.arange(n) / SR * 17); ir /= np.sqrt((ir ** 2).sum())
    return x + wet * fftconvolve(x, ir)[: len(x)]
def speaker(x): return np.tanh(1.5 * (flt(flt(x, 420, "high"), 8500) + .5 * flt(x, [1100, 2900], "band"))) / 1.5
def norm(x, p=.8): return x * p / np.abs(x).max()
def ring(full, tail, out):
    """rings for `full` seconds, then goes on behind the scene and fades over `tail`"""
    L = full + tail; x = np.zeros(int(L * SR) + 2 * SR); s = .138
    tune = [(0, 76, 1), (1, 81, .75), (2, 83, .85), (4, 88, 1), (5, 83, .7), (7, 85, .95), (8, 81, .8), (10, 83, .9), (11, 76, .7), (13, 78, .85), (14, 81, .8)]
    base = {0: 57, 4: 64, 7: 61, 10: 54}
    for r in range(int(L / (16 * s)) + 1):
        for k, m, v in tune:
            for note, g in [(m, v)] + ([(base[k] + 12, .55)] if k in base else []):
                y = bar(note, g * rng.uniform(.94, 1.04)); i = int(((r * 16 + k) * s + rng.uniform(0, .004)) * SR)
                if i < len(x) - len(y): x[i:i + len(y)] += y
    x = x[: int(L * SR)]; t = tt(L)[: len(x)]
    y = room(norm(speaker(x), 1) + .42 * motor([(a, .42) for a in np.arange(.02, L - .5, .72)], L))
    g = np.where(t < full, 1, .42 * (1 - (t - full) / tail).clip(0) ** 1.3); k = int(.05 * SR); g = np.convolve(np.pad(g, k, "edge"), np.ones(k) / k, "same")[k:-k]
    sf.write(out, np.repeat((norm(y) * g)[:, None], 2, 1), SR)
def alert(out):
    x = np.zeros(int(1.3 * SR))
    for a, m, v in ((0, 88, .8), (.105, 93, 1)): y = bar(m, v, .9); i = int(a * SR); x[i:i + len(y)] += y
    sf.write(out, np.repeat(norm(room(norm(speaker(x), 1) + .4 * motor([(0, .16), (.24, .16)], 1.3)))[:, None], 2, 1), SR)
