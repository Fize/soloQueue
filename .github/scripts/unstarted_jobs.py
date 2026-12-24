#!/usr/bin/env python3
"""Tell whether a failed workflow run only failed for lack of a runner.

GitHub regularly has no macOS arm64 runner free. It then cancels the job after 15
minutes without starting it, which fails the run, and no workflow setting can
ignore that. Reads the run's jobs (GitHub REST API JSON) from standard input and
prints "true" when every job that did not succeed was never started.
"""
import json
import sys


def only_unstarted(jobs):
    broken = [job for job in jobs if job["conclusion"] not in ("success", "skipped")]
    return bool(broken) and all(not job.get("steps") and not job.get("runner_name") for job in broken)


if __name__ == "__main__":
    print("true" if only_unstarted(json.load(sys.stdin)["jobs"]) else "false")
