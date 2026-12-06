"""How far from its 8 training voices does the classifier still hear the word?

The gain sweep (probe.py) showed the level does not matter. What is left is
domain: the model heard 8 Piper voices in a crude synthetic room, and the owner
is a real person in a real one. These three deformations stand in for that gap
and say which augmentation a retrain actually needs.

  warp     resample the clip: a shorter vocal tract and a faster delivery at
           once, which is what a different person sounds like.
  band     a first-order band limit, which is what a far-field mic does.
  room     a longer reverb tail than the training one (T60 up to 0.6 s).

Usage: .venv/bin/python shift.py [N]
"""
import json
import sys

import numpy as np

import probe as P
import train as T

WARPS = [0.85, 0.90, 0.95, 1.00, 1.05, 1.10, 1.15]
BANDS = [(80, 7000), (120, 5000), (200, 4000), (300, 3400)]
T60S = [0.0, 0.2, 0.4, 0.6]


def warp(x, f):
    n = int(len(x) / f)
    return np.interp(np.linspace(0, len(x) - 1, n), np.arange(len(x)), x).astype(np.float32)


def band(x, lo, hi):
    """One-pole highpass then one-pole lowpass, at 16 kHz."""
    a = np.exp(-2 * np.pi * hi / T.SR)
    y = np.zeros_like(x)
    acc = 0.0
    for i, v in enumerate(x):          # lowpass
        acc = (1 - a) * v + a * acc
        y[i] = acc
    b = np.exp(-2 * np.pi * lo / T.SR)
    z = np.zeros_like(y)
    prev_in = prev_out = 0.0
    for i, v in enumerate(y):          # highpass
        prev_out = b * prev_out + b * (v - prev_in)
        prev_in = v
        z[i] = prev_out
    return z.astype(np.float32)


def room(x, t60, rng):
    if t60 <= 0:
        return x
    n = int(t60 * T.SR)
    rir = rng.standard_normal(n) * np.exp(-np.linspace(0, 6.9, n))
    rir[0] = 1.0
    rir /= np.max(np.abs(rir))
    y = np.convolve(x, rir)[: len(x)]
    return (y / (np.max(np.abs(y)) + 1e-9) * np.max(np.abs(x))).astype(np.float32)


def recall(oww, clips, th=0.5):
    s = np.array([P.top_score(oww, c, 0) for c in clips])
    return float((s >= th).mean()), float(np.percentile(s, 50))


if __name__ == "__main__":
    n = int(sys.argv[1]) if len(sys.argv) > 1 else 150
    clips = P.read_clips("clips_pos_test", n)
    oww = P.streamer(T.BASE / "oye_mia.onnx")
    rng = np.random.default_rng(7)
    out = {"warp": [], "band": [], "room": []}
    for f in WARPS:
        r, m = recall(oww, [warp(c, f) for c in clips])
        out["warp"].append({"factor": f, "recall": r, "median": m})
        print(f"warp x{f:.2f}  recall {r:.3f}  median {m:.3f}", flush=True)
    for lo, hi in BANDS:
        r, m = recall(oww, [band(c, lo, hi) for c in clips])
        out["band"].append({"lo": lo, "hi": hi, "recall": r, "median": m})
        print(f"band {lo}-{hi} Hz  recall {r:.3f}  median {m:.3f}", flush=True)
    for t in T60S:
        r, m = recall(oww, [room(c, t, rng) for c in clips])
        out["room"].append({"t60": t, "recall": r, "median": m})
        print(f"room T60 {t:.1f}s  recall {r:.3f}  median {m:.3f}", flush=True)
    (T.BASE / "shift.json").write_text(json.dumps(out, indent=1))
    print("wrote", T.BASE / "shift.json")
