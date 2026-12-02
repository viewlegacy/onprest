"""Select CI work: PRs run the required set plus groups whose trigger paths changed."""
import json
import os
import subprocess
import sys
from fnmatch import fnmatchcase

# fnmatch "*" also matches "/", so "dir/*" covers the whole subtree.
GROUPS = dict(
    db_matrix=(
        "internal/agent/database*", "internal/agent/db_errors*", "internal/agent/sql*",
        "internal/agent/executor*", "internal/agent/provider_db*", "internal/agent/capability.go",
        "internal/agent/runtime_config.go", "internal/agent/preflight*", "internal/contract/sources*",
        "internal/sqlsyntax/*", "it/db_*", "it/mutation_reconciliation*", "it/transaction_*",
        "it/integration_options_test.go", "it/integration_helpers_test.go",
    ),
    db_tls=(
        "internal/agent/database*", "internal/agent/capability.go", "internal/agent/runtime_config.go",
        "internal/agent/providers/snapshot*", "internal/contract/sources*", "it/db_tls_*", "it/db_containers*",
    ),
    docker=(
        "Dockerfile", ".dockerignore", "docker-compose.yml", "examples/*compose*",
        "examples/gateway.env", "it/docker_*",
    ),
    native=(
        "internal/agent/filesystem/*", "internal/agent/artifacts/*", "internal/agent/providers/*",
        "internal/agent/hostservices/*", "internal/agent/wasmruntime/*",
        "internal/agent/file*", "internal/agent/provider_file*", "internal/agent/logging*",
        "internal/agent/code_*", "internal/agent/cli*", "internal/agent/preflight*", "internal/agent/recover*",
        "cmd/agent/*",
        "*_windows.go", "*_darwin.go", "*_unix.go", "*_linux.go", "*_other.go",
        "*_windows_test.go", "*_darwin_test.go", "*_unix_test.go", "*_linux_test.go", "*_other_test.go",
    ),
    service=(
        "internal/agent/service*", "internal/agent/cli.go", "cmd/agent/*", "scripts/*service*",
        "scripts/package_release*", "release/*",
        ".github/workflows/service-lifecycle.yml",
    ),
    package_all=(
        "scripts/package_release*", "scripts/cross_build*", "scripts/release_targets*",
        "scripts/scan_release_binaries*", "scripts/finalize_release_artifacts*",
        "scripts/verify_release_artifacts*", "Makefile", "release/*",
        "internal/releaseverify/*", "internal/buildinfo/*",
    ),
)
EVERYTHING = ("go.mod", "go.sum", ".github/*", "scripts/ci_*", "scripts/it_release_gate.sh", "internal/citest/*")
DOCS_ONLY = ("docs/*", "README.md", "it/README.md")


def matches(path, patterns):
    return any(fnmatchcase(path, pattern) for pattern in patterns)


def scope(paths):
    everything = any(matches(p, EVERYTHING) for p in paths)
    result = dict(
        core=any(not matches(p, DOCS_ONLY) for p in paths),
        docs=any(p.startswith("docs/") for p in paths),
    )
    for name, patterns in GROUPS.items():
        result[name] = everything or any(matches(p, patterns) for p in paths)
    # Service lifecycle consumes the macOS and Windows archives.
    result["package_all"] = result["package_all"] or result["service"]
    result["stability"] = False
    result["schema"] = True
    return result


def selection(event, paths=()):
    if event == "pull_request":
        return scope(paths)
    result = dict(core=True, docs=True, schema=True, stability=event != "push")
    for name in GROUPS:
        result[name] = result["stability"]
    return result


def integration_suites(result):
    suites = ["postgres-1", "postgres-2", "postgres-3", "quickstart"]
    if result["db_matrix"]:
        suites += ["db-mysql", "db-sqlserver", "db-oracle"]
    for name in ("db_tls", "docker", "stability"):
        if result[name]:
            suites.append(name.replace("_", "-"))
    return suites


def git_paths(*args):
    out = subprocess.check_output(["git", *args])
    return [p.decode("utf-8") for p in out.split(b"\0") if p]


def local_paths():
    base = subprocess.check_output(["git", "merge-base", "origin/main", "HEAD"], text=True).strip()
    return sorted(set(git_paths("diff", "--name-only", "-z", "--no-renames", base))
                  | set(git_paths("ls-files", "--others", "--exclude-standard", "-z")))


if __name__ == "__main__":
    if sys.argv[1:2] == ["--local"]:
        result = selection("schedule") if sys.argv[2:] == ["--all"] else scope(local_paths())
        result["integration"] = " ".join(integration_suites(result))
        for name, value in result.items():
            print(f"{name}={str(value).lower() if isinstance(value, bool) else value}")
        sys.exit(0)
    event = os.environ["EVENT_NAME"]
    paths = ()
    if event == "pull_request":
        paths = git_paths("diff", "--name-only", "-z", "--no-renames", os.environ["BASE_SHA"] + "..." + os.environ["HEAD_SHA"])
    result = selection(event, paths)
    with open(os.environ["GITHUB_OUTPUT"], "a") as output:
        for name, enabled in result.items():
            print(f"{name}={str(enabled).lower()}", file=output)
        print(f"integration={json.dumps(integration_suites(result))}", file=output)
