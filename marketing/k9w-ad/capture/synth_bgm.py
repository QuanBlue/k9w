"""A small synthwave bed for the k9w ad: 120 BPM, A minor (Am F C G), deterministic.

usage: python synth_bgm.py OUT.wav [seconds]
Sections (seconds into the track; the track starts at 12 s of the film):
  0-8 pads + bass build, 8-27 full, 27-31 break (no drums), 31-68 full,
  68-70 break, 70-104 full with brighter arp, then the film fades it out.
"""
import sys

import numpy as np
import soundfile as sf
from scipy.signal import butter, lfilter

SR = 44100
BPM = 120
BEAT = 60 / BPM
out = sys.argv[1]
DUR = float(sys.argv[2]) if len(sys.argv) > 2 else 112.0
# optional drum breaks: B1S B1E B2S B2E (seconds into the track); the arp brightens after B2E
B1S, B1E, B2S, B2E = (float(x) for x in sys.argv[3:7]) if len(sys.argv) > 6 else (27, 31, 79, 81.5)
BRIGHT = B2E
N = int(DUR * SR)
rng = np.random.default_rng(7)
t_all = np.arange(N) / SR
mix = np.zeros((N, 2))

def note(m):  # MIDI -> Hz
    return 440.0 * 2 ** ((m - 69) / 12)

def lp(x, f, order=2):
    b, a = butter(order, f / (SR / 2), "low")
    return lfilter(b, a, x)

def hp(x, f, order=2):
    b, a = butter(order, f / (SR / 2), "high")
    return lfilter(b, a, x)

def saw(f, n, detune=0.0):
    ph = np.cumsum(np.full(n, f * (1 + detune) / SR))
    return 2 * (ph % 1.0) - 1

def add(sig, start, pan=0.0, gain=1.0):
    i = int(start * SR)
    if i >= N:
        return
    sig = sig[: N - i] * gain
    mix[i : i + len(sig), 0] += sig * (1 - pan) ** 0.5
    mix[i : i + len(sig), 1] += sig * (1 + pan) ** 0.5

def drums_on(t):
    return 6 <= t < B1S or B1E <= t < B2S or B2E <= t

# chords: Am F C G, one bar (4 beats = 2 s) each
CHORDS = [[57, 60, 64], [53, 57, 60], [48, 52, 55], [55, 59, 62]]
BAR = 4 * BEAT
bars = int(DUR / BAR) + 1

# pad: detuned saws, low-passed, slow swell per bar
for b in range(bars):
    ch = CHORDS[b % 4]
    n = int(BAR * SR)
    env = np.minimum(1, np.arange(n) / (0.6 * SR)) * np.minimum(1, (n - np.arange(n)) / (0.3 * SR))
    pad = sum(saw(note(m), n, d) for m in ch for d in (-0.004, 0.004)) / 6
    cutoff = 1200 if b * BAR < BRIGHT else 1800
    add(lp(pad, cutoff) * env, b * BAR, pan=-0.2, gain=0.16)
    add(lp(pad, cutoff) * env, b * BAR + 0.012, pan=0.2, gain=0.16)

# bass: pulsing 8ths on the root, an octave down
for b in range(bars):
    root = CHORDS[b % 4][0] - 24
    for k in range(8):
        t0 = b * BAR + k * BEAT / 2
        n = int(BEAT / 2 * SR * 0.9)
        env = np.exp(-np.arange(n) / (0.12 * SR))
        s = lp(saw(note(root), n) + 0.5 * saw(note(root), n, 0.01), 380) * env
        g = 0.42 if t0 >= 4 else 0.42 * t0 / 4
        add(s, t0, gain=g)

# arp: 16ths over the chord tones, square-ish, with a 3/16 ping-pong delay
for b in range(bars):
    t_bar = b * BAR
    if t_bar < 6:
        continue
    ch = CHORDS[b % 4]
    seq = [ch[0] + 12, ch[1] + 12, ch[2] + 12, ch[1] + 24]
    for k in range(16):
        t0 = t_bar + k * BEAT / 4
        n = int(BEAT / 4 * SR)
        f = note(seq[k % 4])
        ph = np.cumsum(np.full(n, f / SR))
        sq = np.sign(np.sin(2 * np.pi * ph)) * 0.6 + np.sin(2 * np.pi * ph) * 0.4
        env = np.exp(-np.arange(n) / (0.07 * SR))
        cutoff = 2600 if t0 < BRIGHT else 4200
        s = lp(sq * env, cutoff)
        g = 0.07 if t0 < BRIGHT else 0.09
        add(s, t0, pan=0.35 if k % 2 else -0.35, gain=g)
        add(s, t0 + 3 * BEAT / 4, pan=-0.5 if k % 2 else 0.5, gain=g * 0.35)

# drums
kick_n = int(0.35 * SR)
kt = np.arange(kick_n) / SR
kick = np.sin(2 * np.pi * np.cumsum(50 + 110 * np.exp(-kt * 28)) / SR) * np.exp(-kt * 9)
clap_n = int(0.25 * SR)
clap = hp(rng.standard_normal(clap_n), 900) * np.exp(-np.arange(clap_n) / (0.05 * SR))
hat_n = int(0.06 * SR)
hat = hp(rng.standard_normal(hat_n), 7000) * np.exp(-np.arange(hat_n) / (0.012 * SR))
beats = int(DUR / BEAT)
for i in range(beats):
    t0 = i * BEAT
    if not drums_on(t0):
        continue
    add(kick, t0, gain=0.55)
    if i % 2 == 1:
        add(clap, t0, gain=0.22)
    add(hat, t0 + BEAT / 2, pan=0.3, gain=0.12)
    add(hat, t0, pan=0.3, gain=0.06)

# sidechain-style pump on everything but the kick feel: duck 30% on each beat
pump = 1 - 0.3 * np.exp(-((t_all % BEAT) / 0.09))
mix *= pump[:, None]

# master: soft clip and normalise
mix = np.tanh(mix * 1.3)
mix /= np.max(np.abs(mix)) / 0.89
sf.write(out, mix.astype(np.float32), SR, subtype="PCM_16")
print(f"wrote {out}: {DUR:.1f} s")
