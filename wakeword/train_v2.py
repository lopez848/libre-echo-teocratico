"""Retrain the "Oye Mia" classifier on how the owner actually says it.

v1 (train.py) reached 0.82 recall on held-out clips and never once fired on
the device. Measured offline on 2026-11-30 (data/probe.json, shift.json,
real.json), the gap is not the microphone and not the room:

    level   -36 dB costs 0.02 recall: the log-mel chain does not care.
    warp    +-15% vocal tract, 300-3400 Hz band limit, T60 0.6 s: >= 0.75.
    speed   1.43x faster 0.360, 1.67x 0.080, 2.00x 0.007.
    run-on  "oye mia pon musica" in one breath: 0.293, median score 0.006.

So v1 only knows the phrase said ALONE, in silence, at Piper's pace. This
version fixes exactly those two axes and changes nothing else:

  1. Speed. Every clip may be time-compressed up to 2x by WSOLA, which shortens
     the delivery without raising the pitch, the way a person speaking fast
     does. Piper's own --length-scale stays inside its intelligible range
     because there is no local recognizer here to prove a 0.55 scale still
     says the words.
  2. Run-on. A third of the positives are the phrase followed straight away by
     a command. Their training window is cut at the end of "mia" plus 0 to 240
     ms, so the model learns the word with the next word's onset inside the
     window instead of with silence.

Usage: .venv/bin/python train_v2.py [features|train|validate|all]
Outputs under data/v2/, so v1 stays reproducible for comparison.
"""
import json
import os
import random
import sys
from concurrent.futures import ProcessPoolExecutor
from pathlib import Path

import numpy as np
import soundfile as sf

import train as T

OUT = T.BASE / "v2"
SR = T.SR
SEED = 20261130
COMMANDS = ["pon música", "qué hora es", "apaga la luz", "sube el volumen",
            "pon un temporizador de cinco minutos", "cuánto falta", "para la música",
            "lee la atalaya", "qué tiempo hace hoy", "pon una alarma a las siete"]
# Clip sets: folder -> (count, seed, kind). "runon" clips carry the phrase plus
# a command and record where the phrase ends.
SETS = {
    "pos_alone": (4000, SEED, "pos"),
    "pos_runon": (2000, SEED + 1, "runon"),
    "neg": (5000, SEED + 2, "neg"),
    "pos_alone_test": (400, SEED + 500, "pos"),
    "pos_runon_test": (300, SEED + 501, "runon"),
    "neg_test": (500, SEED + 502, "neg"),
}
RUNON_OFFSETS_MS = [0, 80, 160, 240]
STEPS = 50000
EVAL_EVERY = 1000
MAX_NEG_WEIGHT = 1000
TARGET_FP_PER_HOUR = 1.0
THRESHOLDS = [0.5, 0.6, 0.7, 0.8, 0.9]


# ---------------------------------------------------------------- speed

def wsola(x, rate, win=1024, hop=256, search=128):
    """Compress (rate>1) or stretch (rate<1) in time, keeping the pitch.

    Plain overlap-add buzzes, so each analysis window is shifted by up to
    `search` samples to the offset that best matches what was already written.
    """
    if abs(rate - 1.0) < 1e-3 or len(x) < win * 2:
        return x.astype(np.float32)
    w = np.hanning(win).astype(np.float32)
    hop_in = hop * rate
    n = int((len(x) - win - search) / hop_in)
    if n < 2:
        return x.astype(np.float32)
    out = np.zeros(n * hop + win, np.float32)
    norm = np.zeros_like(out)
    tail = x[:win] * w
    out[:win] += tail
    norm[:win] += w
    for i in range(1, n):
        want = int(i * hop_in)
        lo = max(0, want - search)
        hi = min(len(x) - win, want + search)
        ref = out[i * hop: i * hop + win] / np.maximum(norm[i * hop: i * hop + win], 1e-6)
        best, score = want, -1e18
        for off in range(lo, hi + 1, 16):
            seg = x[off: off + win]
            if len(seg) < win:
                break
            s = float(np.dot(seg[:hop], ref[:hop]))
            if s > score:
                best, score = off, s
        seg = x[best: best + win] * w
        out[i * hop: i * hop + win] += seg
        norm[i * hop: i * hop + win] += w
    return (out / np.maximum(norm, 1e-6)).astype(np.float32)


def speak(voice, text, rng, holdout):
    """One Piper utterance, then a random speed-up of up to 2x."""
    x = T.synth(voice, text, rng, holdout=holdout)
    rate = 1.0 if rng.random() < 0.35 else rng.uniform(1.0, 2.0)
    return wsola(x, rate), rate


# ---------------------------------------------------------------- clips + features

# The owner's disk is at 100% (2.0 GB free, 2026-11-30), and his own rule is
# that Syncthing stops below 1% free. v1 wrote 11k training wavs; this version
# writes none of them: each worker synthesizes a clip and returns the embedding
# window it becomes, about 6 KB instead of 70 KB, and only the held-out sets are
# kept as audio because the streaming check needs real files.
_AF = None


# One embedding frame needs 12400 samples of audio and each further frame 1280
# more, so 16 frames need 31600. Below 0.8 s the extractor raises "Invalid rank
# for input" and, worse, at exactly 0.8 s it returns a 1-D (96,) array that
# `emb[-16:]` silently turns into a malformed (16,) window. Both cost a training
# run on 2026-11-30: the run-on positives are cut at the end of "mia", which is
# often under a second. Pad with leading silence instead, which is also what the
# detector itself hears before the word.
MIN_SAMPLES = 32000


def features_of(x):
    """The 16 embedding frames that END where this audio ends."""
    global _AF
    if _AF is None:
        from openwakeword.utils import AudioFeatures
        _AF = AudioFeatures(inference_framework="onnx")
    if len(x) < MIN_SAMPLES:
        x = np.concatenate([np.zeros(MIN_SAMPLES - len(x), np.float32), np.asarray(x, np.float32)])
    emb = np.array(_AF._get_embeddings((np.clip(x, -1, 1) * 32767).astype(np.int16)), dtype=np.float32)
    assert emb.ndim == 2 and emb.shape[1] == 96 and len(emb) >= 16, f"bad embeddings {emb.shape}"
    return emb[-16:]


def build(args):
    """One clip -> (audio, [windows]). Audio is returned only for held-out sets."""
    folder, i, seed, kind = args
    rng = random.Random(seed * 100000 + i)
    arng = np.random.default_rng(seed * 100000 + i)
    holdout = "test" in folder
    voice = rng.choice(T.VOICES)
    if kind == "neg":
        text = rng.choice(T.ADVERSARIAL if rng.random() < 0.5 else T.GENERIC_NEG)
        clip = T.to_2s(speak(voice, text, rng, holdout)[0], rng)
        if not holdout:
            clip = T.augment(clip, arng)
        return (clip if holdout else None), [features_of(clip)]
    phrase = speak(voice, rng.choice(T.TARGET_VARIANTS), rng, holdout)[0]
    if kind == "pos":
        clip = T.to_2s(phrase, rng)
        if not holdout:
            clip = T.augment(clip, arng)
        return (clip if holdout else None), [features_of(clip)]
    # run-on: silence, the phrase, a short gap, then the command
    pad = int(rng.uniform(0.3, 0.8) * SR)
    gap = int(rng.uniform(0.0, 0.15) * SR)
    cmd = speak(voice, rng.choice(COMMANDS), rng, holdout)[0]
    peak = max(np.max(np.abs(phrase)), np.max(np.abs(cmd))) + 1e-9
    clip = np.concatenate([np.zeros(pad, np.float32), phrase / peak * 0.89,
                           np.zeros(gap, np.float32), cmd / peak * 0.89,
                           np.zeros(int(0.3 * SR), np.float32)])
    if not holdout:
        clip = T.augment(clip, arng)
    end = pad + len(phrase)
    wins = [features_of(clip[:min(len(clip), end + ms * SR // 1000)])
            for ms in rng.sample(RUNON_OFFSETS_MS, 2)]
    return (clip if holdout else None), wins


def stage_features():
    out = OUT / "features.npz"
    if out.exists():
        print("features cached")
        return
    jobs, data = [], {}
    for folder, (count, seed, kind) in SETS.items():
        if "test" in folder:
            (OUT / folder).mkdir(parents=True, exist_ok=True)
        jobs += [(folder, i, seed, kind) for i in range(count)]
    rows = {k: [] for k in SETS}
    with ProcessPoolExecutor(max_workers=max(1, os.cpu_count() - 1)) as ex:
        for n, (job, (audio, wins)) in enumerate(zip(jobs, ex.map(build, jobs, chunksize=10))):
            folder, i, _, _ = job
            rows[folder] += wins
            if audio is not None:
                p = OUT / folder / f"{i:05d}.wav"
                sf.write(p.with_suffix(".tmp.wav"), audio, SR)
                p.with_suffix(".tmp.wav").rename(p)
            if n % 1000 == 0:
                print(f"clips {n}/{len(jobs)}", flush=True)
    for k, v in rows.items():
        data[k] = np.stack(v)
        print(k, data[k].shape, flush=True)
    np.savez(out, **data)


# ---------------------------------------------------------------- train

def stage_train():
    import torch
    torch.manual_seed(SEED)
    torch.set_num_threads(os.cpu_count())
    d = np.load(OUT / "features.npz")
    pos = torch.tensor(np.concatenate([d["pos_alone"], d["pos_runon"]]))
    neg = torch.tensor(d["neg"])
    pos_te_a, pos_te_r = torch.tensor(d["pos_alone_test"]), torch.tensor(d["pos_runon_test"])
    neg_te = torch.tensor(d["neg_test"])
    acav = T.load_acav()
    val = T.val_windows()
    print(f"positives {tuple(pos.shape)} negatives {tuple(neg.shape)} "
          f"validation {val.shape} = {len(val) * 0.08 / 3600:.1f} h", flush=True)
    rng = np.random.default_rng(SEED)
    net = T.make_net()
    opt = torch.optim.Adam(net.parameters(), lr=1e-3)
    bce = torch.nn.BCELoss(reduction="none")
    best, log = None, []

    def scores(x, bs=8192):
        with torch.no_grad():
            return np.concatenate([net(torch.as_tensor(np.asarray(x[i:i + bs], dtype=np.float32))).numpy()[:, 0]
                                   for i in range(0, len(x), bs)])

    for step in range(1, STEPS + 1):
        net.train()
        ai = np.sort(rng.choice(len(acav), 512, replace=False))
        xb = torch.cat([pos[rng.integers(0, len(pos), 256)], neg[rng.integers(0, len(neg), 256)],
                        torch.as_tensor(np.asarray(acav[ai], dtype=np.float32))])
        yb = torch.cat([torch.ones(256), torch.zeros(768)])
        w = torch.ones(1024)
        w[256:] = 1 + (MAX_NEG_WEIGHT - 1) * min(1.0, step / (STEPS * 0.5))
        loss = (bce(net(xb)[:, 0], yb) * w).mean()
        opt.zero_grad()
        loss.backward()
        opt.step()
        if step % EVAL_EVERY:
            continue
        net.eval()
        sa, sr_, sn, sv = scores(pos_te_a), scores(pos_te_r), scores(neg_te), scores(val)
        for th in THRESHOLDS:
            alone, runon = float((sa >= th).mean()), float((sr_ >= th).mean())
            row = {"step": step, "th": th, "recall_alone": alone, "recall_runon": runon,
                   "recall": min(alone, runon), "adv_fp": float((sn >= th).mean()),
                   "fp_h": T.fp_per_hour(sv, th)}
            log.append(row)
            if row["fp_h"] <= TARGET_FP_PER_HOUR and row["adv_fp"] <= 0.05 and (
                    best is None or row["recall"] > best["recall"]):
                best = dict(row)
                torch.save(net.state_dict(), OUT / "best.pt")
        r = [x for x in log if x["step"] == step]
        print(f"step {step} loss {loss.item():.4f} | " + " ".join(
            f"th{x['th']}: alone {x['recall_alone']:.3f} runon {x['recall_runon']:.3f} "
            f"adv {x['adv_fp']:.3f} fp/h {x['fp_h']:.2f}" for x in r)
            + (f" | best {best}" if best else ""), flush=True)
    (OUT / "train_log.json").write_text(json.dumps({"best": best, "log": log}, indent=1))
    if best is None:
        print(f"no checkpoint met fp/h <= {TARGET_FP_PER_HOUR} and adversarial FP <= 5%")
        sys.exit(1)
    export(best)


def export(best):
    import onnx
    import torch
    net = T.make_net()
    net.load_state_dict(torch.load(OUT / "best.pt"))
    net.eval()
    out = OUT / "oye_mia_v2.onnx"
    torch.onnx.export(net, torch.rand(1, 16, 96), str(out), opset_version=13, input_names=["input"],
                      output_names=["output"], dynamic_axes=None, dynamo=False)
    m = onnx.load(str(out))
    onnx.checker.check_model(m)
    dims = lambda t: [x.dim_value for x in t.type.tensor_type.shape.dim]
    print("exported", out, "opset", m.opset_import[0].version, "in", dims(m.graph.input[0]),
          "out", dims(m.graph.output[0]), "best", best, flush=True)


# ---------------------------------------------------------------- validate

def stage_validate():
    """Stream the held-out clips past the model the way waked does, and repeat
    the three measurements that condemned v1."""
    import probe as P
    import real as R
    import shift as S
    oww = P.streamer(OUT / "oye_mia_v2.onnx")
    res = {}

    def streamed(folder, n=None):
        out = []
        for p in sorted((OUT / folder).glob("[0-9]*.wav"))[:n]:
            out.append(P.top_score(oww, sf.read(p)[0].astype(np.float32), 0))
        return np.array(out)

    sa, sr_, sn = streamed("pos_alone_test"), streamed("pos_runon_test"), streamed("neg_test")
    res["streaming"] = [{"th": th, "recall_alone": float((sa >= th).mean()),
                         "recall_runon": float((sr_ >= th).mean()),
                         "adv_fp": float((sn >= th).mean())} for th in THRESHOLDS]
    v1 = P.read_clips("clips_pos_test", 150)
    res["speed_on_v1_clips"] = [{"times_faster": round(1 / f, 2),
                                 "recall": S.recall(oww, [S.warp(c, 1 / f) for c in v1])[0]}
                                for f in R.SPEEDS]
    res["gain"] = [{"gain_db": g, "recall": float(np.mean(
        [P.top_score(oww, c, g) for c in v1[:80]] >= np.float64(0.5)))} for g in [0, -18, -36]]
    (OUT / "validation.json").write_text(json.dumps(res, indent=1))
    print(json.dumps(res, indent=1))


if __name__ == "__main__":
    OUT.mkdir(parents=True, exist_ok=True)
    stage = sys.argv[1] if len(sys.argv) > 1 else "all"
    for name, fn in [("features", stage_features), ("train", stage_train),
                     ("validate", stage_validate)]:
        if stage in (name, "all"):
            print(f"== {name}", flush=True)
            fn()
