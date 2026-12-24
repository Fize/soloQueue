import unittest
from check_macos_job import verdict


def job(conclusion, steps=(), runner="GitHub Actions 1", name="native (macos-15, Darwin, arm64)"):
    return {"name": name, "conclusion": conclusion, "runner_name": runner,
            "steps": [{"name": f"step {i}", "conclusion": value} for i, value in enumerate(steps)]}


class MacosJobTests(unittest.TestCase):
    def test_verdicts(self):
        cases = [
            ("passed", [job("success", ["success", "skipped"])], 0, "passed"),
            ("no runner", [job("cancelled", runner="")], 0, "::warning"),
            ("failed", [job("failure", ["success", "failure"])], 1, "step 1"),
            ("failure hidden by continue-on-error", [job("success", ["failure"])], 1, "step 0"),
            ("timed out", [job("cancelled", ["success", "cancelled"])], 1, "::error"),
            ("missing", [job("success", name="native (ubuntu-24.04, Linux, x86_64)")], 1, "found 0"),
        ]
        for name, jobs, code, text in cases:
            with self.subTest(name):
                actual, message = verdict(jobs)
                self.assertEqual(actual, code)
                self.assertIn(text, message)


if __name__ == "__main__":
    unittest.main()
