#!/usr/bin/env python3
"""Fine-tune Laya on the age rows (upstream recipe, thin driver).

Everything load-bearing comes from the installed laya package
(version pinned in requirements below); this file only splits,
configures, and saves. Training semantics (RLCD objective, sigma
schedule, calibration-holdout rule) are laya.train's, matching the
verified official notebook.

Verified hyperparams = TrainConfig defaults (do not hand-tune):
  base ......... convaiinnovations/laya (ModernBERT-large, 421M)
  encoder LR ... 2.5e-5   (notebook LR_ENCODER; NOT 1e-5)
  head LR ...... 1.0e-4
  epochs ....... 4, micro_batch 8, grad_accum 8 (single GPU eff. 64)
  RLCD ......... samples 4, sigma 0.4->0.1, w_sph 0.75, w_rps 1.0
  max_len 1024, head_max_len 256, grad checkpointing on
  split ........ BY ACCOUNT (not upstream's item split), 10%/max400,
                fixed seed; calibration slice NEVER trained on

Single-process (Kaggle 2xT4: run on one GPU, or adapt to DDP with the
notebook's train_ddp pattern -- outputs are identical, only wall time
differs). Local AMD box is inference-only; do not train here.

Requirements (Kaggle): torch (CUDA), transformers>=5, datasets,
  laya==0.4.2 (asserted at startup).

Usage:
  python3 train_age.py --rows ft_rows.jsonl --out ./laya_age \
    --base convaiinnovations/laya
"""
import argparse
import json
import os
import random
import sys

LAYA_VERSION = "0.4.2"
CALIB_FRAC, CALIB_MAX, CALIB_SEED = 0.1, 400, 20261011
TEST_FRAC = 0.1


def split_by_account(rows, calib_frac, calib_max, test_frac, seed):
    """Three-way BY ACCOUNT split: train / calibration / test. Neither
    calib nor test is ever trained on. Fixed seed => stable membership."""
    ids = sorted({r["id"] for r in rows})
    rng = random.Random(seed)
    rng.shuffle(ids)
    n_test = max(1, int(len(ids) * test_frac))
    n_cal = min(calib_max, max(1, int(len(ids) * calib_frac)))
    test_ids = set(ids[:n_test])
    cal_ids = set(ids[n_test:n_test + n_cal])
    return ([r for r in rows if r["id"] not in cal_ids and r["id"] not in test_ids],
            [r for r in rows if r["id"] in cal_ids],
            [r for r in rows if r["id"] in test_ids])


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--rows", required=True)
    ap.add_argument("--out", required=True)
    ap.add_argument("--base", default="convaiinnovations/laya")
    ap.add_argument("--epochs", type=int, default=4)
    args = ap.parse_args()

    import laya
    assert laya.__version__ == LAYA_VERSION, \
        f"laya=={LAYA_VERSION} required, got {laya.__version__}"
    import torch
    from laya import train as T

    rows = [json.loads(l) for l in open(args.rows)]
    train_rows, cal_rows, test_rows = split_by_account(
        rows, CALIB_FRAC, CALIB_MAX, TEST_FRAC, CALIB_SEED)
    print(f"train rows: {len(train_rows)}, calib rows: {len(cal_rows)}, "
          f"test rows: {len(test_rows)} (account-split, seed {CALIB_SEED})", flush=True)
    os.makedirs(args.out, exist_ok=True)
    json.dump(train_rows, open(os.path.join(args.out, "train_split.json"), "w"))
    json.dump(cal_rows, open(os.path.join(args.out, "calib_split.json"), "w"))
    json.dump(test_rows, open(os.path.join(args.out, "test_split.json"), "w"))

    model, tok, cfg = T.load_checkpoint(args.base)
    device = torch.device("cuda" if torch.cuda.is_available() else "cpu")
    print(f"device: {device}", flush=True)
    max_len, head_len = 1024, 256
    train_items, skipped = T.items_from_rows(
        tok, [{"state": r["state"], "questions": r["questions"], "gold": r["gold"]}
              for r in train_rows], max_len, head_len)
    print(f"train items: {len(train_items)} (skipped {skipped})", flush=True)

    config = T.TrainConfig(epochs=args.epochs, micro_batch=8, grad_accum=8,
                           encoder_lr=2.5e-5, head_lr=1e-4,
                           max_len=max_len, head_max_len=head_len,
                           calib_seed=CALIB_SEED)
    history = T.train_model(model, tok, train_items, config, device,
                            max_len, head_len)
    print(f"loss history: {[round(h, 4) for h in history]}", flush=True)

    out_cfg = dict(cfg, max_len=max_len, head_max_len=head_len,
                   fine_tuned=True, model_name="laya-age",
                   train_rows=len(train_rows), calib_rows=len(cal_rows),
                   loss_history=history)
    T.save_checkpoint(model, tok, out_cfg, os.path.join(args.out, "laya-age"))
    json.dump({"epochs": args.epochs, "base": args.base,
               "train_rows": len(train_rows), "calib_rows": len(cal_rows),
               "test_rows": len(test_rows)},
              open(os.path.join(args.out, "checkpoint_meta.json"), "w"), indent=1)
    print(f"saved {args.out}/laya-age; next: calibrate_age.py --ckpt {args.out}/laya-age",
          flush=True)


if __name__ == "__main__":
    sys.exit(main())
