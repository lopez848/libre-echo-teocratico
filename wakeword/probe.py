"""Why "Oye Mia" never fires on the device, measured offline.

Two experiments on the trained classifier, both through the real openWakeWord
streaming path (melspectrogram -> embedding -> classifier, 1280-sample frames):

  gain      how recall falls as the captured level drops. The Echo's mic has
            `PGA Level Volume` 0 of 0-95 with AGC off, so its capture is quiet;
            training positives only ever varied between -12 dB and 0 dB.
  control   the same sweep for the STOCK alexa_v0.1 classifier on "alexa"
            clips from the same voices. It separates "our model is fragile"
            from "the whole feature chain is fragile at low level".

Usage: .venv/bin/python probe.py [gain|control|all] [N]
"""
import json
import random
import sys
from pathlib import Path

import numpy as np
import soundfile as sf

import train as T

BASE = T.BASE
OWW = Path(__file__).resolve().parent / ".venv/lib/python3.12/site-packages/openwakeword/resources/models"
GAINS_DB = [0, -6, -12, -18, -24, -30, -36]
THRESHOLDS = [0.3, 0.5, 0.7]


def streamer(model_path):
    from openwakeword.model import Model
    return Model(wakeword_models=[str(model_path)], inference_framework="onnx")


def top_score(oww, audio_f32, gain_db):
    """Max score openWakeWord reports while the clip streams past it."""
    oww.reset()
    x = np.clip(audio_f32 * 10 ** (gain_db / 20), -1, 1)
    x = (x * 32767).astype(np.int16)
    x = np.concatenate([np.zeros(T.SR, np.int16), x, np.zeros(T.SR // 2, np.int16)])
    return max(list(oww.predict(x[i:i + 1280]).values())[0] for i in range(0, len(x), 1280))


def sweep(oww, clips, label):
    rows = []
    for g in GAINS_DB:
        s = np.array([top_score(oww, c, g) for c in clips])
        row = {"gain_db": g, "peak_dbfs": None, "recall": {str(t): float((s >= t).mean()) for t in THRESHOLDS},
               "score_p50": float(np.percentile(s, 50)), "score_p90": float(np.percentile(s, 90))}
        rows.append(row)
        print(f"{label} {g:+3d} dB  " + "  ".join(f"th{t}: {row['recall'][str(t)]:.3f}" for t in THRESHOLDS)
              + f"  median score {row['score_p50']:.3f}", flush=True)
    return rows


def read_clips(folder, n):
    out = []
    for p in sorted((BASE / folder).glob("[0-9]*.wav"))[:n]:
        a, _ = sf.read(p)
        out.append(a.astype(np.float32))
    return out


def make_alexa_clips(n):
    """Same voices, same settings as clips_pos_test, saying "alexa"."""
    d = BASE / "clips_alexa_test"
    d.mkdir(exist_ok=True)
    for i in range(n):
        p = d / f"{i:05d}.wav"
        if p.exists():
            continue
        rng = random.Random((T.SEED + 777) * 100000 + i)
        voice = rng.choice(T.VOICES)
        text = rng.choice(["alexa", "alexa?", "¡alexa!", "alexa,"])
        x = T.to_2s(T.synth(voice, text, rng, holdout=True), rng)
        sf.write(p, x, T.SR)
        if i % 50 == 0:
            print(f"alexa clips {i}/{n}", flush=True)
    return read_clips("clips_alexa_test", n)


if __name__ == "__main__":
    what = sys.argv[1] if len(sys.argv) > 1 else "all"
    n = int(sys.argv[2]) if len(sys.argv) > 2 else 200
    res = {}
    if what in ("gain", "all"):
        clips = read_clips("clips_pos_test", n)
        print(f"== oye_mia.onnx on {len(clips)} held-out positives", flush=True)
        res["oye_mia"] = sweep(streamer(BASE / "oye_mia.onnx"), clips, "oye_mia")
    if what in ("control", "all"):
        clips = make_alexa_clips(n)
        print(f"== stock alexa_v0.1.onnx on {len(clips)} \"alexa\" clips (same voices)", flush=True)
        res["alexa_stock"] = sweep(streamer(OWW / "alexa_v0.1.onnx"), clips, "alexa  ")
    (BASE / "probe.json").write_text(json.dumps(res, indent=1))
    print("wrote", BASE / "probe.json")
