"""v4: the same data as v3, a bigger classifier, and three operating points.

v3 ended at 0.000 adversarial false positives while sitting at 0.84 false
activations per hour of real audio, right under the 1.0 budget it was allowed,
and its best checkpoint was step 5000 of 50000. Read together, those say the
limit is not the augmentation and not the negatives: the net runs out of room
and pays for recall in real-audio false alarms. It is tiny (16*96 -> 128, one
block, ~213k parameters), so capacity is the variable to test, and it is the
ONLY thing changed here: the clips, the voices, the speed-up and the one-breath
run-on positives are v3's, reused from data/v3/features.npz so no voice is
synthesized twice.

Cost on the device is not a reason to stay small. waked scores one window every
80 ms, so even 525k parameters is about 13 MFLOP/s, against the melspectrogram
and embedding models that run on every frame regardless.

Three checkpoints are exported instead of one, at 0.5, 1.0 and 2.0 false
activations per hour. Which of them is right depends on whether the owner says
the phrase alone or in one breath with his command, and that is answered by his
own recordings, not by me: the point of three is that his recording picks one
instead of forcing another training run.

Usage: .venv/bin/python train_v4.py [train|validate|all]
"""
import json
import os
import sys

import numpy as np
import soundfile as sf

import train as T
import train_v2 as V
import train_v3 as V3  # noqa: F401  (imports apply v3's data patches)

OUT = T.BASE / "v4"
FEATURES = T.BASE / "v3" / "features.npz"
TESTS = T.BASE / "v3"
LAYER_DIM = 256
BLOCKS = 2
BUDGETS = [0.5, 1.0, 2.0]  # false activations per hour of real audio
THRESHOLDS = V.THRESHOLDS
STEPS = V.STEPS
EVAL_EVERY = V.EVAL_EVERY
MAX_NEG_WEIGHT = V.MAX_NEG_WEIGHT


def make_net():
    """openwakeword.train.Model's shape, with more room: layer_dim 256 and two
    blocks instead of 128 and one. The input and output stay [1,16,96] ->
    [1,1], which is all waked requires of a classifier."""
    import torch.nn as nn

    class FCNBlock(nn.Module):
        def __init__(self, d):
            super().__init__()
            self.fcn_layer, self.relu, self.layer_norm = nn.Linear(d, d), nn.ReLU(), nn.LayerNorm(d)

        def forward(self, x):
            return self.relu(self.layer_norm(self.fcn_layer(x)))

    class Net(nn.Module):
        def __init__(self, layer_dim=LAYER_DIM):
            super().__init__()
            self.flatten = nn.Flatten()
            self.layer1 = nn.Linear(16 * 96, layer_dim)
            self.relu1 = nn.ReLU()
            self.layernorm1 = nn.LayerNorm(layer_dim)
            self.blocks = nn.ModuleList([FCNBlock(layer_dim) for _ in range(BLOCKS)])
            self.last_layer = nn.Linear(layer_dim, 1)
            self.last_act = nn.Sigmoid()

        def forward(self, x):
            x = self.relu1(self.layernorm1(self.layer1(self.flatten(x))))
            for b in self.blocks:
                x = b(x)
            return self.last_act(self.last_layer(x))

    return Net()


T.make_net = make_net


def stage_train():
    import torch
    torch.manual_seed(V.SEED)
    torch.set_num_threads(os.cpu_count())
    d = np.load(FEATURES)
    pos = torch.tensor(np.concatenate([d["pos_alone"], d["pos_runon"]]))
    neg = torch.tensor(d["neg"])
    pos_te_a, pos_te_r = torch.tensor(d["pos_alone_test"]), torch.tensor(d["pos_runon_test"])
    neg_te = torch.tensor(d["neg_test"])
    acav = T.load_acav()
    val = T.val_windows()
    net = make_net()
    params = sum(p.numel() for p in net.parameters())
    print(f"positives {tuple(pos.shape)} negatives {tuple(neg.shape)} "
          f"validation {val.shape} = {len(val) * 0.08 / 3600:.1f} h, {params} parameters", flush=True)
    rng = np.random.default_rng(V.SEED)
    opt = torch.optim.Adam(net.parameters(), lr=1e-3)
    bce = torch.nn.BCELoss(reduction="none")
    best = {b: None for b in BUDGETS}
    log = []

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
            if row["adv_fp"] > 0.05:
                continue
            for b in BUDGETS:
                if row["fp_h"] <= b and (best[b] is None or row["recall"] > best[b]["recall"]):
                    best[b] = dict(row)
                    torch.save(net.state_dict(), OUT / f"best-fp{b}.pt")
        kept = {b: (round(v["recall"], 3) if v else None) for b, v in best.items()}
        print(f"step {step} loss {loss.item():.4f} best-recall-per-budget {kept}", flush=True)
    (OUT / "train_log.json").write_text(json.dumps({"best": {str(k): v for k, v in best.items()},
                                                    "log": log}, indent=1))
    import torch as _t
    for b in BUDGETS:
        if best[b] is None:
            print(f"no checkpoint met fp/h <= {b}", flush=True)
            continue
        net.load_state_dict(_t.load(OUT / f"best-fp{b}.pt"))
        net.eval()
        out = OUT / f"oye_mia_v4-fp{b}.onnx"
        _t.onnx.export(net, _t.rand(1, 16, 96), str(out), opset_version=13, input_names=["input"],
                       output_names=["output"], dynamic_axes=None, dynamo=False)
        print(f"exported {out} best {best[b]}", flush=True)


def stage_validate():
    """Every exported point against v3's held-out clips, streaming."""
    import probe as P
    res = {}
    for path in sorted(OUT.glob("oye_mia_v4-*.onnx")):
        oww = P.streamer(path)

        def streamed(folder, n):
            return np.array([P.top_score(oww, sf.read(p)[0].astype(np.float32), 0)
                             for p in sorted((TESTS / folder).glob("[0-9]*.wav"))[:n]])

        a, r, n = streamed("pos_alone_test", 200), streamed("pos_runon_test", 150), streamed("neg_test", 200)
        res[path.name] = [{"th": th, "alone": float((a >= th).mean()), "runon": float((r >= th).mean()),
                           "adv_fp": float((n >= th).mean())} for th in THRESHOLDS]
        row = res[path.name][0]
        print(f"{path.name}: th 0.5 alone {row['alone']:.3f} runon {row['runon']:.3f} "
              f"adv {row['adv_fp']:.3f}", flush=True)
    (OUT / "validation.json").write_text(json.dumps(res, indent=1))


if __name__ == "__main__":
    OUT.mkdir(parents=True, exist_ok=True)
    stage = sys.argv[1] if len(sys.argv) > 1 else "all"
    for name, fn in [("train", stage_train), ("validate", stage_validate)]:
        if stage in (name, "all"):
            print(f"== {name}", flush=True)
            fn()
