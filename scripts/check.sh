#!/usr/bin/env bash
# Runs locally what pull-request CI runs for the diff against origin/main.
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"

while IFS='=' read -r name value; do
	printf -v "scope_$name" '%s' "$value"
done < <(PYTHONDONTWRITEBYTECODE=1 python3 scripts/ci_changes.py --local "$@")

echo "CI selection: db_matrix=$scope_db_matrix db_tls=$scope_db_tls docker=$scope_docker package_all=$scope_package_all schema=$scope_schema native=$scope_native service=$scope_service docs=$scope_docs"
if [[ $scope_core != true && $scope_docs != true ]]; then
	echo "No changes against origin/main."
	exit 0
fi
if [[ $scope_core != true ]]; then
	echo "Documentation-only change: CI builds docs/ only."
	exit 0
fi

if ! docker info >/dev/null 2>&1; then
	echo "make check needs a running Docker daemon for the PostgreSQL integration tests" >&2
	exit 1
fi
tags=""
if [[ $scope_schema == true ]]; then
	if ! command -v node >/dev/null 2>&1 || ! command -v npm >/dev/null 2>&1; then
		echo "make check needs Node.js and npm for public schema validation" >&2
		exit 1
	fi
	npm ci --ignore-scripts --no-audit --no-fund --prefix internal/contract/testdata/schema-validator
	tags=schema_validator
fi

tmp_dir=$(mktemp -d)
trap 'rm -rf "$tmp_dir"' EXIT

go vet -tags="$tags" ./...
go test -count=1 -timeout 60m -tags="$tags" ./...
(cd sdk/go && go vet ./... && go test -count=1 -race ./...)

DIST_DIR="$tmp_dir/dist" make build
bash scripts/quickstart_smoke.sh "$tmp_dir/dist" examples
for suite in $scope_integration; do
	if [[ $suite != quickstart ]]; then
		ONPREST_IT_SCHEMA_VALIDATOR=$([[ $scope_schema == true ]] && echo 1 || echo 0) bash scripts/it_release_gate.sh "$suite"
	fi
done

if [[ $scope_package_all == true ]]; then
	VERSION=2.0.0 RELEASE_TAG=v2.0.0 RELEASE_SHA="$(git rev-parse HEAD)" \
		RELEASE_READY_URL=https://github.com/viewlegacy/onprest/actions/runs/0 \
		RELEASE_DIR="$tmp_dir/release-dist" make release-artifacts
fi

if [[ $scope_native == true ]]; then echo "CI will also run native-tests on Linux arm64, macOS, and Windows."; fi
if [[ $scope_service == true ]]; then echo "CI will also run service-lifecycle under systemd, launchd, and Windows Service."; fi
if [[ $scope_docs == true ]]; then echo "CI will also build docs/."; fi
echo "PASS: make check"
