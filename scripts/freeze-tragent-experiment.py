#!/usr/bin/env python3
"""Build a private T22 snapshot from Tragent quote and filled-order logs."""
import argparse
from collections import defaultdict
from datetime import datetime, time, timedelta, timezone
from decimal import Decimal, ROUND_CEILING, ROUND_HALF_UP
from hashlib import sha256
import json
from pathlib import Path
import sqlite3
from zoneinfo import ZoneInfo

SYMBOL = "QQQ.US"
TIMEZONE = ZoneInfo("America/New_York")
SPLITS = ["2026-11-10", "2026-11-13", "2026-11-16", "2026-11-20"]
SEED = 73


def write_json(path, data):
    with path.open("x", encoding="utf-8") as out:
        json.dump(data, out, indent=2)
        out.write("\n")
    path.chmod(0o600)


def moment(value):
    return datetime.fromisoformat(value).astimezone(timezone.utc)


def at_boundary(day):
    return datetime.fromisoformat(day).replace(tzinfo=TIMEZONE).astimezone(timezone.utc)


def iso(value):
    return value.isoformat(timespec="milliseconds").replace("+00:00", "Z")


def price_micros(value):
    return int((Decimal(str(value)) * 1_000_000).quantize(1, ROUND_HALF_UP))


def quote_sessions(db, boundaries):
    sessions = defaultdict(list)
    for record_id, stamp, raw in db.execute("""
        SELECT id,created_at,result FROM tool_calls
        WHERE tool='market_get_snapshot' AND json_extract(args,'$.symbol')=?
          AND created_at>=? AND created_at<? ORDER BY created_at,id
    """, (SYMBOL, iso(boundaries[0]), iso(boundaries[-1]))):
        payload = json.loads(raw)
        quote = payload.get("sessionQuote")
        if payload.get("symbol") != SYMBOL or not quote:
            continue
        price, ref, tick_ms = (quote.get(key) for key in ("price", "previousClose", "updatedAt"))
        if not price or not ref or not tick_ms or price <= 0 or ref <= 0:
            continue
        tick = datetime.fromtimestamp(tick_ms / 1000, timezone.utc)
        collected = moment(stamp)
        session = tick.astimezone(TIMEZONE)
        if session.weekday() > 4 or not time(9, 30) <= session.time() < time(16):
            continue
        if not tick <= collected <= tick + timedelta(minutes=5):
            continue
        quotes = sessions[session.date().isoformat()]
        if not quotes or tick > quotes[-1]["tick"]:
            quotes.append(dict(id=record_id, tick=tick, seen=collected, price=price_micros(price), ref=price_micros(ref)))
    return sessions


def observations(sessions):
    rows, provenance = [], []
    for day in sorted(sessions):
        quotes = sessions[day]
        index = 0
        while index + 2 < len(quotes):
            signal, entry, exit_ = quotes[index:index + 3]
            if entry["tick"] <= signal["seen"] or exit_["tick"] <= entry["seen"] or exit_["tick"] - signal["seen"] > timedelta(minutes=90):
                index += 1
                continue
            rows.append({
                "decision_at": iso(entry["tick"]), "available_at": iso(signal["seen"]), "exit_at": iso(exit_["tick"]),
                "signal_ppm": (signal["price"] - signal["ref"]) * 1_000_000 // signal["ref"],
                "entry_micros": entry["price"], "exit_micros": exit_["price"], "fill_limit_ppm": 200_000,
            })
            provenance.append({
                key: {"row_id": value["id"], "quote_at": iso(value["tick"]), "recorded_at": iso(value["seen"])}
                for key, value in (("signal", signal), ("entry", entry), ("exit", exit_))
            })
            index += 2
    return rows, provenance


def execution_costs(db, validation_from):
    orders = db.execute("""
        SELECT id,mark_price,avg_price,filled_qty,fee_usd
        FROM orders WHERE status='filled' AND avg_price>0 AND mark_price>0 AND filled_qty>0
          AND fee_usd IS NOT NULL AND created_at<? ORDER BY id
    """, (iso(validation_from),)).fetchall()
    if not orders:
        raise ValueError("no filled order costs in the training interval")
    fee, gap = [], []
    for _, mark, fill, qty, fee_usd in orders:
        mark, fill, qty, fee_usd = (Decimal(str(value)) for value in (mark, fill, qty, fee_usd))
        fee.append(int((abs(fee_usd) * 1_000_000 / (fill * qty)).to_integral_value(ROUND_CEILING)))
        gap.append(int((abs(fill - mark) * 1_000_000 / mark).to_integral_value(ROUND_CEILING)))
    return {"training_fills": len(orders), "recorded_max_fee_ppm": max(fee), "recorded_max_mark_gap_ppm": max(gap),
            "fee_ppm": max(max(fee), 500), "slippage_ppm": max(max(gap), 100)}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("database", type=Path, help="Tragent SQLite log database")
    parser.add_argument("output", type=Path, help="new directory for private normalized fixtures")
    args = parser.parse_args()
    if not args.database.is_file():
        parser.error("the SQLite source file is required")
    boundaries = [at_boundary(day) for day in SPLITS]
    # A read transaction includes committed WAL records at one SQLite snapshot.
    with sqlite3.connect(args.database.resolve().as_uri() + "?mode=ro", uri=True) as db:
        db.execute("PRAGMA query_only=ON")
        db.execute("BEGIN")
        rows, provenance = observations(quote_sessions(db, boundaries))
        costs = execution_costs(db, boundaries[1])
    ends = [iso(boundary) for boundary in boundaries[1:]]
    development = [row for row in rows if row["exit_at"] < ends[1]]
    holdout = [row for row in rows if ends[1] <= row["decision_at"] and row["exit_at"] < ends[2]]
    counts = {"training": sum(row["exit_at"] < ends[0] for row in development),
              "validation": sum(row["decision_at"] >= ends[0] for row in development), "holdout": len(holdout)}
    if min(counts.values()) < 4:
        raise ValueError(f"insufficient point-in-time quote intervals {counts}")
    script_digest = sha256(Path(__file__).read_bytes()).hexdigest()
    # This version identifies the offline benchmark rule, parameters and normalizer.
    baseline = {"revision": sha256((script_digest + ":500:100000:long").encode()).hexdigest(),
                "dependencies_sha256": script_digest, "threshold_ppm": 500, "allocation_ppm": 100_000, "direction": "long"}
    candidate = dict(baseline, revision=sha256((script_digest + ":250:100000:long").encode()).hexdigest(), threshold_ppm=250)
    protocol = {
        **dict(zip(("training_from", "validation_from", "holdout_from", "end_before"), map(iso, boundaries))),
        "seed": SEED, "fee_ppm": costs["fee_ppm"], "slippage_ppm": costs["slippage_ppm"], "max_drawdown_ppm": 50_000,
        "max_allocation_ppm": 200_000, "min_trades": 4, "min_improvement_ppm": 20, "replay_tolerance_ppm": 1, "max_candidates": 2, "max_replays": 2,
    }
    options = {"title": "Tragent logged US quote replay", "hypothesis": "Changing the offline signal gate improves net outcomes within limits",
               "protocol": protocol, "baseline": baseline}
    source = "Tragent tool_calls regular-session QQQ quotes and training-window filled-order calibration"
    args.output.mkdir(mode=0o700, parents=False, exist_ok=False)
    for kind, band in (("development", development), ("holdout", holdout)):
        write_json(args.output / (kind + ".json"), {"source": source, "rows": band})
    write_json(args.output / "protocol.json", options)
    write_json(args.output / "candidate.json", {"hypothesis": "Lower gate increases participation within the frozen costs", "candidate": candidate})
    write_json(args.output / "provenance.json", {
        "source": str(args.database.resolve()), "symbol": SYMBOL, "normalizer_sha256": script_digest,
        "fill_model": "Next recorded regular-session quote pair, fixed notional and bounded allocation. Filled orders calibrate costs during training only.",
        "counts": counts, "costs": costs, "quote_lineage": provenance,
    })
    print(json.dumps({"counts": counts, "costs": costs}))


if __name__ == "__main__":
    main()
