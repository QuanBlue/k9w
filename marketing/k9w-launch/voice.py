#!/usr/bin/env python3
"""Draft narration: lines.json -> assets/vo/<id>.mp3 (Kokoro, runs offline).

    python voice.py MODEL_DIR [voice] [id ...]

To use your own or a Gemini voice instead, replace the mp3 files (same names) and run build.py:
the cut, the subtitles and the music follow the new lengths."""
import json, subprocess, sys, tempfile
import numpy as np, soundfile as sf
from kokoro_onnx import Kokoro
d, voice, only = sys.argv[1], (sys.argv[2] if len(sys.argv) > 2 else "af_heart"), sys.argv[3:]
k = Kokoro(f"{d}/kokoro-v1.0.onnx", f"{d}/voices-v1.0.bin")
for i, text, _vi, speed, _gap, say in json.load(open("lines.json")):
    if only and i not in only: continue
    a, sr = k.create(say or text, voice=voice, speed=speed, lang="en-us")
    on = np.flatnonzero(np.abs(a) > 0.012); a = a[max(0, on[0] - 500): on[-1] + 1400]
    a = a / np.abs(a).max() * 0.89; n = 300; a[-n:] *= np.linspace(1, 0, n)
    with tempfile.NamedTemporaryFile(suffix=".wav") as t:
        sf.write(t.name, a, sr)
        subprocess.run(["ffmpeg", "-v", "error", "-y", "-i", t.name, "-ar", "44100", "-b:a", "128k", f"assets/vo/{i}.mp3"], check=True)
    print(i, round(len(a) / sr, 2), text)
