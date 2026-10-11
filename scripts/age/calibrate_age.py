#!/usr/bin/env python3
"""Fit calibration on the held-out account split (never trained on).

Reads the calib_split.json written by train_age.py, runs
calibration_records with the TRAINED checkpoint, fits the temperature
map (+ per-bucket overrides) and abstention thresholds, and writes
them back into the checkpoint config. ECE reported with
compute_ece=True (held-out within calib); final temps fit on all
calib records.

Verified helpers (laya==0.4.2): calibration_records,
fit_temperature_map, fit_abstention_thresholds, calibration_report.
Upstream's shipped temperatures were fitted on training data --
untrustworthy, which is why this step exists.

Usage:
  python3 calibrate_age.py --ckpt ./laya_age/laya-age --split ./laya_age/calib_split.json
"""
import argparse
import json
import sys


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--ckpt", required=True)
    ap.add_argument("--split", required=True)
    args = ap.parse_args()

    import laya
    assert laya.__version__ == "0.4.2", f"laya==0.4.2 required, got {laya.__version__}"
    import torch
    from laya import train as T
    from laya import calibrate as C

    model, tok, cfg = T.load_checkpoint(args.ckpt)
    device = torch.device("cuda" if torch.cuda.is_available() else "cpu")
    model.to(device)
    max_len = cfg.get("max_len", 1024)
    head_len = cfg.get("head_max_len", 256)

    cal_rows = json.load(open(args.split))
    cal_items, skipped = T.items_from_rows(
        tok, [{"state": r["state"], "questions": r["questions"], "gold": r["gold"]}
              for r in cal_rows], max_len, head_len)
    print(f"calib items: {len(cal_items)} (skipped {skipped})", flush=True)

    records = T.calibration_records(model, tok, cal_items, device,
                                    max_len, head_len, batch_size=16)
    ece_fit = C.fit_temperature_map(records, compute_ece=True, seed=0)
    print("ECE report:", json.dumps(ece_fit.get("report", {}), indent=1)[:2000])
    fitted = C.fit_temperature_map(records)
    temps = fitted["temperature"]
    print("fitted temperatures:", temps)
    by_opts = fitted.get("temperature_by_options") or {}
    print("per-bucket overrides:", by_opts)
    abst = C.fit_abstention_thresholds(records, temps, by_opts)
    print("abstention thresholds:", abst)
    print("calibration issues:", json.dumps(
        T.calibration_report(records, temps), indent=1)[:2000])

    cfg = dict(cfg, temperature=list(temps),
               temperature_by_options=by_opts or {},
               abstention_thresholds=abst)
    T.save_checkpoint(model, tok, cfg, args.ckpt)
    json.dump({"temperature": list(temps), "by_options": by_opts,
               "abstention": abst, "ece": ece_fit.get("report", {})},
              open(args.ckpt + ".calibration.json", "w"), indent=1)
    print(f"wrote temps into {args.ckpt} + .calibration.json")


if __name__ == "__main__":
    sys.exit(main())
