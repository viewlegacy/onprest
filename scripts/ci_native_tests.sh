#!/usr/bin/env bash
set -euo pipefail

run_filesystem() {
  go run ./internal/citest -log=test-results/native-libraries.jsonl -- \
    ./internal/agent/filesystem ./internal/agent/artifacts ./internal/agent/providers ./internal/agent/hostservices ./cmd/agent
  go run ./internal/citest -package=./internal/agent \
    -files='(file|recover|logging|input_open|code_fault|cli_validate|preflight).*_test.go$' \
    -log=test-results/native-agent.jsonl
  go run ./internal/citest -package=./internal/agent -include='^TestCodeCLIRealAuthorWorkflow' \
    -log=test-results/native-cli.jsonl
}

run_wasm() {
  # Real WASI filesystem semantics and host process/resource enforcement only.
  go run ./internal/citest -package=./internal/agent/wasmruntime \
    -files='^(wasi_.*|worker(_cpu_limit_linux)?)_test.go$' \
    -exclude='^TestWasmRealWorker(TerminalErrors|EnvelopeBoundsAndCommonOutput|LogsDrainBudgetAndTail|ProjectionLimitsAndReclamation)$' \
    -log=test-results/native-wasm.jsonl
}

case "${1:-all}" in
  filesystem) run_filesystem ;;
  wasm) run_wasm ;;
  all) run_filesystem; run_wasm ;;
  *) echo "unknown native suite: $1" >&2; exit 1 ;;
esac
