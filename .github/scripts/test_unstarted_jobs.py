import unittest
from unstarted_jobs import only_unstarted

PASSED = {"conclusion": "success", "runner_name": "GitHub Actions 1", "steps": [{"conclusion": "success"}]}
FAILED = {"conclusion": "failure", "runner_name": "GitHub Actions 2", "steps": [{"conclusion": "failure"}]}
UNSTARTED = {"conclusion": "cancelled", "runner_name": "", "steps": []}


class UnstartedJobsTests(unittest.TestCase):
    def test_only_missing_runners_count(self):
        self.assertTrue(only_unstarted([PASSED, UNSTARTED]))
        self.assertFalse(only_unstarted([FAILED, UNSTARTED]))
        self.assertFalse(only_unstarted([PASSED, FAILED]))
        self.assertFalse(only_unstarted([PASSED]))


if __name__ == "__main__":
    unittest.main()
