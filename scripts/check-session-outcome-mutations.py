#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
# Code authors: Vijay and Codex
"""Check accounting guards in a disposable copy; never edit the caller's source."""

from pathlib import Path
import json
import shutil
import subprocess
import tempfile


ROOT = Path(__file__).resolve().parents[1]
MUTANTS = (
    (
        "exclude rejected spend from numerator",
        "internal/spend/session_outcomes_report.go",
        "builder.spend.Add(&builder.spend, &state.spend)",
        "if label == outcomeAccepted { builder.spend.Add(&builder.spend, &state.spend) }",
        "TestSessionOutcomesSameCohortBothSources",
    ),
    (
        "turn missing spend into zero",
        "internal/spend/session_outcomes_input.go",
        "state.missingSpend = true",
        "state.missingSpend = false",
        "TestSessionOutcomesMarginalExclusions",
    ),
    (
        "accept conflicting outcomes",
        "internal/spend/session_outcomes_csv.go",
        "return errSessionOutcomesConflict",
        "return nil",
        "TestSessionOutcomesStrictCSVAndPrivateErrors",
    ),
    (
        "multiply cost by a recorded retry counter",
        "internal/spend/session_outcomes_input.go",
        "*state.retries.RecordedRetries = total",
        "state.spend.Mul(&state.spend, new(big.Rat).SetUint64(count + 1))\n"
        "\t*state.retries.RecordedRetries = total",
        "TestSessionOutcomesGatewayRetryCoverageNotMultiplier",
    ),
    (
        "hide intersecting sessions owned before the period",
        "internal/spend/session_outcomes_report.go",
        "builder.window.Coverage.UnownedClipped++",
        "_ = state",
        "TestSessionOutcomesUnownedClippedIntersections",
    ),
    (
        "ignore possible end-edge clipping",
        "internal/spend/session_outcomes_report.go",
        "return clipped, !clipped && (nearStart || nearEnd)",
        "_ = nearEnd\n\treturn clipped, !clipped && nearStart",
        "TestSessionOutcomesNearEndClippingBothSources",
    ),
    (
        "skip the public input-validation call",
        "internal/spend/session_outcomes.go",
        "\tif err := input.validate(path, opts.OutcomesPath, key); err != nil {\n"
        "\t\treturn SessionOutcomeReport{}, err\n\t}\n",
        "",
        "TestSessionOutcomesSameCohortBothSources",
    ),
)


def check(root, test):
    return subprocess.run(
        ["go", "test", "./internal/spend", "-run", "^" + test + "$", "-count=1", "-timeout=2m", "-json"],
        cwd=root, capture_output=True, text=True, timeout=180, check=False,
    )


def completed(result, test, action):
    events = [json.loads(line) for line in result.stdout.splitlines() if line.strip()]
    target = any(event.get("Test") == test and event.get("Action") == action for event in events)
    package = any(not event.get("Test") and event.get("Action") == action for event in events)
    return target and package


def main():
    with tempfile.TemporaryDirectory(prefix="fleetdiff-outcome-mutants-") as temporary:
        target = Path(temporary) / "source"
        shutil.copytree(ROOT, target, ignore=shutil.ignore_patterns(
            ".git", ".cache", "bin", "dist", "private", "__pycache__", "fleetdiff-install"))
        for name, filename, old, new, test in MUTANTS:
            path = target / filename
            original = path.read_text()
            if original.count(old) != 1:
                raise RuntimeError("mutation site is not unique: " + name)
            clean = check(target, test)
            if clean.returncode != 0 or not completed(clean, test, "pass"):
                raise RuntimeError("clean control did not pass: " + name + "\n" + clean.stdout + clean.stderr)
            try:
                path.write_text(original.replace(old, new, 1))
                broken = check(target, test)
                # A compile, infrastructure or timeout failure does not count as a caught mutant.
                if broken.returncode == 0 or not completed(broken, test, "fail"):
                    raise RuntimeError("mutant survived or failed outside its test: " + name + "\n"
                                       + broken.stdout + broken.stderr)
                print("CAUGHT: " + name, flush=True)
            finally:
                path.write_text(original)
    print(f"PASS: {len(MUTANTS)}/{len(MUTANTS)} accounting mutants caught; clean controls passed", flush=True)


if __name__ == "__main__":
    main()
