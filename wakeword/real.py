"""The two ways a real person says it that the training set never contained.

speed   much faster than any training clip (Piper length-scale 0.8-1.3 only).
        A person calling a device says the word in half the time.
run-on  the word followed straight away by the command, in one breath
        ("oye mía pon música"). Every training clip was the word ALONE in
        silence, so the window that ends on "mía" is the only one the model
        ever scored; in a run-on sentence that window carries the next word's
        onset.

Usage: .venv/bin/python real.py [N]
"""
import json
import random
import sys

import numpy as np
import soundfile as sf

import probe as P
import shift as S
import train as T

SPEEDS = [0.50, 0.60, 0.70, 0.80, 1.00]
RUNON = ["oye mía pon música", "oye mía qué hora es", "oye mía apaga la luz",
         "oye mía pon un temporizador de cinco minutos", "oye mía, pon música"]


def runon_clips(n):
    d = T.BASE / "clips_runon"
    d.mkdir(exist_ok=True)
    out = []
    for i in range(n):
        p = d / f"{i:05d}.wav"
        if not p.exists():
            rng = random.Random((T.SEED + 555) * 100000 + i)
            voice = rng.choice(T.VOICES)
            x = T.synth(voice, rng.choice(RUNON), rng, holdout=True)
            x = x.astype(np.float32)
            pad = np.zeros(T.SR // 2, np.float32)
            x = np.concatenate([pad, x / (np.max(np.abs(x)) + 1e-9) * 0.89, pad])
            sf.write(p, x, T.SR)
        out.append(sf.read(p)[0].astype(np.float32))
    return out


if __name__ == "__main__":
    n = int(sys.argv[1]) if len(sys.argv) > 1 else 150
    oww = P.streamer(T.BASE / "oye_mia.onnx")
    res = {"speed": [], "runon": []}
    clips = P.read_clips("clips_pos_test", n)
    for f in SPEEDS:
        r, m = S.recall(oww, [S.warp(c, 1 / f) for c in clips])
        res["speed"].append({"times_faster": round(1 / f, 2), "recall": r, "median": m})
        print(f"{1/f:.2f}x faster  recall {r:.3f}  median {m:.3f}", flush=True)
    rc = runon_clips(n)
    r, m = S.recall(oww, rc)
    res["runon"] = {"recall": r, "median": m}
    print(f"run-on sentence  recall {r:.3f}  median {m:.3f}", flush=True)
    (T.BASE / "real.json").write_text(json.dumps(res, indent=1))
