import copy
import unittest
from ci_results import SELECTED_BY, validate


def complete():
    needs = {name: {"result": "success"} for name in SELECTED_BY}
    needs["changes"] = dict(result="success", outputs={domain: "true" for domain in SELECTED_BY.values()})
    return needs


class GateResultTests(unittest.TestCase):
    def test_complete_gate(self):
        validate(complete())

    def test_only_explicitly_unselected_jobs_may_skip(self):
        needs = complete()
        needs["changes"]["outputs"].update(package_all="false", service="false", native="false")
        for name in ("package-candidate", "service-lifecycle", "native-tests"):
            needs[name]["result"] = "skipped"
        validate(needs)
        needs["integration-linux"]["result"] = "skipped"
        with self.assertRaises(ValueError):
            validate(needs)

    def test_failure_cancellation_and_missing_selected_execution_block(self):
        for name in complete():
            for result in ("failure", "cancelled", "skipped"):
                needs = copy.deepcopy(complete())
                needs[name]["result"] = result
                with self.subTest(name=name, result=result), self.assertRaises(ValueError):
                    validate(needs)

    def test_missing_scope_does_not_mean_unselected(self):
        needs = complete()
        needs["changes"]["outputs"]["native"] = ""
        with self.assertRaises(ValueError):
            validate(needs)
