// Package onnxruntime provisions pinned ONNX Runtime builds without requiring a system install.
//
// Two versions are in use and they are not interchangeable: the local embedding worker is built
// against API 24 (runtime 1.24.2) while the decision worker's `ort` binding refuses anything below
// 1.29 and is pinned to 1.30.0. Each consumer passes the version it needs; artifacts land under
// <workDir>/runtimes/<namespace>/<version>/<goos-goarch>/ so the two never collide.
package onnxruntime

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Progress reports a coarse state plus byte counters while artifacts are fetched.
type Progress func(state string, downloaded, total int64)

// Config selects the runtime build to provision. Namespace keeps each consumer's cache directory
// (and therefore its on-disk migration path) unchanged: embedding uses "embedding", the local
// decision worker uses "decide".
type Config struct {
	WorkDir      string
	Namespace    string
	Version      string
	GOOS, GOARCH string
	Client       *http.Client
}

type artifact struct {
	name, hash, url string
	// members is the archive prefix holding this platform's native libraries. Only
	// members below it are extracted, so one package never unpacks the other
	// platforms (or the Android and iOS bundles) it ships alongside them.
	members string
	// rename rewrites a member that is published outside its runtime directory, as
	// DirectML's redistributable is.
	rename map[string]string
}

// nugetBase serves the same Microsoft-signed binaries the GitHub release assets
// carried before github.com/microsoft/onnxruntime went offline on 2026-11-17.
// Pinned digests below are the flat-container package hashes.
const nugetBase = "https://api.nuget.org/v3-flatcontainer/"

func packageURL(id, version string) string {
	return nugetBase + id + "/" + version + "/" + id + "." + version + ".nupkg"
}

func packageName(id, version string) string { return id + "." + version + ".nupkg" }

// runtimePackage selects the native libraries of one runtime identifier from a
// pinned NuGet package.
func runtimePackage(id, version, digest, rid string) artifact {
	return artifact{
		name:    packageName(id, version),
		hash:    digest,
		url:     packageURL(id, version),
		members: "runtimes/" + rid + "/native/",
	}
}

// Ensure downloads, verifies and extracts the pinned runtime for cfg, returning the absolute path
// of its shared library.
func Ensure(ctx context.Context, cfg Config, progress Progress) (string, error) {
	if progress == nil {
		progress = func(string, int64, int64) {}
	}
	osname, arch := cfg.GOOS, cfg.GOARCH
	if osname == "" {
		osname = runtime.GOOS
	}
	if arch == "" {
		arch = runtime.GOARCH
	}
	packages, library, err := artifacts(cfg.Version, osname, arch)
	if err != nil {
		return "", err
	}
	namespace := cfg.Namespace
	if namespace == "" {
		namespace = "onnxruntime"
	}
	root := filepath.Join(cfg.WorkDir, "runtimes", namespace, cfg.Version, osname+"-"+arch)
	for _, a := range packages {
		archive := filepath.Join(root, "archives", a.name)
		if err := Download(ctx, cfg.Client, archive, a.name, a.url, a.hash, progress); err != nil {
			return "", err
		}
		progress("preparing", 0, 0)
		if err := extract(ctx, archive, root, a); err != nil {
			return "", fmt.Errorf("extract local runtime: %w", err)
		}
	}
	runtimePath := filepath.Join(root, filepath.FromSlash(library))
	if stat, err := os.Stat(runtimePath); err != nil || stat.IsDir() {
		return "", errors.New("verified runtime archive is missing its native library")
	}
	return runtimePath, nil
}

// ErrUnavailable marks a download that failed because the host could not be reached or answered
// with a temporary error, after every retry. A missing file or a wrong checksum is never marked.
var ErrUnavailable = errors.New("download host unavailable")

// unavailableError keeps the original message while matching ErrUnavailable.
type unavailableError struct{ err error }

func (e *unavailableError) Error() string        { return e.err.Error() }
func (e *unavailableError) Unwrap() error        { return e.err }
func (e *unavailableError) Is(target error) bool { return target == ErrUnavailable }

// retryDelays are the pauses before each further attempt at a temporarily failing download.
var retryDelays = []time.Duration{2 * time.Second, 10 * time.Second, 30 * time.Second}

// retryWindow stops new attempts once a download has been failing for this long, so a stalled
// transfer that already ran for many minutes is reported instead of started over.
const retryWindow = 10 * time.Minute

// Download fetches url into path, verifying sha256Hex. Temporary host failures are retried. An
// already-verified file is reused without touching the network; a corrupt cache entry is only
// replaced once its verified replacement is complete.
func Download(ctx context.Context, client *http.Client, path, name, url, sha256Hex string, progress Progress) error {
	if progress == nil {
		progress = func(string, int64, int64) {}
	}
	if verified(ctx, path, sha256Hex) {
		return ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Minute}
	}
	started := time.Now()
	for attempt := 0; ; attempt++ {
		err := downloadOnce(ctx, client, path, name, url, sha256Hex, progress)
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !errors.Is(err, ErrUnavailable) || attempt >= len(retryDelays) || time.Since(started) > retryWindow {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(retryDelays[attempt]):
		}
	}
}

func temporaryStatus(code int) bool {
	return code == http.StatusRequestTimeout || code == http.StatusTooManyRequests || code >= 500
}

func downloadOnce(ctx context.Context, client *http.Client, path, name, url, sha256Hex string, progress Progress) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	response, err := client.Do(req)
	if err != nil {
		return &unavailableError{fmt.Errorf("download %s failed: %w", name, err)}
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		err := fmt.Errorf("download %s: HTTP %d", name, response.StatusCode)
		if temporaryStatus(response.StatusCode) {
			return &unavailableError{err}
		}
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(path), ".download-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	defer temp.Close()
	h := sha256.New()
	var done int64
	total := response.ContentLength
	if total < 0 {
		total = 0
	}
	progress("downloading", 0, total)
	buffer := make([]byte, 256*1024)
	for {
		n, readErr := response.Body.Read(buffer)
		if n > 0 {
			if _, err := io.MultiWriter(temp, h).Write(buffer[:n]); err != nil {
				return err
			}
			done += int64(n)
			progress("downloading", done, total)
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return &unavailableError{fmt.Errorf("download %s interrupted: %w", name, readErr)}
		}
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	if hex.EncodeToString(h.Sum(nil)) != sha256Hex {
		return fmt.Errorf("download %s checksum mismatch", name)
	}
	if err := temp.Sync(); err != nil {
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	// Remove a corrupted cache entry only after its verified replacement is complete.
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return os.Rename(temp.Name(), path)
}

// CPU, accelerator, and DirectML package digests. Each pins one flat-container
// package so a substituted upload cannot reach the work directory.
const (
	ortCPU124        = "782564d3d68e87269ea1812cc94710ad06fe014faf093f01a6f89d0bd58719d3"
	ortCPU130        = "30df119bd9164eaa187666d93147448fdd4a9a1a3caf83f1505daf7af2d1c5d2"
	ortGPULinux124   = "10b07b97e28c931f1c566c4ec6b21aa1e5e4ada96dbfb05aa7e78971f8d1d7ea"
	ortDirectML124   = "c9b8adb96dfb5578097bea42a7d9b7ff8f300fb3c3a6f3052fe5b702628ab681"
	directMLRedist15 = "4e7cb7ddce8cf837a7a75dc029209b520ca0101470fcdf275c1f49736a3615b9"
)

func artifacts(version, osname, arch string) ([]artifact, string, error) {
	cpu := map[string]string{"1.24.2": ortCPU124, "1.30.0": ortCPU130}
	runtimeCopy := func(id, digest, rid, library string) ([]artifact, string, error) {
		return []artifact{runtimePackage(id, version, digest, rid)}, library, nil
	}
	switch version + "/" + osname + "/" + arch {
	case "1.24.2/darwin/arm64":
		return runtimeCopy("microsoft.ml.onnxruntime", cpu[version], "osx-arm64", "runtimes/osx-arm64/native/libonnxruntime.dylib")
	case "1.24.2/linux/amd64":
		// The x64 Linux embedding worker keeps its accelerator-capable build; the
		// package ships the same CPU library beside the CUDA and TensorRT providers.
		return runtimeCopy("microsoft.ml.onnxruntime.gpu.linux", ortGPULinux124, "linux-x64", "runtimes/linux-x64/native/libonnxruntime.so")
	case "1.24.2/linux/arm64":
		return runtimeCopy("microsoft.ml.onnxruntime", cpu[version], "linux-arm64", "runtimes/linux-arm64/native/libonnxruntime.so")
	case "1.24.2/windows/amd64":
		return []artifact{
			runtimePackage("microsoft.ml.onnxruntime.directml", version, ortDirectML124, "win-x64"),
			{
				name:    packageName("microsoft.ai.directml", "1.15.4"),
				hash:    directMLRedist15,
				url:     packageURL("microsoft.ai.directml", "1.15.4"),
				members: "bin/x64-win/DirectML.dll",
				rename:  map[string]string{"bin/x64-win/DirectML.dll": "runtimes/win-x64/native/DirectML.dll"},
			},
		}, "runtimes/win-x64/native/onnxruntime.dll", nil
	case "1.30.0/darwin/arm64":
		return runtimeCopy("microsoft.ml.onnxruntime", cpu[version], "osx-arm64", "runtimes/osx-arm64/native/libonnxruntime.dylib")
	case "1.30.0/linux/amd64":
		return runtimeCopy("microsoft.ml.onnxruntime", cpu[version], "linux-x64", "runtimes/linux-x64/native/libonnxruntime.so")
	case "1.30.0/linux/arm64":
		return runtimeCopy("microsoft.ml.onnxruntime", cpu[version], "linux-arm64", "runtimes/linux-arm64/native/libonnxruntime.so")
	case "1.30.0/windows/amd64":
		return runtimeCopy("microsoft.ml.onnxruntime", cpu[version], "win-x64", "runtimes/win-x64/native/onnxruntime.dll")
	default:
		return nil, "", fmt.Errorf("ONNX Runtime %s unsupported on %s/%s; supported: 1.24.2 and 1.30.0 on macOS arm64, Linux amd64/arm64, Windows amd64", version, osname, arch)
	}
}

func verified(ctx context.Context, path, want string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	h := sha256.New()
	_, err = io.Copy(h, &contextReader{ctx: ctx, reader: f})
	return err == nil && hex.EncodeToString(h.Sum(nil)) == want
}

type contextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r *contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(p)
}

func safePath(root, name string) (string, error) {
	name = strings.ReplaceAll(name, "\\", "/")
	if strings.HasPrefix(name, "/") || strings.Contains(name, ":") {
		return "", errors.New("unsafe archive path")
	}
	path := filepath.Join(root, filepath.FromSlash(name))
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", errors.New("unsafe archive path")
	}
	return path, nil
}

func writeMember(ctx context.Context, root, name string, reader io.Reader, mode os.FileMode) error {
	path, err := safePath(root, name)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".extract-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	if _, err = io.Copy(file, &contextReader{ctx: ctx, reader: reader}); err != nil {
		return err
	}
	if err = file.Chmod(mode.Perm()); err != nil {
		return err
	}
	if err = file.Close(); err != nil {
		return err
	}
	if err = os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return os.Rename(file.Name(), path)
}

func extract(ctx context.Context, path, root string, a artifact) error {
	archive, err := zip.OpenReader(path)
	if err != nil {
		return err
	}
	defer archive.Close()
	for _, member := range archive.File {
		if _, err := safePath(root, member.Name); err != nil {
			return err
		}
		if member.FileInfo().IsDir() {
			continue
		}
		name := member.Name
		if target, ok := a.rename[name]; ok {
			name = target
		} else if !strings.HasPrefix(name, a.members) || !nativeLibrary(name) {
			continue
		}
		source, err := member.Open()
		if err != nil {
			return err
		}
		err = writeMember(ctx, root, name, source, 0600)
		source.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

// nativeLibrary reports whether name is a shared library this package must keep.
// Providers are dlopened by the runtime itself, so they stay beside it.
func nativeLibrary(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".so", ".dylib", ".dll":
		return true
	}
	return false
}
