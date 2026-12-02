package project

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/viewlegacy/onprest/internal/agent/wasmruntime"
	"gopkg.in/yaml.v3"
)

func TestReleasePackageRejectsMismatchedTagAndCommitBeforeBuilding(t *testing.T) {
	root := repoRoot(t)
	sha := strings.TrimSpace(runRepoCommand(t, root, nil, "git", "rev-parse", "HEAD"))
	base := []string{
		"VERSION=1.2.12",
		"RELEASE_SHA=" + sha,
		"RELEASE_READY_URL=https://github.com/viewlegacy/onprest/actions/runs/123",
		"RELEASE_DIR=" + t.TempDir(),
	}
	runRepoCommandMustFail(t, root, append(base, "RELEASE_TAG=v1.2.11"), "make", "package-release")
	runRepoCommandMustFail(t, root, []string{
		"VERSION=1.2.12",
		"RELEASE_TAG=v1.2.12",
		"RELEASE_SHA=0000000000000000000000000000000000000000",
		"RELEASE_READY_URL=https://github.com/viewlegacy/onprest/actions/runs/123",
		"RELEASE_DIR=" + t.TempDir(),
	}, "make", "package-release")
}

func TestNormalizeReleaseVersionRejectsShellMetacharacters(t *testing.T) {
	root := repoRoot(t)
	if got := strings.TrimSpace(runRepoCommand(t, root, nil, "bash", "scripts/normalize_release_version.sh", "v1.2.12")); got != "1.2.12" {
		t.Fatalf("normalized version=%q", got)
	}
	marker := filepath.Join(t.TempDir(), "must-not-exist")
	for _, invalid := range []string{"1.2", "v1.2.3.4", "1.2.3' ; touch " + marker + " ; #", "$(touch " + marker + ")"} {
		runRepoCommandMustFail(t, root, nil, "bash", "scripts/normalize_release_version.sh", invalid)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("invalid version executed shell content: %s", marker)
	}
}

func TestReleaseReadySelectionRejectsWrongSHAAndUnsuccessfulRuns(t *testing.T) {
	root := repoRoot(t)
	tmp := t.TempDir()
	jobs := filepath.Join(tmp, "jobs")
	if err := os.Mkdir(jobs, 0o755); err != nil {
		t.Fatal(err)
	}
	exactSHA := "1111111111111111111111111111111111111111"
	otherSHA := "2222222222222222222222222222222222222222"
	runs := `{"workflow_runs":[` +
		`{"id":1,"html_url":"https://github.com/viewlegacy/onprest/actions/runs/1","head_sha":"` + otherSHA + `","status":"completed","conclusion":"success"},` +
		`{"id":2,"html_url":"https://github.com/viewlegacy/onprest/actions/runs/2","head_sha":"` + exactSHA + `","status":"completed","conclusion":"failure"},` +
		`{"id":3,"html_url":"https://github.com/viewlegacy/onprest/actions/runs/3","head_sha":"` + exactSHA + `","status":"completed","conclusion":"cancelled"},` +
		`{"id":4,"html_url":"https://github.com/viewlegacy/onprest/actions/runs/4","head_sha":"` + exactSHA + `","status":"completed","conclusion":"success"}` +
		`]}`
	runsPath := filepath.Join(tmp, "runs.json")
	if err := os.WriteFile(runsPath, []byte(runs), 0o644); err != nil {
		t.Fatal(err)
	}
	for id, conclusion := range map[string]string{"1": "success", "2": "success", "3": "success", "4": "failure"} {
		body := `{"jobs":[{"name":"release-ready","conclusion":"` + conclusion + `"}]}`
		if err := os.WriteFile(filepath.Join(jobs, id+".json"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	runRepoCommandMustFail(t, root, nil, "ruby", "scripts/select_release_ready_run.rb", exactSHA, runsPath, jobs)

	if err := os.WriteFile(filepath.Join(jobs, "4.json"), []byte(`{"jobs":[{"name":"release-ready","conclusion":"success"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	got := strings.TrimSpace(runRepoCommand(t, root, nil, "ruby", "scripts/select_release_ready_run.rb", exactSHA, runsPath, jobs))
	if got != "4\thttps://github.com/viewlegacy/onprest/actions/runs/4" {
		t.Fatalf("selected release-ready run = %q", got)
	}
}

func TestCandidateVersionMatchesWasmCompatibilityVersion(t *testing.T) {
	gate := readText(t, filepath.Join(repoRoot(t), ".github", "workflows", "release-gate.yml"))
	versions := regexp.MustCompile(`(?im)^\s*version: (\S+)$`).FindAllStringSubmatch(gate, -1)
	if len(versions) == 0 {
		t.Fatal("release gate declares no candidate version")
	}
	for _, v := range versions {
		if v[1] != wasmruntime.CompatibilityVersion {
			t.Fatalf("candidate version %s cannot run generated modules requiring %s", v[1], wasmruntime.CompatibilityVersion)
		}
	}
}

func TestProductionTemplatesExcludeQuickStartMaterial(t *testing.T) {
	root := repoRoot(t)
	script := readText(t, filepath.Join(root, "scripts", "package_release.sh"))
	templates := regexp.MustCompile(`(?m)^\s*cp (release/\S+\.example) "\$package_dir/`).FindAllStringSubmatch(script, -1)
	quickstart := regexp.MustCompile(`(?m)^cp (examples/\S+) "\$quickstart_dir/`).FindAllStringSubmatch(script, -1)
	if len(templates) != 2 || len(quickstart) == 0 {
		t.Fatalf("package_release.sh templates=%v quickstart=%v", templates, quickstart)
	}
	secretPatterns := []*regexp.Regexp{
		regexp.MustCompile(`(?m)^GATEWAY_AGENT_PUBLIC_KEY=(\S+)`),
		regexp.MustCompile(`"key_hash":"([^"]+)"`),
		regexp.MustCompile(`(?m)^\s*agent_private_key:\s*(\S+)`),
		regexp.MustCompile(`(?m)^\s*(?:password|POSTGRES_PASSWORD):\s*(\S+)`),
		regexp.MustCompile(`(?m)^\s*(?:user|POSTGRES_USER):\s*(\S+)`),
		regexp.MustCompile(`PASSWORD '([^']+)'`),
	}
	forbidden := map[string]bool{}
	matched := make([]int, len(secretPatterns))
	for _, m := range quickstart {
		body := readText(t, filepath.Join(root, m[1]))
		for i, p := range secretPatterns {
			for _, v := range p.FindAllStringSubmatch(body, -1) {
				forbidden[v[1]] = true
				matched[i]++
			}
		}
		if strings.HasSuffix(m[1], ".sql") || strings.Contains(m[1], "compose") {
			for _, line := range strings.Split(body, "\n") {
				if line = strings.TrimSpace(line); len(line) >= 16 {
					forbidden[line] = true
				}
			}
		}
	}
	for i, n := range matched {
		if n == 0 {
			t.Fatalf("Quick Start files no longer match %s", secretPatterns[i])
		}
	}
	for _, m := range templates {
		body := readText(t, filepath.Join(root, m[1]))
		for v := range forbidden {
			if strings.Contains(body, v) {
				t.Fatalf("%s contains Quick Start material %q", m[1], v)
			}
		}
	}
}

func runRepoCommand(t *testing.T, dir string, extraEnv []string, name string, args ...string) string {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), extraEnv...)
	var output bytes.Buffer
	cmd.Stdout = &output
	cmd.Stderr = &output
	if err := cmd.Run(); err != nil {
		t.Fatalf("%s %s: %v\n%s", name, strings.Join(args, " "), err, output.String())
	}
	return output.String()
}

func runRepoCommandMustFail(t *testing.T, dir string, extraEnv []string, name string, args ...string) string {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), extraEnv...)
	var output bytes.Buffer
	cmd.Stdout = &output
	cmd.Stderr = &output
	if err := cmd.Run(); err == nil {
		t.Fatalf("%s %s unexpectedly succeeded\n%s", name, strings.Join(args, " "), output.String())
	}
	return output.String()
}

func TestTagReleaseWorkflowRequiresExactSuccessfulGateAndLeastPrivilege(t *testing.T) {
	root := repoRoot(t)
	path := filepath.Join(root, ".github", "workflows", "release.yml")
	workflow := readWorkflow(t, path)
	basePermissions := workflowSection(t, workflow, "permissions")
	if basePermissions["contents"] != "read" || basePermissions["actions"] != "read" || len(basePermissions) != 2 {
		t.Fatalf("release base permissions are not read-only: %#v", basePermissions)
	}
	events := workflowSection(t, workflow, "on")
	push, ok := events["push"].(map[string]any)
	if !ok {
		t.Fatalf("release workflow push trigger missing: %#v", events["push"])
	}
	tags, ok := push["tags"].([]any)
	if !ok || len(tags) != 1 || tags[0] != "v*.*.*" {
		t.Fatalf("release tags=%#v", push["tags"])
	}
	for _, forbidden := range []string{"pull_request", "workflow_dispatch"} {
		if _, exists := events[forbidden]; exists {
			t.Fatalf("release workflow unexpectedly has %s trigger", forbidden)
		}
	}
	jobs := workflowSection(t, workflow, "jobs")
	for _, job := range []string{"verify_release_ready", "build", "release_archive_integration", "release_archive_service_lifecycle", "attest", "publish"} {
		if _, ok := jobs[job]; !ok {
			t.Fatalf("release workflow missing %s", job)
		}
	}
	attest := jobs["attest"].(map[string]any)
	attestPermissions := attest["permissions"].(map[string]any)
	for key, want := range map[string]any{"contents": "read", "actions": "read", "id-token": "write", "attestations": "write", "artifact-metadata": "write"} {
		if attestPermissions[key] != want {
			t.Fatalf("attest permission %s=%#v, want %q", key, attestPermissions[key], want)
		}
	}
	if len(attestPermissions) != 5 {
		t.Fatalf("attest permissions include unexpected grants: %#v", attestPermissions)
	}
	publish := jobs["publish"].(map[string]any)
	publishPermissions := publish["permissions"].(map[string]any)
	if publishPermissions["contents"] != "write" || publishPermissions["actions"] != "read" || len(publishPermissions) != 2 {
		t.Fatalf("publish permissions are not limited to release content plus artifact read: %#v", publishPermissions)
	}
	text := readText(t, path)
	for _, required := range []string{
		"head_sha=$GITHUB_SHA",
		"scripts/select_release_ready_run.rb",
		"test \"$(git rev-parse \"$GITHUB_REF_NAME^{commit}\")\" = \"$GITHUB_SHA\"",
		"make release-artifacts",
		`test "$(cd / && "$install_dir/onprest-gateway" --version)" = "$VERSION"`,
		`test "$(cd / && "$install_dir/onprest-agent" --version)" = "$VERSION"`,
		`bash scripts/quickstart_smoke.sh "$install_dir"`,
		"TestDistributionBinariesDirectAndGenericProxyHTTPAndWebSocket",
		"TestOperationalAgentSecretRotationWithRealBinaries",
		"uses: ./.github/workflows/service-lifecycle.yml",
		"artifact-name: release-assets-${{ github.sha }}",
		"actions/attest@v4",
		"subject-path: release-dist/*",
		"artifact-metadata: write",
		"id-token: write",
		"attestations: write",
		"contents: write",
		"refusing to overwrite it",
		"sha256sum --check SHA256SUMS",
	} {
		if !strings.Contains(text, required) {
			t.Fatalf("release workflow missing %q", required)
		}
	}
	integrationSource := readText(t, filepath.Join(root, "it", "gateway_process_operational_test.go"))
	prebuiltSource := readText(t, filepath.Join(root, "it", "gateway_agent_postgres_test.go"))
	for _, marker := range []string{"PATH=\" + runtimePath", "startReverseProxy", "renderCapability", "assertRESTCapability", "assertMCPTools"} {
		if !strings.Contains(integrationSource, marker) {
			t.Fatalf("distribution direct/proxy E2E missing %q", marker)
		}
	}
	for _, marker := range []string{"ONPREST_IT_GATEWAY_BINARY", "ONPREST_IT_AGENT_BINARY", "copy prebuilt"} {
		if !strings.Contains(prebuiltSource, marker) {
			t.Fatalf("distribution E2E cannot consume packaged binary: missing %q", marker)
		}
	}
	for _, forbidden := range []string{"pull_request:", "actions/attest-build-provenance", "cancel-in-progress: true"} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("release workflow contains forbidden %q", forbidden)
		}
	}
}

func TestReleaseWorkflowsUseSafeArchiveExtractor(t *testing.T) {
	dir := filepath.Join(repoRoot(t), ".github", "workflows")
	for _, workflow := range []string{"release-gate.yml", "release.yml", "service-lifecycle.yml"} {
		text := readText(t, filepath.Join(dir, workflow))
		if !strings.Contains(text, "go run ./internal/releaseverify extract") {
			t.Fatalf("%s must use the safe extractor", workflow)
		}
		if strings.Contains(text, "tar -xzf") || strings.Contains(text, "Expand-Archive") {
			t.Fatalf("%s bypasses safe extraction", workflow)
		}
	}
}

func readWorkflow(t *testing.T, path string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var workflow map[string]any
	if err := yaml.Unmarshal(b, &workflow); err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	return workflow
}

func workflowSection(t *testing.T, workflow map[string]any, name string) map[string]any {
	t.Helper()
	section, ok := workflow[name].(map[string]any)
	if !ok {
		t.Fatalf("workflow section %q missing or invalid: %#v", name, workflow[name])
	}
	return section
}

func readText(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("repo root not found")
		}
		dir = parent
	}
}
