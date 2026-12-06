"""v3: the run-on positives are one breath, not two clips glued together.

v2 was measurably worse than v1 on the same held-out clips (0.505 vs 0.725
alone, 0.500 vs 0.667 run-on at threshold 0.5), and the reason was in my own
data, not in the model: v2 built its run-on positives by CONCATENATING the
phrase and the command, which leaves the wake word acoustically untouched.
v1 scores 0.667 on those glued clips and only 0.293 on clips where Piper says
the whole sentence in one go (data/real.json). So the hard case is the real
junction between "mia" and the next word, and v2 never contained it.

Two changes from v2, and nothing else, so the result is attributable:

  1. Run-on positives are a SINGLE Piper utterance of "<phrase> <command>".
     The training window has to end where the wake word ends, which that
     synthesis does not tell us, so the boundary is estimated from the same
     phrase synthesized alone with identical settings, trimmed of its trailing
     silence, and then refined to the quietest point within +-150 ms. Both
     estimates are printed when this file is run with "check", because an
     estimate nobody looked at is a guess.
  2. The speed-up tops out at 1.5x instead of 2.0x. A person saying "oye mia"
     in under half a second is not a case worth spending this small model's
     capacity on, and v2 spent it there.

Usage: .venv/bin/python train_v3.py [check|features|train|validate|all]
"""
import random
import sys

import numpy as np

import train as T
import train_v2 as V

V.OUT = T.BASE / "v3"
MAX_SPEED = 1.5

# Two of the eight voices cannot say the phrase. Measured on 2026-12-01, voiced
# length of "oye mia" over four seeds each:
#   claude-high 0.68-0.76  ald-medium 1.15-1.31  daniela-high 0.46-0.52
#   davefx 0.53-0.57  sharvard 0.51-0.56  carlfm 0.68-0.82
#   mls_9972-low 1.95-3.54   mls_10246-low 1.04-4.48
# The two MLS "low" models drawl two words over seconds, and v1 and v2 trained
# on them: a quarter of their positives were either that drawl or whatever
# to_2s kept of its first two seconds, cut mid-word. Six good voices beat eight
# with two broken ones.
BAD_VOICES = {"es_ES-mls_9972-low", "es_ES-mls_10246-low"}
T.VOICES = [v for v in T.VOICES if v not in BAD_VOICES]
VALLEY_MS = 150
_orig_build = V.build


def too_long(text, x):
    """A synthesis far longer than the words it holds is a defective one. The
    guard stays even with the two bad voices gone, so one outlier from a good
    voice cannot slip into the training set either."""
    return voiced_end(x) > (0.6 * len(text.split()) + 0.6) * T.SR


def speak(voice, text, rng, holdout):
    """One Piper utterance, then a milder speed-up than v2 used."""
    x = T.synth(voice, text, rng, holdout=holdout)
    for _ in range(3):
        if not too_long(text, x):
            break
        x = T.synth(voice, text, rng, holdout=holdout)
    rate = 1.0 if rng.random() < 0.35 else rng.uniform(1.0, MAX_SPEED)
    return V.wsola(x, rate), rate


V.speak = speak


def voiced_end(x, frame=160, floor=0.02):
    """Where the audio stops carrying speech, so Piper's trailing silence is
    not counted as part of the phrase."""
    n = len(x) // frame
    peak = np.max(np.abs(x)) + 1e-9
    last = 0
    for i in range(n):
        if np.max(np.abs(x[i * frame:(i + 1) * frame])) / peak > floor:
            last = (i + 1) * frame
    return min(len(x), last)


def valley(x, around, span=VALLEY_MS * T.SR // 1000, frame=160):
    """The quietest frame within +-span of `around`: in one breath the two
    words still leave a dip between them."""
    lo = max(0, around - span)
    hi = min(len(x) - frame, around + span)
    if hi <= lo:
        return around
    best, quiet = around, None
    for i in range(lo, hi, frame):
        e = float(np.max(np.abs(x[i:i + frame])))
        if quiet is None or e < quiet:
            best, quiet = i + frame, e
    return best


def runon(voice, phrase_text, cmd_text, seed, holdout):
    """The whole sentence in one breath, plus where the wake word ends in it."""
    a, b = random.Random(seed), random.Random(seed)  # identical synth settings
    alone = T.synth(voice, phrase_text, a, holdout=holdout)
    sentence = T.synth(voice, phrase_text + " " + cmd_text, b, holdout=holdout)
    prior = voiced_end(alone)
    return sentence, prior, valley(sentence, prior)


def build(args):
    folder, i, seed, kind = args
    if kind != "runon":
        return _orig_build(args)
    rng = random.Random(seed * 100000 + i)
    arng = np.random.default_rng(seed * 100000 + i)
    holdout = "test" in folder
    voice = rng.choice(T.VOICES)
    sentence, _, end = runon(voice, rng.choice(T.TARGET_VARIANTS), rng.choice(V.COMMANDS),
                             seed * 100000 + i + 7, holdout)
    rate = 1.0 if rng.random() < 0.35 else rng.uniform(1.0, MAX_SPEED)
    if rate > 1.0:
        before = len(sentence)
        sentence = V.wsola(sentence, rate)
        end = int(end * len(sentence) / max(1, before))
    pad = int(rng.uniform(0.3, 0.8) * T.SR)
    clip = np.concatenate([np.zeros(pad, np.float32),
                           sentence / (np.max(np.abs(sentence)) + 1e-9) * 0.89,
                           np.zeros(int(0.3 * T.SR), np.float32)])
    end += pad
    if not holdout:
        clip = T.augment(clip, arng)
    wins = [V.features_of(clip[:min(len(clip), end + ms * T.SR // 1000)])
            for ms in rng.sample(V.RUNON_OFFSETS_MS, 2)]
    return (clip if holdout else None), wins


V.build = build


def stage_check():
    """Does the boundary estimate hold up? Two independent estimates per
    sentence, printed side by side."""
    rng = random.Random(1)
    print(f"{'voice':24} {'alone-trimmed':>13} {'valley':>8} {'diff ms':>8}")
    for _ in range(8):
        voice = rng.choice(T.VOICES)
        _, prior, end = runon(voice, rng.choice(T.TARGET_VARIANTS), rng.choice(V.COMMANDS),
                              rng.randrange(10 ** 6), True)
        print(f"{voice:24} {prior / T.SR:12.3f}s {end / T.SR:7.3f}s {(end - prior) / T.SR * 1000:8.0f}")


if __name__ == "__main__":
    V.OUT.mkdir(parents=True, exist_ok=True)
    stage = sys.argv[1] if len(sys.argv) > 1 else "all"
    if stage == "check":
        stage_check()
        sys.exit(0)
    for name, fn in [("features", V.stage_features), ("train", V.stage_train),
                     ("validate", V.stage_validate)]:
        if stage in (name, "all"):
            print(f"== {name}", flush=True)
            fn()
