package main

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

const (
	testVersion = "1.2.12"
	testTag     = "v1.2.12"
	testSHA     = "0123456789abcdef0123456789abcdef01234567"
	testRunURL  = "https://github.com/viewlegacy/onprest/actions/runs/123"
)

var testTargets = []string{"linux/amd64", "windows/amd64"}

type testFile struct {
	name, body, link string
	mode             int64
	kind             byte
}

type testRelease struct {
	archives map[string][]testFile
	text     map[string]string
}

func validRelease() testRelease {
	r := testRelease{archives: map[string][]testFile{}, text: map[string]string{}}
	var headings []string
	for _, target := range testTargets {
		name := strings.ReplaceAll(target, "/", "-")
		ext := ""
		if strings.HasPrefix(name, "windows-") {
			ext = ".exe"
		}
		root := "onprest-" + testVersion + "-" + name + "/"
		files := []testFile{{name: root, mode: 0o755, kind: tar.TypeDir}, {name: root + "dependencies/", mode: 0o755, kind: tar.TypeDir}}
		for _, binary := range []string{"gateway", "agent"} {
			files = append(files,
				testFile{name: root + "onprest-" + binary + ext, body: "#!/bin/sh\necho " + testVersion + "\n# onprest-release-version:" + testVersion + "\n", mode: 0o755},
				testFile{name: root + "dependencies/onprest-" + binary + ".txt", body: "\tpath\tgithub.com/viewlegacy/onprest/cmd/" + binary + "\n", mode: 0o644})
			headings = append(headings, name+"/onprest-"+binary+ext)
		}
		for _, file := range []string{"LICENSE", "gateway.env.example", "capability.yaml.example", "INSTALL.md"} {
			files = append(files, testFile{name: root + file, body: file + "\n", mode: 0o644})
		}
		manifest := "version=" + testVersion + "\nrelease_tag=" + testTag + "\ncommit_sha=" + testSHA + "\ntarget=" + name +
			"\ngateway=onprest-gateway" + ext + "\nagent=onprest-agent" + ext + "\nrelease_ready_url=" + testRunURL + "\n"
		files = append(files, testFile{name: root + "RELEASE-MANIFEST.txt", body: manifest, mode: 0o644})
		r.archives[archiveAssetName(name)] = files
	}
	quickstart := "onprest-" + testVersion + "-quickstart/"
	r.archives[quickstartAssetName] = []testFile{{name: quickstart, mode: 0o755, kind: tar.TypeDir}}
	for _, file := range quickstartFiles() {
		r.archives[quickstartAssetName] = append(r.archives[quickstartAssetName], testFile{name: quickstart + file, body: file + "\n", mode: 0o644})
	}
	r.text["RELEASE-EVIDENCE.txt"] = "release_tag=" + testTag + "\nversion=" + testVersion + "\ncommit_sha=" + testSHA + "\nrelease_ready_url=" + testRunURL +
		"\nrelease_workflow=viewlegacy/onprest/.github/workflows/release.yml\nrelease_ref=refs/tags/" + testTag + "\n"
	dependencies := "Onprest release dependencies\nrelease_tag=" + testTag + "\ncommit_sha=" + testSHA + "\n"
	vulnerability := "Onprest release vulnerability scans\nversion=" + testVersion + "\ncommit_sha=" + testSHA + "\n\n## source ./...\nNo vulnerabilities found.\n"
	for _, heading := range headings {
		dependencies += "\n## " + heading + "\npath\n"
		vulnerability += "\n## " + heading + "\nNo vulnerabilities found.\n"
	}
	r.text["DEPENDENCIES.txt"] = dependencies
	r.text["VULNERABILITY-EVIDENCE.txt"] = vulnerability
	return r
}

func (r testRelease) write(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for name, files := range r.archives {
		if strings.HasSuffix(name, ".zip") {
			writeTestZip(t, filepath.Join(dir, name), files)
		} else {
			writeTestTarGz(t, filepath.Join(dir, name), files)
		}
	}
	for name, body := range r.text {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	names := append([]string{}, mapKeys(r.archives)...)
	names = append(names, mapKeys(r.text)...)
	sort.Strings(names)
	var sums strings.Builder
	for _, name := range names {
		body, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		digest := sha256.Sum256(body)
		sums.WriteString(hex.EncodeToString(digest[:]) + "  " + name + "\n")
	}
	if err := os.WriteFile(filepath.Join(dir, "SHA256SUMS"), []byte(sums.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func mapKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	return keys
}

func writeTestTarGz(t *testing.T, path string, files []testFile) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	for _, file := range files {
		kind := file.kind
		if kind == 0 {
			kind = tar.TypeReg
		}
		header := &tar.Header{Name: file.name, Mode: file.mode, Typeflag: kind, Linkname: file.link}
		if kind == tar.TypeReg {
			header.Size = int64(len(file.body))
		}
		if err := tw.WriteHeader(header); err != nil {
			t.Fatal(err)
		}
		if kind == tar.TypeReg {
			if _, err := tw.Write([]byte(file.body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, closer := range []func() error{tw.Close, gz.Close, f.Close} {
		if err := closer(); err != nil {
			t.Fatal(err)
		}
	}
}

func writeTestZip(t *testing.T, path string, files []testFile) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for _, file := range files {
		header := &zip.FileHeader{Name: file.name, Method: zip.Store}
		mode := os.FileMode(file.mode)
		switch file.kind {
		case tar.TypeDir:
			mode |= os.ModeDir
		case tar.TypeSymlink:
			mode |= os.ModeSymlink
		case tar.TypeChar:
			mode |= os.ModeDevice
		}
		header.SetMode(mode)
		w, err := zw.CreateHeader(header)
		if err != nil {
			t.Fatal(err)
		}
		if file.kind != tar.TypeDir {
			if _, err := w.Write([]byte(file.body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, closer := range []func() error{zw.Close, f.Close} {
		if err := closer(); err != nil {
			t.Fatal(err)
		}
	}
}

func editFile(r *testRelease, archive, suffix string, edit func(*testFile)) {
	for i := range r.archives[archive] {
		if strings.HasSuffix(r.archives[archive][i].name, suffix) {
			edit(&r.archives[archive][i])
		}
	}
}

func dropFile(r *testRelease, archive, suffix string) {
	var kept []testFile
	for _, file := range r.archives[archive] {
		if !strings.HasSuffix(file.name, suffix) {
			kept = append(kept, file)
		}
	}
	r.archives[archive] = kept
}

func addFile(r *testRelease, archive, name string) {
	r.archives[archive] = append(r.archives[archive], testFile{name: name, body: "must not be extracted", mode: 0o644})
}

func extractArgs(dir, archive, target string) []string {
	return []string{filepath.Join(dir, archive), filepath.Join(dir, "out"), testVersion, testTag, testSHA, testRunURL, target, filepath.Join(dir, "SHA256SUMS")}
}

func verifyArgs(dir string) []string {
	return append([]string{dir, testVersion, testTag, testSHA, testRunURL}, testTargets...)
}

func TestValidReleaseVerifiesAndExtracts(t *testing.T) {
	dir := validRelease().write(t)
	if err := run(verifyArgs(dir)); err != nil {
		t.Fatal(err)
	}
	for archive, target := range map[string]string{"onprest-linux-amd64.tar.gz": "linux/amd64", "onprest-windows-amd64.zip": "windows/amd64", quickstartAssetName: "quickstart"} {
		args := extractArgs(dir, archive, target)
		args[1] = filepath.Join(t.TempDir(), "out")
		if err := runExtract(args); err != nil {
			t.Fatalf("%s: %v", archive, err)
		}
		want := 8
		if target == "quickstart" {
			want = len(quickstartFiles())
		}
		if entries, err := os.ReadDir(filepath.Join(args[1], "onprest-"+testVersion+"-"+strings.ReplaceAll(target, "/", "-"))); err != nil || len(entries) != want {
			t.Fatalf("%s extracted %d entries, want %d: %v", archive, len(entries), want, err)
		}
	}
}

func TestTamperedReleaseIsRejected(t *testing.T) {
	const linux, windows = "onprest-linux-amd64.tar.gz", "onprest-windows-amd64.zip"
	linuxRoot, windowsRoot, quickstartRoot := "onprest-1.2.12-linux-amd64/", "onprest-1.2.12-windows-amd64/", "onprest-1.2.12-quickstart/"
	escape := filepath.ToSlash(filepath.Join(t.TempDir(), "onprest-verifier-escape"))
	for _, tc := range []struct {
		name, archive, target string
		mutate                func(*testRelease)
		after                 func(dir string)
		args                  func(args []string)
	}{
		{name: "manifest mismatch", archive: linux, mutate: func(r *testRelease) {
			editFile(r, linux, "/RELEASE-MANIFEST.txt", func(f *testFile) { f.body = strings.Replace(f.body, "version=1.2.12", "version=9.9.9", 1) })
		}},
		{name: "binary version marker mismatch", archive: linux, mutate: func(r *testRelease) {
			editFile(r, linux, "/onprest-agent", func(f *testFile) { f.body = strings.ReplaceAll(f.body, "1.2.12", "9.9.9") })
		}},
		{name: "unix binary loses executable mode", archive: linux, mutate: func(r *testRelease) {
			editFile(r, linux, "/onprest-gateway", func(f *testFile) { f.mode = 0o644 })
		}},
		{name: "dependency report for another command", archive: linux, mutate: func(r *testRelease) {
			editFile(r, linux, "/dependencies/onprest-agent.txt", func(f *testFile) { f.body = "\tpath\tgithub.com/viewlegacy/onprest/cmd/gateway\n" })
		}},
		{name: "required entry empty", archive: linux, mutate: func(r *testRelease) { editFile(r, linux, "/LICENSE", func(f *testFile) { f.body = "" }) }},
		{name: "required entry missing", archive: linux, mutate: func(r *testRelease) { dropFile(r, linux, "/INSTALL.md") }},
		{name: "symlink entry", archive: linux, mutate: func(r *testRelease) {
			editFile(r, linux, "/INSTALL.md", func(f *testFile) { f.kind, f.link, f.body = tar.TypeSymlink, "../outside", "" })
		}},
		{name: "hardlink entry", archive: linux, mutate: func(r *testRelease) {
			editFile(r, linux, "/INSTALL.md", func(f *testFile) { f.kind, f.link, f.body = tar.TypeLink, linuxRoot+"LICENSE", "" })
		}},
		{name: "relative traversal entry", archive: linux, mutate: func(r *testRelease) { addFile(r, linux, "../onprest-verifier-escape") }},
		{name: "absolute tar entry", archive: linux, mutate: func(r *testRelease) { addFile(r, linux, escape) }},
		{name: "duplicate tar entry", archive: linux, mutate: func(r *testRelease) { addFile(r, linux, linuxRoot+"LICENSE") }},
		{name: "extra tar entry", archive: linux, mutate: func(r *testRelease) { addFile(r, linux, linuxRoot+"EXTRA") }},
		{name: "quickstart required entry missing", archive: quickstartAssetName, mutate: func(r *testRelease) { dropFile(r, quickstartAssetName, "/postgres-init.sql") }},
		{name: "quickstart extra entry", archive: quickstartAssetName, mutate: func(r *testRelease) { addFile(r, quickstartAssetName, quickstartRoot+"EXTRA") }},
		{name: "quickstart traversal entry", archive: quickstartAssetName, mutate: func(r *testRelease) {
			addFile(r, quickstartAssetName, "../onprest-quickstart-escape")
		}},
		{name: "relative traversal zip entry", archive: windows, mutate: func(r *testRelease) { addFile(r, windows, "../onprest-verifier-escape") }},
		{name: "absolute zip entry", archive: windows, mutate: func(r *testRelease) { addFile(r, windows, escape) }},
		{name: "backslash zip entry", archive: windows, mutate: func(r *testRelease) { addFile(r, windows, `..\onprest-verifier-escape`) }},
		{name: "zip symlink entry", archive: windows, mutate: func(r *testRelease) {
			editFile(r, windows, "/INSTALL.md", func(f *testFile) { f.kind = tar.TypeSymlink })
		}},
		{name: "zip special mode entry", archive: windows, mutate: func(r *testRelease) {
			editFile(r, windows, "/INSTALL.md", func(f *testFile) { f.kind = tar.TypeChar })
		}},
		{name: "duplicate zip entry", archive: windows, mutate: func(r *testRelease) { addFile(r, windows, windowsRoot+"LICENSE") }},
		{name: "extra zip entry", archive: windows, mutate: func(r *testRelease) { addFile(r, windows, windowsRoot+"EXTRA") }},
		{name: "source vulnerability scan missing", mutate: func(r *testRelease) {
			r.text["VULNERABILITY-EVIDENCE.txt"] = strings.Replace(r.text["VULNERABILITY-EVIDENCE.txt"], "## source ./...\n", "", 1)
		}},
		{name: "vulnerability evidence has another SHA", mutate: func(r *testRelease) {
			r.text["VULNERABILITY-EVIDENCE.txt"] = strings.Replace(r.text["VULNERABILITY-EVIDENCE.txt"], testSHA, strings.Repeat("0", 40), 1)
		}},
		{name: "vulnerability found", mutate: func(r *testRelease) {
			r.text["VULNERABILITY-EVIDENCE.txt"] = strings.Replace(r.text["VULNERABILITY-EVIDENCE.txt"], "No vulnerabilities found.", "Vulnerability #1: GO-0000-0000", 1)
		}},
		{name: "dependency evidence missing binary", mutate: func(r *testRelease) {
			r.text["DEPENDENCIES.txt"] = strings.Replace(r.text["DEPENDENCIES.txt"], "## windows-amd64/onprest-agent.exe\n", "", 1)
		}},
		{name: "release evidence has another tag", mutate: func(r *testRelease) {
			r.text["RELEASE-EVIDENCE.txt"] = strings.Replace(r.text["RELEASE-EVIDENCE.txt"], "refs/tags/v1.2.12", "refs/tags/v1.2.11", 1)
		}},
		{name: "unexpected top-level asset", mutate: func(r *testRelease) { r.text["EXTRA.txt"] = "extra\n" }},
		{name: "archive corrupted after checksums", archive: linux, after: func(dir string) {
			f, err := os.OpenFile(filepath.Join(dir, linux), os.O_APPEND|os.O_WRONLY, 0)
			if err == nil {
				_, err = f.WriteString("corrupt")
				err = errors.Join(err, f.Close())
			}
			if err != nil {
				t.Fatal(err)
			}
		}},
		{name: "archive missing from checksums", archive: linux, after: func(dir string) {
			path := filepath.Join(dir, "SHA256SUMS")
			body, err := os.ReadFile(path)
			if err == nil {
				var kept []string
				for _, line := range strings.SplitAfter(string(body), "\n") {
					if !strings.HasSuffix(line, " "+linux+"\n") {
						kept = append(kept, line)
					}
				}
				err = os.WriteFile(path, []byte(strings.Join(kept, "")), 0o644)
			}
			if err != nil {
				t.Fatal(err)
			}
		}},
		{name: "extract with another version", archive: linux, args: func(a []string) { a[2], a[3] = "1.2.11", "v1.2.11" }},
		{name: "extract with mismatched tag", archive: linux, args: func(a []string) { a[3] = "v1.2.11" }},
		{name: "extract with another SHA", archive: linux, args: func(a []string) { a[4] = strings.Repeat("0", 40) }},
		{name: "extract with another run", archive: linux, args: func(a []string) { a[5] = "https://github.com/viewlegacy/onprest/actions/runs/124" }},
		{name: "extract as another target", archive: linux, target: "linux/arm64"},
		{name: "extract quickstart as platform archive", archive: quickstartAssetName, target: "linux/amd64"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := validRelease()
			if tc.mutate != nil {
				tc.mutate(&r)
			}
			dir := r.write(t)
			if tc.after != nil {
				tc.after(dir)
			}
			if tc.args == nil && tc.target == "" {
				if err := run(verifyArgs(dir)); err == nil {
					t.Fatal("verification accepted the tampered release")
				}
			}
			if tc.archive == "" {
				return
			}
			target := tc.target
			if target == "" {
				target = map[string]string{linux: "linux/amd64", windows: "windows/amd64", quickstartAssetName: "quickstart"}[tc.archive]
			}
			args := extractArgs(dir, tc.archive, target)
			if tc.args != nil {
				tc.args(args)
			}
			if err := runExtract(args); err == nil {
				t.Fatal("extraction accepted the tampered archive")
			}
			if entries, err := os.ReadDir(args[1]); !os.IsNotExist(err) && (err != nil || len(entries) != 0) {
				t.Fatalf("failed extraction wrote output: %v %v", entries, err)
			}
			if _, err := os.Lstat(filepath.FromSlash(escape)); !os.IsNotExist(err) {
				t.Fatalf("unsafe archive path was created: %s", escape)
			}
		})
	}
}
