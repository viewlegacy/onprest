package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/viewlegacy/onprest/internal/agent/artifacts"
	"github.com/viewlegacy/onprest/internal/contract"
)

func TestCodeUsage(t *testing.T) {
	for _, args := range [][]string{{}, {"bad"}, {"build"}, {"build", "--output", "x", "--config", "y", "--capability", "z"}, {"build", "--output", "x", "--params", "{}"}, {"validate", "--module", "x", "--force"}, {"test", "--config", "x", "--capability", "y", "--source", "."}, {"test", "--config", "x", "--capability", "y", "--params", "{}", "--params-file", "p"}, {"test", "--config", "x", "--capability", "y", "--log-level", "DEBUG"}, {"test", "--config", "x", "--capability", "y", "--sha256", "a"}} {
		t.Run(strings.Join(args, "_"), func(t *testing.T) {
			var out, err bytes.Buffer
			if n := handleCodeCLI(context.Background(), args, &out, &err); n != 2 || out.Len() != 0 {
				t.Fatalf("exit=%d stdout=%q stderr=%q", n, out.String(), err.String())
			}
		})
	}
	for _, args := range [][]string{{"help"}, {"build", "--help"}, {"validate", "--help"}, {"test", "--help"}} {
		var out bytes.Buffer
		if n := handleCodeCLI(context.Background(), args, &out, io.Discard); n != 0 || !strings.Contains(out.String(), "Usage:") {
			t.Fatal(n, out.String())
		}
	}
}

const codeFixture = `package main
import("bytes"
"context";"errors";"fmt";"io";"os";"time"; onprest "github.com/viewlegacy/onprest/sdk/go")
type Input struct { Scenario string ` + "`json:\"scenario\"`" + `; N int64 ` + "`json:\"n\"`" + `; Small int32 ` + "`json:\"small\"`" + `; Nullable *int64 ` + "`json:\"nullable\"`" + `; Documents []onprest.InputFile ` + "`json:\"documents\"`" + ` }
func init(){fmt.Println("BUSINESS_INIT")}
func main(){onprest.Run(func(ctx context.Context,in Input)(onprest.Result,error){
 fmt.Println("BUSINESS_ENTER");fmt.Fprintln(os.Stderr,"PRIVATE_STDERR\x1b[31m");onprest.Log("debug","PRIVATE_DEBUG");onprest.Log("error","PRIVATE_ERROR");onprest.Log("bogus","PRIVATE_INVALID")
 switch in.Scenario {
 case "timeout":time.Sleep(time.Minute)
 case "zero":return onprest.Result{Data:map[string]any{"n":in.N,"nullable":in.Nullable}},nil
 }
 data:=map[string]any{"n":in.N,"nullable":in.Nullable,"small":in.Small};files:=[]onprest.File{}
 if in.Scenario=="input" {for _,f:=range in.Documents{r,e:=f.Open(ctx);if e!=nil{return onprest.Result{},e};b,e:=io.ReadAll(r);e=errors.Join(e,r.Close());if e!=nil{return onprest.Result{},e};files=append(files,onprest.File{Name:f.Name(),MIMEType:f.MIMEType(),Reader:bytes.NewReader(b)})};return onprest.Result{Data:data,Files:files},nil}
 for i:=0;i<fixtureCount();i++ {files=append(files,onprest.File{Name:"same.TXT",MIMEType:"text/plain",Reader:bytes.NewBufferString("hello")})}
 return onprest.Result{Data:data,Files:files},nil
})}
`

// The fixture's per-request compile can exceed the 5s default timeout under load.
const codeRunPolicy = "    policy: {timeout: 60s}"

const codeConfig = `schema_version: 1
service: {title: Author CLI, version: 1.0.0}
gateway: {url: ws://127.0.0.1:1/ws/agent, agent_private_key_file: ./unavailable.key}
capabilities:
  run:
    executor: {type: wasm, module: ./module.wasm, effects: none, sandbox: {enabled: true}}
    input:
      properties:
        scenario: {type: string, default: files}
        n: {type: integer, default: 9007199254740993}
        small: {type: integer}
        nullable: {type: [integer, 'null']}
        documents: {items: {type: file, max_bytes: 8}}
    output: {data: {}, files: {}}
` + codeRunPolicy + `
  unrelated:
    executor: {type: wasm, module: ./missing.wasm, sandbox: {enabled: true}}
    output: {data: {}}
`

type codeCLIFixture struct {
	bin, source, config string
	env                 []string
}

var (
	codeCLIOnce    sync.Once
	codeCLIShared  *codeCLIFixture
	codeCLIFailure error
	codeCLIRoot    string
)

func TestMain(m *testing.M) {
	code := m.Run()
	if codeCLIRoot != "" {
		os.RemoveAll(codeCLIRoot)
	}
	os.Exit(code)
}

// codeCLI builds the Agent binary and the author module once per test process.
func codeCLI(t *testing.T) *codeCLIFixture {
	t.Helper()
	codeCLIOnce.Do(func() { codeCLIShared, codeCLIFailure = newCodeCLIFixture() })
	if codeCLIFailure != nil {
		t.Fatal(codeCLIFailure)
	}
	return codeCLIShared
}

func newCodeCLIFixture() (*codeCLIFixture, error) {
	repo, e := filepath.Abs("../..")
	if e != nil {
		return nil, e
	}
	if codeCLIRoot, e = os.MkdirTemp("", "onprest-code-cli-"); e != nil {
		return nil, e
	}
	f := &codeCLIFixture{bin: filepath.Join(codeCLIRoot, "agent"), source: filepath.Join(codeCLIRoot, "author"), config: filepath.Join(codeCLIRoot, "config", "agent.yaml")}
	if runtime.GOOS == "windows" {
		f.bin += ".exe"
	}
	build := exec.Command("go", "build", "-trimpath", "-mod=readonly", "-o", f.bin, "./cmd/agent")
	build.Dir = repo
	if b, e := build.CombinedOutput(); e != nil {
		return nil, fmt.Errorf("%v %s", e, b)
	}
	root, e := exec.Command("go", "env", "GOROOT").Output()
	if e != nil {
		return nil, e
	}
	f.env = append(os.Environ(), "PATH="+filepath.Join(strings.TrimSpace(string(root)), "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
	files := map[string]string{
		filepath.Join(f.source, "go.mod"):           "module author\n\ngo 1.26.9\n\nrequire github.com/viewlegacy/onprest/sdk/go v1.0.0\nreplace github.com/viewlegacy/onprest/sdk/go => " + filepath.Join(repo, "sdk/go") + "\n",
		filepath.Join(f.source, "entry.go"):         codeFixture,
		filepath.Join(f.source, "helper.go"):        "package main\nfunc fixtureCount()int{return 2}\n",
		filepath.Join(f.source, "excluded_test.go"): "package main\nfunc TestNever(){doesNotExist()}\n",
		filepath.Join(f.source, "ignored_linux.go"): "//go:build linux\n\npackage main\nimport _ \"missing.example/module\"\n",
		f.config: codeConfig,
	}
	for p, s := range files {
		if e := os.MkdirAll(filepath.Dir(p), 0700); e != nil {
			return nil, e
		}
		if e := os.WriteFile(p, []byte(s), 0600); e != nil {
			return nil, e
		}
	}
	cmd := exec.Command(f.bin, "code", "build", "--config", f.config, "--capability", "run", "--offline", "--format", "json")
	cmd.Dir = f.source
	cmd.Env = f.env
	var out, diag bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &diag
	var v map[string]any
	if e := cmd.Run(); e != nil || json.Unmarshal(out.Bytes(), &v) != nil || v["ok"] != true || strings.Contains(diag.String(), "BUSINESS_INIT") {
		return nil, fmt.Errorf("initial build: %v %s %s", e, out.String(), diag.String())
	}
	return f, nil
}

// workspace copies the built config, module and manifest so a test may change them.
func (f *codeCLIFixture) workspace(t *testing.T) (config, module, manifest string) {
	t.Helper()
	dir := t.TempDir()
	for _, name := range []string{"agent.yaml", "module.wasm", "module.wasm.manifest.json"} {
		b, e := os.ReadFile(filepath.Join(filepath.Dir(f.config), name))
		if e == nil {
			e = os.WriteFile(filepath.Join(dir, name), b, 0600)
		}
		if e != nil {
			t.Fatal(e)
		}
	}
	return filepath.Join(dir, "agent.yaml"), filepath.Join(dir, "module.wasm"), filepath.Join(dir, "module.wasm.manifest.json")
}

func (f *codeCLIFixture) run(t *testing.T, want int, dir string, args ...string) (map[string]any, string, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, f.bin, append([]string{"code"}, args...)...)
	cmd.Dir = dir
	cmd.Env = f.env
	var out, err bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &err
	e := cmd.Run()
	exit := 0
	if e != nil {
		var ee *exec.ExitError
		if !errors.As(e, &ee) {
			t.Fatal(e)
		}
		exit = ee.ExitCode()
	}
	if exit != want {
		t.Fatalf("%v exit %d want %d\nstdout %s\nstderr %s", args, exit, want, out.String(), err.String())
	}
	var v map[string]any
	if strings.Contains(strings.Join(args, " "), "--format json") {
		if e := json.Unmarshal(out.Bytes(), &v); e != nil {
			t.Fatal(e, out.String(), err.String())
		}
	}
	return v, out.String(), err.String()
}

func TestCodeCLIRealAuthorWorkflowBuild(t *testing.T) {
	f := codeCLI(t)
	config, module, manifest := f.workspace(t)
	v, _, _ := f.run(t, 0, f.source, "validate", "--module", module, "--format", "json")
	m, e := os.ReadFile(manifest)
	if e != nil {
		t.Fatal(e)
	}
	var mm codeManifest
	if e = json.Unmarshal(m, &mm); e != nil || mm.SHA256 != v["sha256"] || mm.ABI == "" || len(mm.RequiredImports) == 0 || len(mm.DependencyHash) != 64 {
		t.Fatal(mm, e)
	}
	previous, e := os.ReadFile(module)
	if e != nil || codeHash(previous) != mm.SHA256 {
		t.Fatal(e)
	}
	pairUnchanged := func() {
		t.Helper()
		b, _ := os.ReadFile(module)
		n, _ := os.ReadFile(manifest)
		if !bytes.Equal(b, previous) || !bytes.Equal(n, m) {
			t.Fatal("previous pair changed")
		}
	}
	source := t.TempDir()
	for _, name := range []string{"go.mod", "entry.go", "helper.go", "excluded_test.go", "ignored_linux.go"} {
		b, e := os.ReadFile(filepath.Join(f.source, name))
		if e == nil {
			e = os.WriteFile(filepath.Join(source, name), b, 0600)
		}
		if e != nil {
			t.Fatal(e)
		}
	}
	f.run(t, 1, source, "build", "--output", module, "--format", "json")
	pairUnchanged()

	pinned := filepath.Join(filepath.Dir(config), "pinned.yaml")
	pinnedConfig := strings.Replace(codeConfig, "module: ./module.wasm", "module: ./module.wasm, sha256: "+strings.Repeat("a", 64), 1)
	if e := os.WriteFile(pinned, []byte(pinnedConfig), 0600); e != nil {
		t.Fatal(e)
	}
	f.run(t, 1, source, "build", "--config", pinned, "--capability", "run", "--force", "--offline", "--format", "json")
	pairUnchanged()
	if after, e := os.ReadFile(pinned); e != nil || string(after) != pinnedConfig {
		t.Fatal("expected digest changed", e)
	}

	if e := os.WriteFile(filepath.Join(source, "broken.go"), []byte("package main\n invalid compiler input"), 0600); e != nil {
		t.Fatal(e)
	}
	_, raw, diag := f.run(t, 1, source, "test", "--build", "--force", "--offline", "--config", config, "--capability", "run", "--params", "{}", "--format", "json")
	if strings.Contains(diag, "BUSINESS_INIT") || strings.Contains(raw, "invalid compiler") {
		t.Fatal(raw, diag)
	}
	pairUnchanged()
	if e := os.Remove(filepath.Join(source, "broken.go")); e != nil {
		t.Fatal(e)
	}

	mismatch := filepath.Join(t.TempDir(), "module.wasm")
	if e := os.WriteFile(mismatch, previous, 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(mismatch+".manifest.json", []byte(`{"sha256":"bad","abi":"bad","compiler_version":"go1.26.9","dependency_hash":"bad","required_imports":[]}`), 0600); e != nil {
		t.Fatal(e)
	}
	f.run(t, 1, source, "validate", "--module", mismatch, "--format", "json")
	if e := os.Remove(mismatch + ".manifest.json"); e != nil {
		t.Fatal(e)
	}
	if v, _, _ := f.run(t, 0, source, "validate", "--module", mismatch, "--format", "json"); v["sha256"] != mm.SHA256 {
		t.Fatal(v)
	}

	f.run(t, 0, source, "test", "--build", "--force", "--offline", "--config", config, "--capability", "run", "--params", `{"scenario":"zero"}`)
	if b, _ := os.ReadFile(filepath.Join(source, "entry.go")); string(b) != codeFixture {
		t.Fatal("source changed")
	}
	if _, e := os.Stat(filepath.Join(source, "go.sum")); !os.IsNotExist(e) {
		t.Fatal("go.sum created", e)
	}
	entries, _ := os.ReadDir(filepath.Dir(config))
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".onprest-") {
			t.Fatal("build temp leaked", e.Name())
		}
	}
}

func TestCodeCLIRealAuthorWorkflow(t *testing.T) {
	f := codeCLI(t)
	config, _, _ := f.workspace(t)
	v, raw, diag := f.run(t, 0, f.source, "test", "--config", config, "--capability", "run", "--format", "json", "--params", `{"nullable":null}`, "--log-level", "debug")
	data := v["data"].(map[string]any)
	if !strings.Contains(raw, "9007199254740993") || data["nullable"] != nil || len(v["files"].([]any)) != 2 || strings.Contains(raw, "PRIVATE_") || !strings.Contains(diag, "PRIVATE_DEBUG") || strings.ContainsRune(diag, '\x1b') {
		t.Fatal(raw, diag)
	}
	for _, f := range v["files"].([]any) {
		m := f.(map[string]any)
		if m["sha256"] != codeHash([]byte("hello")) || m["size_bytes"] != float64(5) || m["saved_path"] != nil || m["uri"] != nil {
			t.Fatal(m)
		}
	}
	limited := strings.Replace(codeConfig, codeRunPolicy, "    policy: {timeout: 60s, max_output_file_bytes: 4}", 1)
	if e := os.WriteFile(config, []byte(limited), 0600); e != nil {
		t.Fatal(e)
	}
	v, _, _ = f.run(t, 1, f.source, "test", "--config", config, "--capability", "run", "--format", "json")
	if v["error"].(map[string]any)["code"] != "LIMIT_EXCEEDED" {
		t.Fatal(v)
	}
}

func TestCodeCLIRealAuthorWorkflowFiles(t *testing.T) {
	f := codeCLI(t)
	config, _, _ := f.workspace(t)
	tmp := t.TempDir()
	write := func(t *testing.T, p, s string) {
		t.Helper()
		if e := os.WriteFile(p, []byte(s), 0600); e != nil {
			t.Fatal(e)
		}
	}
	test := func(t *testing.T, want int, extras ...string) (map[string]any, string, string) {
		t.Helper()
		return f.run(t, want, f.source, append([]string{"test", "--config", config, "--capability", "run", "--format", "json"}, extras...)...)
	}
	t.Run("params-file-local-inputs-and-saved-output", func(t *testing.T) {
		outDir := t.TempDir()
		local := filepath.Join(tmp, "input = unknown.ext")
		write(t, local, "12345678")
		params := filepath.Join(tmp, "params.json")
		write(t, params, `{"scenario":"input","documents":[null,null]}`)
		v, _, _ := test(t, 0, "--params-file", params, "--input-file", "/documents/0="+local, "--input-file", "/documents/1="+local, "--input-mime", "/documents/1=text/plain", "--output-dir", outDir)
		files := v["files"].([]any)
		if len(files) != 2 || files[0].(map[string]any)["mime_type"] != "application/octet-stream" || files[1].(map[string]any)["mime_type"] != "text/plain" {
			t.Fatal(v)
		}
		for i, f := range files {
			m := f.(map[string]any)
			b, e := os.ReadFile(m["saved_path"].(string))
			if e != nil || string(b) != "12345678" || m["sha256"] != codeHash(b) || !strings.HasSuffix(m["saved_path"].(string), fmt.Sprintf("%04d.ext", i+1)) {
				t.Fatal(m, e)
			}
		}
	})
	t.Run("stdout-failure-preserves-completed-output", func(t *testing.T) {
		outDir := t.TempDir()
		r, w, e := os.Pipe()
		if e != nil {
			t.Fatal(e)
		}
		r.Close()
		cmd := exec.Command(f.bin, "code", "test", "--config", config, "--capability", "run", "--format", "json", "--output-dir", outDir)
		cmd.Dir = f.source
		cmd.Env = f.env
		cmd.Stdout = w
		var diag bytes.Buffer
		cmd.Stderr = &diag
		e = cmd.Run()
		w.Close()
		ee, ok := e.(*exec.ExitError)
		if !ok || ee.ExitCode() != 1 || strings.Count(diag.String(), "saved output remains:") != 2 {
			t.Fatal(e, diag.String())
		}
		after, _ := os.ReadDir(outDir)
		if len(after) != 1 {
			t.Fatal("completed output removed", after)
		}
	})
	t.Run("strict-local-input-before-business", func(t *testing.T) {
		regular := filepath.Join(tmp, "regular.txt")
		write(t, regular, "valid")
		link := filepath.Join(tmp, "regular-link.txt")
		if e := os.Symlink(regular, link); e != nil {
			t.Fatal("native file symlink fixture required", e)
		}
		destination := t.TempDir()
		v, raw, diag := test(t, 1, "--params", `{"scenario":"input","documents":[null]}`, "--input-file", "/documents/0="+link, "--output-dir", destination)
		if strings.Contains(diag, "BUSINESS_ENTER") || v["error"].(map[string]any)["code"] != "VALIDATION_FAILED" || strings.Contains(raw, link) {
			t.Fatal(v, raw, diag)
		}
		if entries, e := os.ReadDir(destination); e != nil || len(entries) != 0 {
			t.Fatal("rejected input leaked output/temp", entries, e)
		}
	})
	t.Run("forced-termination-is-unfinished-and-manually-removable", func(t *testing.T) {
		isolated := t.TempDir()
		spool := t.TempDir()
		cmd := exec.Command(f.bin, "code", "test", "--config", config, "--capability", "run", "--params", `{"scenario":"timeout"}`, "--output-dir", isolated, "--format", "json")
		cmd.Dir = f.source
		cmd.Env = append(f.env, "TMPDIR="+spool)
		cmd.Stdout = io.Discard
		stderr, e := cmd.StderrPipe()
		if e != nil {
			t.Fatal(e)
		}
		if e = cmd.Start(); e != nil {
			t.Fatal(e)
		}
		scanner := bufio.NewScanner(stderr)
		entered := false
		for scanner.Scan() {
			if strings.Contains(scanner.Text(), "BUSINESS_ENTER") {
				entered = true
				break
			}
		}
		cmd.Process.Kill()
		cmd.Wait()
		if !entered {
			t.Fatal("business marker missing")
		}
		entries, e := os.ReadDir(isolated)
		if e != nil || len(entries) != 1 || !strings.HasPrefix(entries[0].Name(), ".onprest-code-") {
			t.Fatal("unfinished output indistinguishable", entries, e)
		}
		if e = os.RemoveAll(filepath.Join(isolated, entries[0].Name())); e != nil {
			t.Fatal(e)
		}
	})
}

func TestCodeLocalInputBindingsBeforeExecution(t *testing.T) {
	cfg, e := contract.Compile([]byte(codeConfig))
	if e != nil {
		t.Fatal(e)
	}
	c := cfg.Capabilities["run"]
	dir := t.TempDir()
	options, e := runtimeArtifactOptions(cfg.Runtime, filepath.Join(dir, "spool"))
	if e != nil {
		t.Fatal(e)
	}
	store, e := artifacts.Open(options)
	if e != nil {
		t.Fatal(e)
	}
	defer store.Close()
	local := filepath.Join(dir, "input = unknown.ext")
	large := filepath.Join(dir, "large.txt")
	for p, s := range map[string]string{local: "12345678", large: "123456789"} {
		if e := os.WriteFile(p, []byte(s), 0600); e != nil {
			t.Fatal(e)
		}
	}
	inline := `{"name":"a.txt","mime_type":"text/plain","data":"Zg=="}`
	receive := func(id, documents string, files, mimes []string) (map[string]any, error) {
		owner := artifacts.Owner{RequestID: id, CallerBinding: "code-cli", Capability: "run", DefinitionHash: "definition", AuthGeneration: id}
		request, e := store.BeginInput(context.Background(), owner, c, time.Now().Add(time.Minute))
		if e != nil {
			t.Fatal(e)
		}
		defer func() { request.Abort(owner); request.ReleaseStopped(owner) }()
		params, e := codeReadParams(codeOptions{params: `{"documents":` + documents + `}`, set: map[string]bool{"params": true}}, c)
		if e != nil {
			t.Fatal(e)
		}
		return codeReceiveInput(context.Background(), codeOptions{inputFiles: files, inputMIMEs: mimes}, c, request, owner, params)
	}
	for name, test := range map[string]struct {
		documents    string
		files, mimes []string
	}{
		"duplicate":         {"[null]", []string{"/documents/0=" + local, "/documents/0=" + local}, nil},
		"unused-file":       {"[null]", []string{"/documents/0=" + local, "/documents/1=" + local}, nil},
		"unused-mime":       {"[null]", []string{"/documents/0=" + local}, []string{"/missing=text/plain"}},
		"directory":         {"[null]", []string{"/documents/0=" + dir}, nil},
		"missing":           {"[null]", []string{"/documents/0=" + filepath.Join(dir, "missing")}, nil},
		"invalid-mime":      {"[null]", []string{"/documents/0=" + local}, []string{"/documents/0=bad"}},
		"null-without-file": {"[null]", nil, nil},
		"inline-with-file":  {"[" + inline + "]", []string{"/documents/0=" + local}, nil},
		"inline-with-mime":  {"[" + inline + "]", nil, []string{"/documents/0=text/plain"}},
		"byte-limit":        {"[null]", []string{"/documents/0=" + large}, nil},
	} {
		if _, e := receive(name, test.documents, test.files, test.mimes); e == nil {
			t.Fatal(name, "accepted")
		}
	}
	out, e := receive("valid", "[null,null]", []string{"/documents/0=" + local, "/documents/1=" + local}, []string{"/documents/1=text/plain"})
	if e != nil {
		t.Fatal(e)
	}
	documents := out["documents"].([]any)
	first, second := documents[0].(contract.FileValue), documents[1].(contract.FileValue)
	if first.Name != "input = unknown.ext" || first.MIMEType != "application/octet-stream" || second.MIMEType != "text/plain" || first.SizeBytes != 8 || first.SHA256 != codeHash([]byte("12345678")) {
		t.Fatal(documents)
	}
	if _, e := beginCodeOutput(filepath.Join(dir, "missing"), "01J00000000000000000000000"); e == nil {
		t.Fatal("missing output directory accepted")
	}
}

func TestCodeBuildOfflineEnvironmentAndSourceDirectory(t *testing.T) {
	values := map[string]string{}
	for _, entry := range codeEnvironment(true) {
		k, v, _ := strings.Cut(entry, "=")
		values[k] = v
	}
	if values["GOPROXY"] != "off" || values["GOTOOLCHAIN"] != "local" || values["GOSUMDB"] != "off" || values["GOFLAGS"] != "" || values["GOWORK"] != "off" || values["GOOS"] != "wasip1" || values["GOARCH"] != "wasm" {
		t.Fatal(values)
	}
	for _, entry := range codeEnvironment(false) {
		if entry == "GOPROXY=off" {
			t.Fatal("online build forced offline proxy")
		}
	}
	dir := t.TempDir()
	file := filepath.Join(dir, "entry.go")
	if e := os.WriteFile(file, []byte("package main\nfunc main(){}\n"), 0600); e != nil {
		t.Fatal(e)
	}
	output := filepath.Join(dir, "module.wasm")
	if code := handleCodeCLI(context.Background(), []string{"build", "--source", file, "--output", output, "--format", "json"}, io.Discard, io.Discard); code != 1 {
		t.Fatal(code)
	}
	if _, e := os.Stat(output); !os.IsNotExist(e) {
		t.Fatal("rejected source produced a module", e)
	}
}
