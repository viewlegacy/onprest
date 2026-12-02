package wasmruntime

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	es "github.com/tetratelabs/wazero/experimental/sys"
	"github.com/viewlegacy/onprest/internal/agent/filesystem"
	"github.com/viewlegacy/onprest/internal/contract"
)

func directSession(t *testing.T, l Limits) (*session, string) {
	t.Helper()
	r, _, _, base := bridgeSetup(t, false, "")
	s := newSession(context.Background(), r.Store, l, &diagnostics{})
	s.bridge = r.Bridge
	s.roots = map[string]*filesystem.Root{}
	t.Cleanup(func() {
		if e := s.cleanup(); e != nil {
			t.Error(e)
		}
	})
	return s, base
}
func directCall(t *testing.T, s *session, method string, args map[string]any) (map[string]json.RawMessage, int32) {
	t.Helper()
	if args == nil {
		args = map[string]any{}
	}
	b, _ := json.Marshal(map[string]any{"method": method, "args": args})
	id, c := s.call(b)
	if c != 0 {
		return nil, c
	}
	var out bytes.Buffer
	for {
		b, n := s.read(id, Chunk)
		if n < 0 {
			t.Fatal(n)
		}
		out.Write(b)
		if n == 0 {
			break
		}
	}
	if n := s.close(id); n != 0 {
		t.Fatal(n)
	}
	v := map[string]json.RawMessage{}
	if e := json.Unmarshal(out.Bytes(), &v); e != nil {
		t.Fatal(e)
	}
	return v, 0
}
func directOpenBody(t *testing.T, s *session, path string, flags int) int64 {
	t.Helper()
	v, c := directCall(t, s, "files.wasi_open", map[string]any{"path": path, "flags": flags})
	if c != 0 {
		t.Fatal(c)
	}
	var id int64
	json.Unmarshal(v["body_handle"], &id)
	return id
}

// directSandbox applies the sandbox that bridgeSetup gives a real worker.
func directSandbox(s *session, base string, on bool, access string) {
	s.bridge.Sandbox = map[string]any{"enabled": on}
	if on {
		grants := []any{}
		if access != "" {
			grants = append(grants, map[string]any{"root": base, "access": access})
		}
		s.bridge.Sandbox["permissions"] = map[string]any{"filesystem": grants, "http": []any{}, "environment": []string{}}
	}
}

// directStep performs one fixture "bridge" step in-process. code is 1 when
// the call was admitted, otherwise the host's negative code.
func directStep(t *testing.T, s *session, method string, args map[string]any, data []byte, read bool) (code int32, control map[string]json.RawMessage, body []byte, bodyCode int32) {
	t.Helper()
	b, _ := json.Marshal(map[string]any{"method": method, "args": args})
	id, c := s.call(b)
	if c != 0 {
		return c, nil, nil, 0
	}
	var raw []byte
	for {
		chunk, n := s.read(id, Chunk)
		if n < 0 {
			t.Fatal(n)
		}
		raw = append(raw, chunk...)
		if n == 0 {
			break
		}
	}
	s.close(id)
	control = map[string]json.RawMessage{}
	if e := json.Unmarshal(raw, &control); e != nil {
		t.Fatal(e)
	}
	control["raw"] = raw
	var h int64
	if json.Unmarshal(control["body_handle"], &h) != nil || h == 0 {
		return 1, control, nil, 0
	}
	for read {
		chunk, n := s.read(h, Chunk)
		if n <= 0 {
			bodyCode = n
			break
		}
		body = append(body, chunk...)
	}
	for !read && len(data) > 0 {
		n := s.write(h, data[:min(len(data), Chunk)])
		if n <= 0 {
			bodyCode = n
			break
		}
		data = data[n:]
	}
	s.close(h)
	return 1, control, body, bodyCode
}
func TestWasmReadDirEntryInfoBudget(t *testing.T) {
	t.Parallel()
	for _, on := range []bool{false, true} {
		for count := 0; count <= 2; count++ {
			for _, delta := range []int64{-1, 0, 1} {
				l := DefaultLimits()
				l.FileOperations = int64(1+count) + delta
				if l.FileOperations < 1 {
					continue
				}
				s, base := directSession(t, l)
				directSandbox(s, base, on, "read_write")
				for i := 0; i < count; i++ {
					os.WriteFile(filepath.Join(base, string(rune('a'+i))), []byte("x"), 0600)
				}
				_, control, body, _ := directStep(t, s, "files.read_dir", map[string]any{"path": "."}, nil, true)
				var code int64
				json.Unmarshal(control["error"], &code)
				want := count
				if delta < 0 {
					want--
				}
				if len(bytes.Split(bytes.TrimSpace(body), []byte("\n"))) != max(1, want) || (len(body) == 0) != (want == 0) || (code == 4) != (delta < 0) {
					t.Fatal(on, count, delta, code, string(body))
				}
			}
		}
	}
	// A dangling link is described from its own metadata, without being opened,
	// and its inspection still consumes exactly one operation.
	s, base := directSession(t, DefaultLimits())
	s.bridge.Sandbox = map[string]any{"enabled": true, "permissions": map[string]any{"filesystem": []any{map[string]any{"root": base, "access": "read"}}}}
	if e := os.Symlink("missing", filepath.Join(base, "entry")); e != nil {
		t.Fatal(e)
	}
	v, c := directCall(t, s, "files.read_dir", map[string]any{"path": "."})
	if c != 0 {
		t.Fatal(c)
	}
	var code int32
	json.Unmarshal(v["error"], &code)
	if code != 0 || s.operations != 2 {
		t.Fatal(code, s.operations)
	}
}
func TestWasmRawReadDirFileOperationsBudget(t *testing.T) {
	t.Parallel()
	for _, on := range []bool{false, true} {
		r, m, c, base := bridgeSetup(t, on, "read_write")
		for _, name := range []string{"a", "b"} {
			os.WriteFile(filepath.Join(base, name), []byte("x"), 0600)
		}
		for _, delta := range []int64{-1, 0} {
			l := DefaultLimits()
			l.FileOperations = 5 + delta
			raw := bridgeRun(t, r, m, c, map[string]any{"scenario": "raw_readdir", "path": filesystem.WASIPath(base)}, l).(map[string]any)
			want := 2
			if delta < 0 {
				want = 0
			}
			if len(raw["names"].([]any)) != want || (raw["error"] != "") != (delta < 0) {
				t.Fatal(on, delta, raw)
			}
		}
	}
}
func TestWasmTruncateRefundAndBoundaries(t *testing.T) {
	t.Parallel()
	l := DefaultLimits()
	l.WriteBytes = 4
	l.TotalWriteBytes = 4
	s, base := directSession(t, l)
	p := filepath.Join(base, "x")
	os.WriteFile(p, []byte("x"), 0600)
	readonly, e := os.Open(p)
	if e != nil {
		t.Fatal(e)
	}
	bad := &business{file: readonly, writable: true, size: 1}
	id := s.id(&handle{kind: "fs", business: bad})
	_, code := directCall(t, s, "files.truncate", map[string]any{"body_handle": id, "size": int64(4)})
	if code == 0 || s.writeBytes != 0 || bad.write != 0 || s.bridge.Effects.Outcome() == "committed" {
		t.Fatal(code, s.writeBytes, bad.write)
	}
	body, _ := os.ReadFile(p)
	if string(body) != "x" {
		t.Fatal(string(body))
	}
	s.close(id)
	good := directOpenBody(t, s, "x", os.O_RDWR)
	for _, size := range []int64{6, 5, 4} {
		_, code = directCall(t, s, "files.truncate", map[string]any{"body_handle": good, "size": size})
		if (code == limit) != (size == 6) {
			t.Fatal(size, code)
		}
	}
	if s.writeBytes != 4 || s.handles[good].business.write != 4 {
		t.Fatal(s.writeBytes)
	}
	// A failed growth reservation has not starved the next normal write.
	s.close(good)
	l = DefaultLimits()
	l.WriteBytes = 4
	l.TotalWriteBytes = 4
	s, base = directSession(t, l)
	os.WriteFile(filepath.Join(base, "x"), []byte("x"), 0600)
	f, _ := os.Open(filepath.Join(base, "x"))
	bad = &business{file: f, writable: true}
	id = s.id(&handle{kind: "fs", business: bad})
	directCall(t, s, "files.truncate", map[string]any{"body_handle": id, "size": int64(4)})
	s.close(id)
	good = directOpenBody(t, s, "out", os.O_WRONLY|os.O_CREATE)
	if n := s.write(good, []byte("abcd")); n != 4 {
		t.Fatal(n)
	}
	s.close(good)
}
func TestWasmEOFCurrentSizeAndSeekABI(t *testing.T) {
	t.Parallel()
	r, m, c, base := bridgeSetup(t, true, "read_write")
	path := filepath.Join(base, "x")
	for _, size := range []int{1, 2} {
		os.WriteFile(path, []byte("a"), 0600)
		l := DefaultLimits()
		l.ReadBytes = 1
		l.TotalReadBytes = 1
		raw := bridgeRun(t, r, m, c, map[string]any{"scenario": "raw_eof", "path": filesystem.WASIPath(path), "size": size}, l).(map[string]any)
		if raw["first"] != int64(1) || raw["next"] != int64(0) || raw["error"] != (size > 1) {
			t.Fatal(size, raw)
		}
	}
	os.WriteFile(path, []byte("abcd"), 0600)
	v := bridgeRun(t, r, m, c, map[string]any{"scenario": "seek_abi", "path": "x"}, DefaultLimits()).(map[string]any)
	for i, n := range v["abi"].([]any) {
		want := int64(0)
		if i < 3 {
			want = -1
		}
		if n != want {
			t.Fatal(v)
		}
	}
	for i, n := range v["raw"].([]any) {
		want := int64(0)
		if i < 2 {
			want = 28
		}
		if n != want {
			t.Fatal(v)
		}
	}
	body, _ := os.ReadFile(path)
	if string(body) != "abcd" {
		t.Fatal(string(body))
	}
	for _, quota := range []int64{0, 1} {
		for _, size := range []int64{0, 1, 2, 5} {
			l := DefaultLimits()
			l.ReadBytes = quota
			l.TotalReadBytes = quota
			s, base := directSession(t, l)
			p := filepath.Join(base, "x")
			os.WriteFile(p, bytes.Repeat([]byte("a"), int(quota)), 0600)
			id := directOpenBody(t, s, "x", os.O_RDONLY)
			if quota > 0 {
				s.read(id, 1)
			}
			os.Truncate(p, size)
			_, code := s.read(id, 1)
			if (code == 0) != (size <= quota) {
				t.Fatal(quota, size, code)
			}
			s.close(id)
		}
	}
	if codeFor(&os.PathError{Op: "seek", Err: syscall.EINVAL}) != invalid {
		t.Fatal("wrapped invalid")
	}
}
func TestWasmHTTPAbortOwnsAllHandles(t *testing.T) {
	t.Parallel()
	var sent atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent.Add(1)
		io.Copy(io.Discard, r.Body)
		w.Write([]byte("response"))
	}))
	defer server.Close()
	for _, mode := range []string{"unclosed", "readerfail", "response"} {
		t.Run(mode, func(t *testing.T) {
			r, m, c, _ := bridgeSetup(t, false, "")
			size := 0
			if mode == "readerfail" {
				size = 4
			}
			before := sent.Load()
			v := entries(bridgeRun(t, r, m, c, map[string]any{"scenario": "http_abort", "url": server.URL, "size": size, "envelope": mode}, DefaultLimits()))
			for _, n := range v {
				if n != int64(-1) {
					t.Fatal(v)
				}
			}
			want := int32(0)
			if mode == "response" {
				want = 1
			}
			if sent.Load()-before != want {
				t.Fatal(sent.Load(), before)
			}
			if mode == "response" && r.Bridge.Effects.Outcome() != "unknown" {
				t.Fatal(r.Bridge.Effects.Outcome())
			}
		})
	}
	s, _ := directSession(t, DefaultLimits())
	v, code := directCall(t, s, "http.open", map[string]any{"method": "POST", "url": server.URL, "headers": map[string]any{}, "content_length": 0})
	if code != 0 {
		t.Fatal(code)
	}
	var id int64
	json.Unmarshal(v["request_handle"], &id)
	directCall(t, s, "http.abort", map[string]any{"request_handle": id})
	if len(s.handles) != 0 {
		t.Fatal(len(s.handles))
	}
	if e := s.cleanup(); e != nil {
		t.Fatal(e)
	}
	if e := s.cleanup(); e != nil {
		t.Fatal(e)
	}
}
func TestWasmCommitAckRequiredForPublication(t *testing.T) {
	t.Parallel()
	r, m, c, _ := bridgeSetup(t, false, "")
	l := DefaultLimits()
	l.Handles = 3
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	count := 0
	publish := func(v contract.ProviderResult) (*contract.PreparedOutput, error) {
		count++
		return contract.ProcessOutput(context.Background(), c, v, r.Store.Scratch())
	}
	// The fixture holds ACK controls until result.commit cannot allocate.
	_, e := r.ExecutePublication(ctx, m, map[string]any{"scenario": "commit_ack", "size": 2}, c, l, publish)
	if count != 0 {
		t.Fatal(e, count)
	}
	errorCode(t, e, "LIMIT_EXCEEDED")
	out, e := r.ExecutePublication(ctx, m, map[string]any{"scenario": "commit_ack", "size": 1}, c, l, publish)
	if e != nil || count != 1 {
		t.Fatal(e, count)
	}
	out.Close()
}
func TestWasmRawCloseLifetime(t *testing.T) {
	t.Parallel()
	s, base := directSession(t, DefaultLimits())
	os.Mkdir(filepath.Join(base, "d"), 0700)
	os.WriteFile(filepath.Join(base, "d", "x"), []byte("x"), 0600)
	os.WriteFile(filepath.Join(base, "x"), []byte("x"), 0600)
	fsys := &wasiFS{rpc: s.dispatch, prefix: base + "/"}
	closedFiles := []es.File{}
	for _, path := range []string{"x", "d", "."} {
		f, e := fsys.OpenFile(path, es.O_RDONLY, 0)
		if e != 0 {
			t.Fatal(e)
		}
		if e = f.Close(); e != 0 {
			t.Fatal(e)
		}
		closedFiles = append(closedFiles, f)
		if _, e = f.Read(make([]byte, 1)); e != es.EBADF {
			t.Fatal(path, e)
		}
		if _, e = f.Write([]byte("x")); e != es.EBADF {
			t.Fatal(e)
		}
		if _, e = f.Seek(0, 0); e != es.EBADF {
			t.Fatal(e)
		}
		if _, e = f.Stat(); e != es.EBADF {
			t.Fatal(e)
		}
		if _, e = f.Readdir(-1); e != es.EBADF {
			t.Fatal(e)
		}
		if e = f.Close(); e != es.EBADF {
			t.Fatal(e)
		}
	}
	os.Rename(filepath.Join(base, "d"), filepath.Join(base, "old"))
	os.Mkdir(filepath.Join(base, "d"), 0700)
	os.WriteFile(filepath.Join(base, "d", "replacement"), nil, 0600)
	for _, f := range closedFiles {
		if _, e := f.Readdir(-1); e != es.EBADF {
			t.Fatal(e)
		}
		if _, e := f.Pread(make([]byte, 1), 0); e != es.EBADF {
			t.Fatal(e)
		}
		if _, e := f.Pwrite([]byte("x"), 0); e != es.EBADF {
			t.Fatal(e)
		}
		if e := f.Truncate(0); e != es.EBADF {
			t.Fatal(e)
		}
		if e := f.Sync(); e != es.EBADF {
			t.Fatal(e)
		}
		if _, e := f.IsDir(); e != es.EBADF {
			t.Fatal(e)
		}
	}
	if len(s.handles) != 0 {
		t.Fatal(len(s.handles))
	}
	r, m, c, _ := bridgeSetup(t, false, "")
	for _, path := range []string{filesystem.WASIPath(base), filesystem.WASIPath(filepath.Join(base, "x")), "."} {
		v := entries(bridgeRun(t, r, m, c, map[string]any{"scenario": "raw_close", "path": path}, DefaultLimits()))
		for _, n := range v {
			if n != int64(8) {
				t.Fatal(v)
			}
		}
	}
}

func TestWasmCommitAckStateAndReadClose(t *testing.T) {
	t.Parallel()
	for _, full := range []bool{false, true} {
		l := DefaultLimits()
		l.Handles = 3
		s, _ := directSession(t, l)
		v, code := directCall(t, s, "result.open", nil)
		if code != 0 {
			t.Fatal(code)
		}
		var marker, body int64
		json.Unmarshal(v["result_handle"], &marker)
		json.Unmarshal(v["body_handle"], &body)
		if n := s.write(body, []byte(`{"data":"ack-owned","files":[]}`)); n < 1 {
			t.Fatal(n)
		}
		if c := s.close(body); c != 0 {
			t.Fatal(c)
		}
		one, c := s.control(map[string]any{})
		if c != 0 {
			t.Fatal(c)
		}
		if full {
			if _, c = s.control(map[string]any{}); c != 0 {
				t.Fatal(c)
			}
		}
		_, code = directCall(t, s, "result.commit", map[string]any{"result_handle": marker})
		if full {
			if code != limit || s.committed || !s.failed || s.value.Data != nil {
				t.Fatal(code, s.committed, s.failed, s.value)
			}
		} else {
			if code != 0 || !s.committed || s.value.Data != "ack-owned" {
				t.Fatal(code, s.committed, s.value)
			}
		}
		s.close(one)
	}
}
