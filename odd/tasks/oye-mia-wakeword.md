# Oye Mia wake word, trained on the owner's PC (T8)
Objective: train `oye_mia.onnx` (openWakeWord classifier) locally on CPU, validate it, install it on the Echo as the second wake word. Branch: main. Delivery: ask-on-risk. Runner: Python scripts in wakeword/ (venv wakeword/.venv), checks by measured validation numbers.

## Specs
- S1 Regenerate the model on this PC: owner chose "En esta PC (Recomendado)" after the Colab session (Torque, muse.ai) was recycled twice and the file was lost.
- S2 Requirements from wakeword/prompt-colab-oye-mia.md: phrase "Oye Mia" (pronounced "oye mía"); Spanish Piper voices; positives "oye mía", "oye, mía", "oye mia", "¡oye mía!", "oye mía?"; adversarial negatives "oye mira", "hoy mía", "oye tía", "oye María", "oye mamá", "mía", "oye", "mira", "o sea mía", "voy a ir", "lo mío", "joya mía"; classifier I/O `[1, 16, 96]` -> `[1, 1]`, opset 13; standard melspectrogram + embedding extractor unchanged; "priorizando pocas activaciones falsas".
- S3 Validation to show: hit rate on unseen "oye mía" clips, false activations per hour on normal audio, recommended threshold, ONNX shapes confirmed.
- S4 Downloads approved by the owner ("dale", 2026-11-26): first ~4 GB of openwakeword_features_ACAV100M_2000_hrs_16bit.npy, validation_set_features.npy (0.18 GB), Python libs (~1 GB, isolated venv), Piper 1.2.0 + 8 Spanish voices (~0.6 GB).
- S5 Install on the Echo per device notes: `/data/libreecho/wakeword-models/<name>/` with melspectrogram.onnx, embedding_model.onnx and the classifier; `config/wake-second` adds a second word.

- S6 Explain the failure before retraining: the owner reported "oye mia no funciona" (2026-11-29) with the model installed, so the installed-and-loaded model is not detecting him. Acceptance: a measured cause, not a guess.
- S7 Retrain only against measured causes. Acceptance: v2 keeps v1's adversarial FP <= 5% and <= 1.0 false activations/hour on the 10.7 h real-audio validation set, while raising recall on fast delivery and on run-on sentences.

## Tasks
- T1 S4 venv + downloads (background) — inline — DONE 2026-11-26 (acav_part 4.0 GB = 1.30M of 5.63M windows; validation 481345 frames = 10.7 h; 8 voices; piper 1.2.0; torch CPU + openwakeword 0.6.0 + scikit-learn)
- T2 S2 port the Colab v4 pipeline to wakeword/train.py: clips (parallel Piper), augmentation, features, real ACAV negatives, training, export — inline — DONE 2026-11-26 (best checkpoint step 15000)
- T3 S3 validate with openwakeword.Model streaming on held-out clips + validation_set_features FP/hour — inline — DONE 2026-11-26 (streaming recall 0.832/0.822/0.796/0.772/0.736 and adversarial FP 0.068/0.052/0.042/0.032/0.022 at th 0.5-0.9; real-audio FP/h 1.40 at 0.5, 0.19 at 0.7, 0.09 at 0.8)
- T4 S5 install on the Echo, live test (owner says "oye mía"), rollback documented — inline — Risk item 5 (device config) — REOPENED 2026-11-30: the model installed correctly but never fires. Installed 2026-11-26 (/data/libreecho/wakeword-models/oye_mia/alexa_v0.1.onnx, config/wake-second = oye_mia, waked restarted with --second-model-dir); live test by the owner pending. Rollback: rm /data/libreecho/config/wake-second && /etc/init.d/libreecho-waked.init restart
- T5 S6 find offline why a model with 0.82 held-out recall never fires — inline — DONE 2026-11-30 (wakeword/probe.py, shift.py, real.py; data/probe.json, shift.json, real.json)
- T6 S7 retrain with the two causes fixed: speed (WSOLA) and run-on positives — inline — DONE 2026-12-01 (wakeword/train_v2.py v2, wakeword/train_v3.py v3). Neither is installed: see L9.
- T7 S5 install v2 and live-test it, after capturing real mic audio with waked's own --dump-pcm — inline — Risk item 5 (device config) — waiting for the owner to be home


## Log
- L1 2026-11-26 Owner: "si probemos" (test Torque's model on the Echo); Colab had no active session, model lost; owner chose "En esta PC (Recomendado)"; approved downloads: "dale".
- L2 2026-11-26 Cause of Torque's high false activations (~100/h): its notebook trains only on synthetic Piper negatives; the official recipe adds ~2000 h of real negative features (ACAV100M). Only ~4 GB fit on disk (18 GB free), fetched with an HTTP Range request.
- L3 2026-11-26 Training finished in ~2 h on CPU. Exported oye_mia.onnx (859 KB, opset 13, [1,16,96]->[1,1]). waked has one global threshold (init script sets none, default assumed 0.5): expect ~83% detection and ~1.4 false activations per hour; raising it would also change "Alexa". Model kept local (wakeword/data, ignored): not committed because the training negatives come from the openWakeWord feature set, whose license should be checked before publishing.
- L4 2026-11-30 CORRECTION of L18 in leer-cualquier-cosa-de-wol.md and of what I told the owner on 2026-11-29: I claimed the device had no "Oye Mia" model because the only file in `/data/libreecho/wakeword-models/oye_mia/` is `alexa_v0.1.onnx`. That inferred content from a filename the platform MANDATES: `/etc/init.d/libreecho-waked.init` requires `$dir/alexa_v0.1.onnx` to be a regular file and its comment reads "Only the folder's alexa_v0.1.onnx is used". The device's listing showed 859 KB, which is this project's `wakeword/data/oye_mia.onnx` (859383 bytes, sha256 0fff662b...); the stock classifier is 854246 bytes (sha256 6ff566a0...). waked also runs with `--second-model-dir /data/libreecho/wakeword-models/oye_mia` and logged "listening for a second wake word". The model was installed and loaded all along.
- L5 2026-11-30 Why it never fires, measured on the real openWakeWord streaming path (150-200 held-out clips, th 0.5):
  - Level is not the cause: recall 0.815 at 0 dB and 0.795 at -36 dB. The log-mel chain is level-invariant, so the mic's `PGA Level Volume` 0 does not explain anything.
  - Nor is the room or the voice shape: +-15% warp >= 0.69, band limit 300-3400 Hz 0.813, reverb T60 0.6 s 0.747.
  - Speed is a cause: with the pitch preserved (WSOLA), 1.4x faster 0.727, 1.7x 0.467, 2.0x 0.267. With a naive resample (pitch rising too) 2.0x collapses to 0.007, which overstated it; the honest number is 0.267.
  - Run-on speech is the other cause: "oye mia pon musica" in one breath scores 0.293 recall, median score 0.006. Every training clip was the phrase ALONE in silence.
  - Control that proves the held-out metric was never about reality: the STOCK alexa_v0.1 classifier, which works for the owner every day, scores only 0.565 on Piper clips saying "alexa". A synthetic-only test set cannot predict device behaviour.
- L6 2026-11-30 Owner's disk is at 100% (2.0 GB free), and his rule is that Syncthing stops below 1% free. v1 wrote 11k training wavs (~850 MB); train_v2.py writes none of them: each worker turns a clip straight into its 16x96 embedding window (~6 KB), and only the 1200 held-out clips are kept as audio because the streaming check needs real files.
- L7 2026-11-30 Owner: "como no estoy en casa trabajemos con \"oye mia\"".
- L8 2026-12-01 The first v2 run died 26 min in, at clip 4000 of 12200, which is exactly where the run-on positives start: `onnxruntime … Invalid rank for input: input_1 Got: 2 Expected: 4`. Measured cause, not guessed: one embedding frame needs 12400 samples and each further frame 1280, so 16 frames need 31600 (2.0 s). Under 0.8 s the extractor raises, and at exactly 0.8 s it returns a 1-D `(96,)` array that `emb[-16:]` silently turns into a malformed `(16,)` window. The run-on positives are cut at the end of "mia", often under a second, so they hit both. `features_of` now pads with leading silence to 32000 samples and asserts `(16, 96)`; verified 0.1 s to 3.0 s all return `(16, 96)`. Relaunched 2026-12-01. Also added `wakeword/device.sh` (status / capture / install / rollback) so the device half is one command with the sha256 and idle-speaker checks built in.
- L9 2026-12-01 v2 and v3 measured against v1 on the same clips, streaming through openWakeWord at threshold 0.5. "de corrido" means the phrase and the command synthesized as ONE Piper utterance, which is the hard case; "sola" and "falsos adv" come from the same v3 held-out sets (6 clean voices); "clips v1" are the old held-out positives.

  | model | sola | de corrido | falsos adv | clips v1 |
  |---|---|---|---|---|
  | v1 | 0.920 | 0.280 | 0.035 | 0.808 |
  | v2 | 0.790 | 0.413 | 0.025 | 0.625 |
  | v3 | 0.695 | 0.547 | 0.000 | 0.583 |

  There is no better model here, there is a trade-off: each version buys run-on recall with isolated-word recall. v1 is the best detector of the phrase said alone, v3 is the best of the phrase said in one breath with the command, and nothing in these numbers says which case the owner actually produces. That is what his own recordings decide, so no model is installed and no v4 is launched.
  Two side findings worth keeping: v1 scores 0.920 on the clean 6-voice set against 0.808 on its own old 8-voice set, which corroborates L10's bad voices; and v3's adversarial false positives are 0.000, meaning the checkpoint rule (maximise min(alone, runon) subject to fp/h <= 1.0 and adv <= 0.05) spent the whole false-positive budget it was allowed to use and still picked step 5000 of 50000. The negative-weight ramp to 1000 is the untried lever, not another augmentation.
- L10 2026-12-01 Two of the eight Piper voices cannot say the phrase. Voiced length of "oye mia", four seeds each: claude-high 0.68-0.76, ald-medium 1.15-1.31, daniela-high 0.46-0.52, davefx 0.53-0.57, sharvard 0.51-0.56, carlfm 0.68-0.82, mls_9972-low 1.95-3.54, mls_10246-low 1.04-4.48. The tail RMS of the long ones is 0.001, so it is real content, not noise. Voices are drawn at random, so a quarter of v1's and v2's positives was that drawl or whatever to_2s kept of its first two seconds, cut mid-word. v3 trains on the six good voices and keeps a guard (`too_long`) that resynthesizes anything over 0.6 s per word plus 0.6 s.
- T8 S7 v4: the same v3 data, a classifier with room (layer_dim 256, 2 blocks, 526849 parameters against v1's ~213k), three operating points — inline — DONE 2026-12-02 (wakeword/train_v4.py, data/v4/)
- L11 2026-12-02 Owner: "por ahora no uso la pc te pacere si lansas 4v o no hace fala". Launched, because v3 left evidence for exactly one hypothesis: 0.000 adversarial false positives while sitting at 0.84 false activations per hour, just under its 1.0 budget, with its best checkpoint at step 5000 of 50000. That is a net out of room, not data that needs more augmentation. So v4 changed ONE thing, capacity, reusing data/v3/features.npz so not a single voice was synthesized again. On-device cost is not an objection: waked scores one window every 80 ms, so 526849 parameters is about 13 MFLOP/s against the melspectrogram and embedding models that run on every frame anyway.
  Streaming on v3's held-out clips, threshold 0.5, all models on the same files:

  | model | sola | de corrido | falsos adv |
  |---|---|---|---|
  | v1 (installed) | 0.920 | 0.280 | 0.035 |
  | v2 | 0.790 | 0.413 | 0.025 |
  | v3 | 0.695 | 0.547 | 0.000 |
  | v4 fp1.0 | 0.960 | 0.807 | 0.050 |
  | v4 fp2.0 | 0.990 | 0.873 | 0.085 |

  The trade-off L9 described was not fundamental, it was the capacity ceiling: v4 beats v1 on the isolated word AND triples the one-breath case. v4 fp1.0 holds 0.920/0.687 at threshold 0.9 with 0.020 adversarial false positives, so it is better than v1 at every point of the curve, not only at 0.5.
  Still unchanged, and the reason nothing is installed yet: every one of these numbers comes from Piper voices, and the control that condemns the metric stands (the stock alexa classifier scores 0.565 on Piper clips while working in the owner's room every day). T7 keeps the gate: his own recordings through waked's --dump-pcm decide which file goes on the device, and now they choose between two good candidates instead of rescuing a bad one.

- L12 2026-12-06 The owner's instruction, verbatim: "quita el serial, que venga solo de ECHO_SERIAL". The repository is public (github.com/lopez848/libre-echo-teocratico), so the device's ADB serial no longer appears in any tracked file: `wakeword/device.sh`, `tools/deploy.sh` and `skills/libreecho-vigia/SKILL.md` read it from `$ECHO_SERIAL` and nothing else, failing before any adb call with the serial unset. The capture command for T7 is therefore `ECHO_SERIAL=<serial> sh wakeword/device.sh capture 20`. Verified: both scripts pass `sh -n`; without the variable each exits 2 naming what to set (`deploy.sh` before it builds anything); with it, `device.sh status` still answers from the device. The serial stays in the owner's local, unpublished `libreecho-biscuit` skill. The published history still holds it, which only rewriting a public branch would remove, and that is his call.
