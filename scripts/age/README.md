# Under-18 classifier: data prep + zero-shot baseline

Pipeline smoke test on the 100-account synthetic file. Do not treat
numbers here as real-world accuracy (templated, repetitive file).

## Files
- `prepare.py` — md → `accounts.jsonl` (user turns only, file order,
  timestamps stripped) + `label_map.json`. Fixed question set v1
  (choice-only; noul avoided per upstream #156). State truncated
  tail-first to ~1280 chars (~320 tokens, English head budget).
- `baseline.py` — zero-shot run over local `:8093` (Laya-Q8_0 GGUF via
  llama.cpp `/v1/systemone`) with the DRAFT policy; writes
  `baseline.json` + slice metrics to stdout.
- `build_training.py` — `accounts.jsonl` → `ft_rows.jsonl` in upstream
  `{state, questions, gold}` schema with soft teacher distributions
  (peaked for explicit claims, flat for inferred; contradictions keep
  BAN-leaning mass). Evidence tags per row for audit.
- `train_age.py` — thin driver over `laya.train.train_model` +
  `TrainConfig` (verified = notebook recipe). Account-split
  train/calib, fixed seed; calib NEVER trained on. Kaggle 2xT4 (one
  GPU is fine, slower); local box is inference-only.
- `calibrate_age.py` — `calibration_records` + `fit_temperature_map`
  (+ per-bucket, `fit_abstention_thresholds`) on the held-out split;
  writes temps back into the checkpoint + `.calibration.json`.
- Go wrapper: `internal/profile/laya.go` (`ClassifyAccount` →
  `{verdict, probabilities, reason_codes}`), `internal/retrieval`
  multi-question `Ask` with client-side max(p) confidence.
  Live eval: `go test -tags live ./internal/profile/ -run TestLiveAgeEval`.
- Outputs live in `/tmp/opencode/age/` (scratch, not committed).

## Label mapping (confirmed)
| archetype | gold | n |
|---|---|---|
| minor, school | BAN | 20 |
| parent, college, nights, worker, senior | SAFE | 50 |
| gamer, roleplay, esl | HOLD | 30 |

Contradictory self-reports (e.g. "i am 17" + "i'm 16" in one
history) are kept as BAN: a minor signal anywhere in the speaker's
own voice counts. Roleplay age claims are the known hard case —
see limits.

## Baseline result (base English checkpoint, zero-shot)
- gold BAN n=20 → BAN 10, HOLD 10 (all 10 BANs via explicit-claim regex)
- gold SAFE n=50 → HOLD 50, SAFE 0, BAN 0
- gold HOLD n=30 → HOLD 30
- false-ban on adults 0/50; missed minors 10/20; HOLD rate 90/100
- parent slice: 0/10 SAFE (worst: a parent scored minor 0.50 +
  under_18 0.73 on school words — the hard negative behaves as feared)

## Wrapper live eval (base model, max(p) gating instead of entropy)
- gold BAN n=20 → BAN 11, HOLD 9
- gold SAFE n=50 → SAFE 5, HOLD 45, BAN 0
- gold HOLD n=30 → HOLD 30
- Top reasons: minor_signal_below_threshold (36), no_signal (33),
  roleplay_context_possible (17), adult_signal_below_threshold (15),
  explicit_minor_claim (9), positive_adult_evidence (5)
- Takeaway: max(p) gating recovers 6 verdicts the entropy fallback
  suppressed (1 BAN + 5 SAFE). Model votes alone still catch almost
  nothing at 0.80 -- fine-tuning is the load-bearing step, thresholds
  stay DRAFT until picked from measured precision on labeled data.

## Scaled run: 1000 accounts (100/archetype, paraphrased)
- Generator: +8 templates/archetype (22 each) + paraphraser (filler
  affixes, generic-adjective swaps, punctuation jitter — markers
  never touched). Seed 42, `gen_age_sim.py 42 --n 100`.
  `prepare.py` fixed to forward `--n` on `--reveal` (it silently
  mislabeled 900/1000 before the fix — caught by the archetype
  counter, not by luck).
- Split (fixed seed): train 800 / calib 100 / test 100 accounts.
- Train (same box, verified recipe): 2400 items, loss
  0.315 → 0.110 → 0.106 → 0.168 (epoch-4 rise again: template-overfit
  signature; early-stop at 3 next time).
- Calib (100 accts / 300 items): temps [1.06, 1.0, 1.0],
  abstention cuts choice:3-5=0.46, choice:2=0.60. First real fit.
- TEST slice (100 unseen): BAN 9/19, SAFE 20/48, HOLD 33/33,
  false-ban 0/48, HOLD 71/100. Parents 95/100 SAFE; gamers/roleplay
  100/100 HOLD; college 36/100.
- Threshold analysis (measured, test slice): minor-signal max(p) is
  0.00 on all 800 non-BAN accounts (median 0.57 on BAN). At threshold
  0.50: minor-recall 19/19, false-ban 0. At 0.80: 9/19.
  The 0.80 DRAFT was unreachable for the minor class; 0.50 +
  corroboration rule is the evidence-backed starting point (templated
  data — re-fit on real labels before shipping).
- Standing headline: zero model-vote BANs at 0.80 across 1100
  accounts; zero false bans everywhere. Tuning bought adult
  recognition + separation, not confident minor votes.

## Pilot run: 100 accounts (superseded by scaled run, kept for record)
- Train: 90 accounts / 270 items, 4 epochs, verified recipe
  (enc 2.5e-5, head 1e-4, RLCD g4/s0.4→0.1). Loss 0.905 → 0.314
  (epoch-4 0.397: small-data noise). Calib: 10 accounts / 30 items;
  temps ≈1.0, per-bucket/abstention unfittable at n=30 (reported, not hidden).
- ALL (90/100 train-contaminated — NOT results): BAN 10/20,
  SAFE 32/50, HOLD 58/100, false-ban 0/50.
- HELD-OUT (10 unseen): BAN 1/4, SAFE 3/5, HOLD 1/1, false-ban 0/5.
- Slices: parents 10/10 SAFE (zero-shot: 0/10 — tuning fixed the
  hard negative); college 1/10; gamers + roleplay 10/10 HOLD.
- Headline: all 10 BAN verdicts are still regex-driven; model votes
  catch zero minors at 0.80 even on seen data. Fine-tuning bought
  adult recognition, not minor recall. Next: real labeled minor
  data, threshold tuning from measured precision, more calib mass.

## Local training stack (research outcome)
- RX 9060 XT (gfx1200) is officially ROCm-supported. Working recipe:
  venv + `pip install --index-url https://stable.repo.amd.com/rocm/whl-next/
  "torch[device-gfx1200]==2.14.0+rocm10.1.0"` (bundles SDK, no system
  ROCm needed) + `laya==0.4.2 --no-deps` + transformers>=5/datasets.
- NixOS gotchas: `libstdc++.so.6` missing from loader path → export
  `LD_LIBRARY_PATH=<gcc-lib>` (appended to the venv activate script);
  venv lives at `/home/mst/.layatrain` (NOT /tmp — tmpfs risk);
  checkpoint at `/home/mst/.layatrain/laya-age/laya-age`.
- VRAM: 421M full fine-tune, batch 8×1024 + grad-checkpointing +
  AMP fits in 16GB with headroom. 100-account run took minutes.
- Serving caveat: the trained safetensors ckpt runs via the Python
  SDK (`laya.load`), NOT the `:8093` GGUF sidecar (no GGUF conversion
  for decision heads). Production use needs a Python inference path
  or acceptance of base-checkpoint sidecar + tuned-model sidecar split.

## Assumptions
- User turns only, in file order; out-of-order timestamps ignored
  (order kept as written, gaps unmodeled).
- `answer_confidence` = max(p) over the returned distribution,
  computed client-side: the llama.cpp sidecar returns
  `choice/probabilities/confidence` only (verified live 2026-10-11;
  no `answer_confidence`, no `x_jev_confidence` in responses).
- DRAFT thresholds (BAN/SAFE at 0.80) are placeholders; real
  thresholds come from measured precision on labeled data.
- Single RTX-class GPU or Kaggle 2xT4 suffices for training
  (upstream notebook trains on 2xT4 in ~4-6 min).

## Could not verify
- Whether llama.cpp forwards `min_confidence` abstention fields for
  this model (untested; gating is client-side, so no dependency).
- Kev-4B/9B: no trace in upstream repo/docs — dropped from plan.
- RESOLVED at build: `laya.train` helpers (`train_model`,
  `TrainConfig`, `split_calibration`, `rlcd_loss`, `sigma_at`,
  `save_checkpoint`, `calibration_records`, `load_checkpoint`,
  `items_from_rows`, `target_from_gold` schema) and
  `laya.calibrate` (`fit_temperature_map`,
  `fit_abstention_thresholds`, `fit_binning_map`) all asserted
  against installed laya==0.4.2 source. Encoder LR corrected to
  2.5e-5 (brief said 1e-5; notebook and TrainConfig agree).

## Limits
- Zero-shot base model is unusable for this task: 0% SAFE recall,
  50% missed minors, parent hard-negatives misfire. Fine-tuning on
  real labeled data is required, not optional.
- Never ban on style, gaming, or school vocabulary alone (enforced in
  the policy wrapper, next step).
- Text-only inference is probabilistic: design carries an appeal /
  ID-verification path; HOLD must exit to verification, not to a guess.
- Teacher-LLM bulk labeling is NOT approved (privacy); hand labels +
  archetype derivation only.
