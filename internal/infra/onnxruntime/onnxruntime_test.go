package onnxruntime

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestDownloadHashOfflineAndCancellation(t *testing.T) {
	content := "verified artifact"
	sum := sha256.Sum256([]byte(content))
	hash := hex.EncodeToString(sum[:])
	calls := 0
	client := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(content)), ContentLength: int64(len(content))}, nil
	})}
	path := filepath.Join(t.TempDir(), "model")
	url := "https://test.invalid/model"
	progress := func(string, int64, int64) {}
	if err := Download(context.Background(), client, path, "model", url, hash, progress); err != nil {
		t.Fatal(err)
	}
	client.Transport = roundTrip(func(*http.Request) (*http.Response, error) {
		t.Error("verified offline cache requested network")
		return nil, errors.New("offline")
	})
	if err := Download(context.Background(), client, path, "model", url, hash, progress); err != nil || calls != 1 {
		t.Fatal(err, calls)
	}
	if err := os.WriteFile(path, []byte("corrupted"), 0600); err != nil {
		t.Fatal(err)
	}
	client.Transport = roundTrip(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("wrong"))}, nil
	})
	if err := Download(context.Background(), client, path, "model", url, hash, progress); err == nil {
		t.Fatal("bad hash accepted")
	}
	data, _ := os.ReadFile(path)
	if string(data) != "corrupted" {
		t.Fatal("unverified artifact replaced existing cache")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := Download(ctx, client, path, "model", url, hash, progress); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	parts, _ := filepath.Glob(filepath.Join(filepath.Dir(path), ".download-*"))
	if len(parts) != 0 {
		t.Fatal("partial downloads left behind")
	}
}

func TestDownloadRetriesTemporaryFailures(t *testing.T) {
	saved := retryDelays
	retryDelays = []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond}
	t.Cleanup(func() { retryDelays = saved })

	const content = "verified artifact"
	sum := sha256.Sum256([]byte(content))
	hash := hex.EncodeToString(sum[:])
	reply := func(status int, body io.Reader) (*http.Response, error) {
		return &http.Response{StatusCode: status, Body: io.NopCloser(body)}, nil
	}
	ok := func() (*http.Response, error) { return reply(200, strings.NewReader(content)) }
	status := func(code int) func() (*http.Response, error) {
		return func() (*http.Response, error) { return reply(code, strings.NewReader("")) }
	}
	offline := func() (*http.Response, error) { return nil, errors.New("connection reset") }
	cut := func() (*http.Response, error) {
		return reply(200, io.MultiReader(strings.NewReader("verif"), iotest.ErrReader(io.ErrUnexpectedEOF)))
	}
	wrong := func() (*http.Response, error) { return reply(200, strings.NewReader("wrong")) }

	for _, test := range []struct {
		name        string
		replies     []func() (*http.Response, error) // the last one repeats
		calls       int
		fails       bool
		unavailable bool
	}{
		{"recovers", []func() (*http.Response, error){status(504), offline, cut, ok}, 4, false, false},
		{"stays down", []func() (*http.Response, error){status(504)}, 4, true, true},
		{"missing file", []func() (*http.Response, error){status(404)}, 1, true, false},
		{"wrong content", []func() (*http.Response, error){wrong}, 1, true, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			calls := 0
			client := &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) {
				next := test.replies[min(calls, len(test.replies)-1)]
				calls++
				return next()
			})}
			path := filepath.Join(t.TempDir(), "model")
			err := Download(context.Background(), client, path, "model", "https://test.invalid/model", hash, nil)
			if (err != nil) != test.fails || errors.Is(err, ErrUnavailable) != test.unavailable || calls != test.calls {
				t.Fatalf("err=%v unavailable=%v calls=%d", err, errors.Is(err, ErrUnavailable), calls)
			}
			if !test.fails {
				if got, err := os.ReadFile(path); err != nil || string(got) != content {
					t.Fatalf("content %q: %v", got, err)
				}
			}
		})
	}
}

func TestDownloadCancelledWhileWaitingToRetry(t *testing.T) {
	saved := retryDelays
	retryDelays = []time.Duration{time.Hour}
	t.Cleanup(func() { retryDelays = saved })
	ctx, cancel := context.WithCancel(context.Background())
	client := &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) {
		time.AfterFunc(20*time.Millisecond, cancel)
		return &http.Response{StatusCode: 504, Body: io.NopCloser(strings.NewReader(""))}, nil
	})}
	if err := Download(ctx, client, filepath.Join(t.TempDir(), "model"), "model", "https://test.invalid/model", "", nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

// writePackage builds a .nupkg-shaped zip so extraction rules can be tested
// without the network.
func writePackage(t *testing.T, root string, members map[string]string) string {
	t.Helper()
	path := filepath.Join(root, "package.nupkg")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	archive := zip.NewWriter(file)
	for name, content := range members {
		writer, err := archive.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := writer.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestExtractRejectsTraversal(t *testing.T) {
	for _, name := range []string{"../escape", "/tmp/escape", "dir/../../escape", "C:\\escape"} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			archive := writePackage(t, root, map[string]string{name: "bad"})
			if err := extract(context.Background(), archive, filepath.Join(root, "output"), artifact{members: "runtimes/win-x64/native/"}); err == nil {
				t.Fatal("accepted traversal")
			}
		})
	}
}

// A package carries every platform, but provisioning must only unpack the one
// this machine uses: the rest costs hundreds of megabytes of the work directory.
func TestExtractKeepsOnlySelectedRuntime(t *testing.T) {
	root := t.TempDir()
	archive := writePackage(t, root, map[string]string{
		"runtimes/osx-arm64/native/libonnxruntime.dylib":        "native runtime",
		"runtimes/osx-arm64/native/libonnxruntime.dylib.dSYM/x": "debug symbols",
		"runtimes/linux-x64/native/libonnxruntime.so":           "other platform",
		"runtimes/android/native/onnxruntime.aar":               "other platform",
		"runtimes/win-x64/native/onnxruntime.lib":               "linker import library",
	})
	target := filepath.Join(root, "output")
	if err := extract(context.Background(), archive, target, artifact{members: "runtimes/osx-arm64/native/"}); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(target, "runtimes/osx-arm64/native/libonnxruntime.dylib"))
	if err != nil || string(got) != "native runtime" {
		t.Fatalf("selected runtime not extracted: %v %q", err, got)
	}
	for _, name := range []string{
		"runtimes/linux-x64/native/libonnxruntime.so",
		"runtimes/android/native/onnxruntime.aar",
		"runtimes/win-x64/native/onnxruntime.lib",
		"runtimes/osx-arm64/native/libonnxruntime.dylib.dSYM/x",
	} {
		if _, err := os.Stat(filepath.Join(target, filepath.FromSlash(name))); !os.IsNotExist(err) {
			t.Errorf("%s must not be extracted, err=%v", name, err)
		}
	}
}

// DirectML's redistributable is published outside its runtime directory, so the
// artifact names the one member it keeps and where it must land.
func TestExtractRenamesDirectMLRedistributable(t *testing.T) {
	root := t.TempDir()
	archive := writePackage(t, root, map[string]string{
		"bin/x64-win/DirectML.dll":          "redistributable",
		"bin/x64-win/DirectML.pdb":          "symbols",
		"runtimes/win-x64/native/other.dll": "unrelated",
	})
	target := filepath.Join(root, "output")
	a := artifact{
		members: "bin/x64-win/DirectML.dll",
		rename:  map[string]string{"bin/x64-win/DirectML.dll": "runtimes/win-x64/native/DirectML.dll"},
	}
	if err := extract(context.Background(), archive, target, a); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(target, "runtimes/win-x64/native/DirectML.dll")); err != nil || string(got) != "redistributable" {
		t.Fatalf("redistributable not moved beside the runtime: %v %q", err, got)
	}
	if entries, err := os.ReadDir(filepath.Join(target, "bin/x64-win")); err == nil {
		for _, entry := range entries {
			if entry.Name() != "DirectML.dll" {
				t.Errorf("unexpected extracted member %s", entry.Name())
			}
		}
	}
}

func TestSupportedRuntimePolicy(t *testing.T) {
	embedding := []struct{ os, arch, pkg, library string }{
		{"darwin", "arm64", "microsoft.ml.onnxruntime.1.24.2.nupkg", "runtimes/osx-arm64/native/libonnxruntime.dylib"},
		{"linux", "amd64", "microsoft.ml.onnxruntime.gpu.linux.1.24.2.nupkg", "runtimes/linux-x64/native/libonnxruntime.so"},
		{"linux", "arm64", "microsoft.ml.onnxruntime.1.24.2.nupkg", "runtimes/linux-arm64/native/libonnxruntime.so"},
		{"windows", "amd64", "microsoft.ml.onnxruntime.directml.1.24.2.nupkg", "runtimes/win-x64/native/onnxruntime.dll"},
	}
	decide := []struct{ os, arch, pkg, library string }{
		{"darwin", "arm64", "microsoft.ml.onnxruntime.1.30.0.nupkg", "runtimes/osx-arm64/native/libonnxruntime.dylib"},
		{"linux", "amd64", "microsoft.ml.onnxruntime.1.30.0.nupkg", "runtimes/linux-x64/native/libonnxruntime.so"},
		{"linux", "arm64", "microsoft.ml.onnxruntime.1.30.0.nupkg", "runtimes/linux-arm64/native/libonnxruntime.so"},
		{"windows", "amd64", "microsoft.ml.onnxruntime.1.30.0.nupkg", "runtimes/win-x64/native/onnxruntime.dll"},
	}
	for _, test := range append(append([]struct{ os, arch, pkg, library string }{}, embedding...), decide...) {
		version := "1.24.2"
		if strings.Contains(test.pkg, "1.30.0") {
			version = "1.30.0"
		}
		packages, library, err := artifacts(version, test.os, test.arch)
		if err != nil || len(packages) == 0 {
			t.Fatal(test, packages, library, err)
		}
		if packages[0].name != test.pkg || library != test.library {
			t.Errorf("%s/%s: package %q library %q, want %q %q", test.os, test.arch, packages[0].name, library, test.pkg, test.library)
		}
		for _, pkg := range packages {
			if !strings.HasPrefix(pkg.url, "https://api.nuget.org/v3-flatcontainer/") || len(pkg.hash) != 64 || pkg.members == "" {
				t.Errorf("%s: unpinned package %+v", test.pkg, pkg)
			}
		}
	}
	for _, test := range []struct{ version, os, arch string }{{"1.24.2", "darwin", "amd64"}, {"1.30.0", "darwin", "amd64"}, {"1.30.1", "linux", "amd64"}} {
		if _, _, err := artifacts(test.version, test.os, test.arch); err == nil {
			t.Fatal("unsupported runtime accepted", test)
		}
	}
}
