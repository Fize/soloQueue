#!/usr/bin/env python3
"""Decide whether the macOS job of a workflow run failed or never got a runner.

GitHub regularly has no macOS arm64 runner free and cancels the job after 15
minutes without starting it. That is reported as a warning; a job that did start
must succeed. Reads the run's jobs (GitHub REST API JSON) from standard input.
"""
import json
import sys

PREFIX = "native (macos-"


def verdict(jobs):
    """Return (exit code, message)."""
    found = [job for job in jobs if job["name"].startswith(PREFIX)]
    if len(found) != 1:
        return 1, f"expected one macOS job, found {len(found)}"
    job = found[0]
    steps = job.get("steps") or []
    if not steps and not job.get("runner_name") and job["conclusion"] in ("cancelled", "failure"):
        return 0, "::warning title=macOS checks skipped::GitHub had no macOS runner available; the macOS checks did not run."
    broken = [step["name"] for step in steps if step["conclusion"] not in ("success", "skipped")]
    if job["conclusion"] != "success" or broken:
        return 1, f"::error title=macOS checks failed::{job['conclusion']}: {', '.join(broken) or 'no failing step reported'}"
    return 0, "macOS checks passed"


if __name__ == "__main__":
    code, message = verdict(json.load(sys.stdin)["jobs"])
    print(message)
    sys.exit(code)
