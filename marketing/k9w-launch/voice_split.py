"""Cuts the three recordings made from voice-gemini.md into one file per line.
  python voice_split.py OUT_DIR part1 part2 part3      (any audio format; OUT_DIR assets/vo replaces the draft voice)
The number of lines in a part is known, so the cuts are its longest pauses."""
import json, subprocess, sys, numpy as np
from pathlib import Path
SR = 24000
ids = [l[0] for l in json.loads(Path("lines.json").read_text())]; a, b = ids.index("c1"), ids.index("e1")
def load(p): return np.frombuffer(subprocess.run(["ffmpeg", "-v", "error", "-i", p, "-ac", "1", "-ar", str(SR), "-f", "f32le", "-"], capture_output=True, check=True).stdout, np.float32)
def split(x, n):
    h = SR // 100; r = np.sqrt(np.convolve(x ** 2, np.ones(3 * h) / (3 * h), "same")[::h]); on = r > max(np.percentile(r, 95) * .035, 1e-4)
    k = np.flatnonzero(on); s, e = k[0], k[-1] + 1; d = np.flatnonzero(np.diff(k) > 1); gaps = sorted(((k[i + 1] - k[i], k[i] + 1, k[i + 1]) for i in d), reverse=True)
    use, rest = gaps[:n - 1], gaps[n - 1:]
    if len(use) < n - 1: sys.exit(f"only {len(use) + 1} lines found, {n} expected")
    lo, hi = use[-1][0] / 100 if use else 0, rest[0][0] / 100 if rest else 0
    print(f"  {n} lines, shortest pause between lines {lo:.2f}s, longest pause inside a line {hi:.2f}s" + ("   <- too close, listen to these" if hi > lo * .75 else ""))
    c = sorted(use, key=lambda g: g[1]); st = [s] + [g[2] for g in c]; en = [g[1] for g in c] + [e]
    return [x[max(0, (i - 4) * h):min(len(x), (j + 10) * h)] for i, j in zip(st, en)]
if __name__ == "__main__":
    out = Path(sys.argv[1]); out.mkdir(parents=True, exist_ok=True)
    for f, part in zip(sys.argv[2:], (ids[:a], ids[a:b], ids[b:])):
        print(f)
        for i, y in zip(part, split(load(f), len(part))):
            f0 = min(len(y) // 4, SR // 100); y = y.copy(); y[:f0] *= np.linspace(0, 1, f0); y[-f0:] *= np.linspace(1, 0, f0)
            subprocess.run(["ffmpeg", "-v", "error", "-y", "-f", "f32le", "-ar", str(SR), "-ac", "1", "-i", "-", "-af", "highpass=f=70,loudnorm=I=-18:TP=-2:LRA=11", "-ar", "24000", "-b:a", "128k", str(out / f"{i}.mp3")], input=y.astype(np.float32).tobytes(), check=True); print(f"    {i:4} {len(y) / SR:.2f}s")
