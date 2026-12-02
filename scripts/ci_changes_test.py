import unittest
from ci_changes import GROUPS, integration_suites, scope, selection


def enabled(result):
    return {name for name in GROUPS if result[name]}


class ChangeSelectionTests(unittest.TestCase):
    def test_documentation_does_not_start_go_gate(self):
        result = scope(["docs/app/page.mdx", "README.md"])
        self.assertEqual((result["core"], result["docs"], enabled(result)), (False, True, set()))

    def test_code_change_runs_required_set_and_only_triggered_groups(self):
        for path, groups in {
            "internal/gateway/server.go": set(),
            "unknown/new.file": set(),
            "internal/agent/database.go": {"db_matrix", "db_tls"},
            "it/docker_operational_test.go": {"docker"},
            "internal/agent/service_windows.go": {"native", "service", "package_all"},
            "release/INSTALL.md": {"package_all", "service"},
            "internal/contract/schema.go": set(),
            "scripts/it_release_gate.sh": set(GROUPS),
            "internal/contract/sources.go": {"db_matrix", "db_tls"},
        }.items():
            result = scope([path])
            self.assertTrue(result["core"], path)
            self.assertEqual(enabled(result), groups, path)

    def test_build_and_ci_definition_changes_run_every_group(self):
        for path in ("go.sum", ".github/workflows/ci.yml", "scripts/ci_native_tests.sh"):
            self.assertEqual(enabled(scope([path])), set(GROUPS), path)

    def test_push_runs_required_set_and_schedule_runs_everything(self):
        push = selection("push")
        self.assertEqual(enabled(push), set())
        self.assertEqual(integration_suites(push), ["postgres-1", "postgres-2", "postgres-3", "quickstart"])
        weekly = selection("schedule")
        self.assertEqual(enabled(weekly), set(GROUPS))
        self.assertEqual(integration_suites(weekly)[-4:], ["db-oracle", "db-tls", "docker", "stability"])


if __name__ == "__main__":
    unittest.main()
