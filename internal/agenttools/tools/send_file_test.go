package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xiaobaitu/soloqueue/internal/iface"
)

func mkSendFileTool(t *testing.T, maxSize int64) (*sendFileTool, string) {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "workspace", "team")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := Config{
		MaxFileSize: maxSize,
		WorkDir:     dir,
		PlanDir:     filepath.Join(root, "plan"),
	}
	return newSendFileTool(cfg), dir
}

func TestSendFileCopiesUnpreviewableLocalFileToArtifacts(t *testing.T) {
	root := t.TempDir()
	workDir := filepath.Join(root, "workspace", "team")
	sourceDir := filepath.Join(root, "design_output", "travel")
	if err := os.MkdirAll(sourceDir, 0o755); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(sourceDir, "plan.png")
	if err := os.WriteFile(source, []byte("image data"), 0o644); err != nil {
		t.Fatal(err)
	}
	tool := newSendFileTool(Config{WorkDir: workDir, PlanDir: filepath.Join(root, "plan")})
	args, _ := json.Marshal(sendFileArgs{Path: source})
	out, err := tool.Execute(iface.ContextWithMediaDelivery(context.Background(), true), string(args))
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	var result sendFileResult
	if err := json.Unmarshal([]byte(out), &result); err != nil {
		t.Fatal(err)
	}
	artifactsRoot := filepath.Join(root, "artifacts") + string(filepath.Separator)
	if !strings.HasPrefix(result.Path, artifactsRoot) {
		t.Fatalf("path = %q, want under %q", result.Path, artifactsRoot)
	}
	if result.Status != "success" || result.FileName != "plan.png" || result.FileType != "image" || result.URL != "" {
		t.Fatalf("result shape changed: %#v", result)
	}
	if result.Source != source {
		t.Fatalf("source = %q, want %q", result.Source, source)
	}
	data, err := os.ReadFile(result.Path)
	if err != nil || string(data) != "image data" {
		t.Fatalf("copied data = %q, err=%v", data, err)
	}
}

func TestSendFileCopyIgnoresReadToolSizeLimit(t *testing.T) {
	root := t.TempDir()
	workDir := filepath.Join(root, "workspace", "team")
	sourceDir := filepath.Join(root, "design_output")
	if err := os.MkdirAll(sourceDir, 0o755); err != nil {
		t.Fatal(err)
	}
	content := []byte(strings.Repeat("x", 2048))
	source := filepath.Join(sourceDir, "large.png")
	if err := os.WriteFile(source, content, 0o644); err != nil {
		t.Fatal(err)
	}
	tool := newSendFileTool(Config{MaxFileSize: 16, WorkDir: workDir, PlanDir: filepath.Join(root, "plan")})
	args, _ := json.Marshal(sendFileArgs{Path: source})
	out, err := tool.Execute(iface.ContextWithMediaDelivery(context.Background(), true), string(args))
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	var result sendFileResult
	if err := json.Unmarshal([]byte(out), &result); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(result.Path)
	if err != nil || !bytes.Equal(got, content) {
		t.Fatalf("copied bytes=%d err=%v", len(got), err)
	}
}

func TestSendFileUsesGlobalRootForTeamPlanDirectory(t *testing.T) {
	root := t.TempDir()
	workDir := filepath.Join(root, "workspace", "team")
	sourceDir := filepath.Join(root, "design_output")
	if err := os.MkdirAll(sourceDir, 0o755); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(sourceDir, "plan.png")
	if err := os.WriteFile(source, []byte("image data"), 0o644); err != nil {
		t.Fatal(err)
	}
	tool := newSendFileTool(Config{WorkDir: workDir, PlanDir: filepath.Join(root, "plan", "team")})
	args, _ := json.Marshal(sendFileArgs{Path: source})
	out, err := tool.Execute(iface.ContextWithMediaDelivery(context.Background(), true), string(args))
	if err != nil {
		t.Fatal(err)
	}
	var result sendFileResult
	if err := json.Unmarshal([]byte(out), &result); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(result.Path, filepath.Join(root, "artifacts")+string(filepath.Separator)) {
		t.Fatalf("path = %q, want global artifacts root", result.Path)
	}
}

func TestSendFile_HappyLocalPath(t *testing.T) {
	tool, dir := mkSendFileTool(t, 1024)
	path := filepath.Join(dir, "test_image.png")
	content := []byte("fake image data")
	_ = os.WriteFile(path, content, 0o644)

	// Execute with only path
	args, _ := json.Marshal(sendFileArgs{Path: path})
	ctx := iface.ContextWithIsQBot(context.Background(), true)
	out, err := tool.Execute(ctx, string(args))
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}

	var res sendFileResult
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if res.Status != "success" {
		t.Errorf("status = %q, want 'success'", res.Status)
	}
	if res.FileName != "test_image.png" {
		t.Errorf("file_name = %q, want 'test_image.png'", res.FileName)
	}
	if res.FileType != "image" {
		t.Errorf("file_type = %q, want 'image'", res.FileType)
	}
	if res.Path != path {
		t.Errorf("path = %q, want %q", res.Path, path)
	}
	if res.URL != "" {
		t.Errorf("url should be empty, got %q", res.URL)
	}
}

func TestSendFile_HappyURL(t *testing.T) {
	tool, _ := mkSendFileTool(t, 1024)
	testURL := "https://example.com/assets/report.pdf?token=123"

	// Execute with only url
	args, _ := json.Marshal(sendFileArgs{URL: testURL})
	ctx := iface.ContextWithIsQBot(context.Background(), true)
	out, err := tool.Execute(ctx, string(args))
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}

	var res sendFileResult
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if res.Status != "success" {
		t.Errorf("status = %q, want 'success'", res.Status)
	}
	if res.FileName != "report.pdf" {
		t.Errorf("file_name = %q, want 'report.pdf' (should strip query string)", res.FileName)
	}
	if res.FileType != "file" {
		t.Errorf("file_type = %q, want 'file'", res.FileType)
	}
	if res.URL != testURL {
		t.Errorf("url = %q, want %q", res.URL, testURL)
	}
	if res.Path != "" {
		t.Errorf("path should be empty for URL mode, got %q", res.Path)
	}
}

func TestSendFile_HappyWechatMediaContext(t *testing.T) {
	tool, _ := mkSendFileTool(t, 1024)
	ctx := iface.ContextWithMediaDelivery(context.Background(), true)
	out, err := tool.Execute(ctx, `{"url":"https://example.com/report.csv"}`)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	var res sendFileResult
	if err := json.Unmarshal([]byte(out), &res); err != nil || res.Status != "success" || res.FileType != "file" {
		t.Fatalf("result=%q err=%v", out, err)
	}
}

func TestSendFile_HappyManualType(t *testing.T) {
	tool, dir := mkSendFileTool(t, 1024)
	path := filepath.Join(dir, "data.txt")
	_ = os.WriteFile(path, []byte("some text"), 0o644)

	args, _ := json.Marshal(sendFileArgs{
		Path:     path,
		FileType: "voice",
	})
	ctx := iface.ContextWithIsQBot(context.Background(), true)
	out, err := tool.Execute(ctx, string(args))
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}

	var res sendFileResult
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if res.FileType != "voice" {
		t.Errorf("file_type = %q, want 'voice'", res.FileType)
	}
}

func TestSendFile_ValidationErrors(t *testing.T) {
	tool, _ := mkSendFileTool(t, 1024)

	// Neither path nor URL
	ctx := iface.ContextWithIsQBot(context.Background(), true)
	_, err := tool.Execute(ctx, `{"file_type":"image"}`)
	if err == nil || !strings.Contains(err.Error(), "must provide either 'path' or 'url'") {
		t.Errorf("expected error for missing path/url, got %v", err)
	}

	// Both path and URL
	_, err = tool.Execute(ctx, `{"path":"a.png", "url":"http://a.png"}`)
	if err == nil || !strings.Contains(err.Error(), "cannot provide both 'path' and 'url'") {
		t.Errorf("expected error for both path/url, got %v", err)
	}
}

func TestSendFile_Detection(t *testing.T) {
	tests := []struct {
		name     string
		expected string
	}{
		{"a.png", "image"},
		{"a.jpg", "image"},
		{"a.jpeg", "image"},
		{"a.gif", "image"},
		{"a.mp4", "video"},
		{"a.mp3", "voice"},
		{"a.silk", "voice"},
		{"a.txt", "file"},
		{"a.zip", "file"},
		{"a", "file"},
	}

	for _, tc := range tests {
		actual := detectFileType(tc.name)
		if actual != tc.expected {
			t.Errorf("detectFileType(%q) = %q, want %q", tc.name, actual, tc.expected)
		}
	}
}

func TestSendFile_Metadata(t *testing.T) {
	tool, _ := mkSendFileTool(t, 1024)
	if tool.Name() != "SendFile" {
		t.Errorf("Name = %q", tool.Name())
	}
	if tool.Description() == "" {
		t.Error("Description should not be empty")
	}
	if len(tool.Parameters()) == 0 {
		t.Error("Parameters should not be empty")
	}
}

func TestSendFile_FailsWithoutQBot(t *testing.T) {
	tool, dir := mkSendFileTool(t, 1024)
	path := filepath.Join(dir, "test.png")
	_ = os.WriteFile(path, []byte("fake"), 0o644)

	args, _ := json.Marshal(sendFileArgs{Path: path})
	// With context.Background(), IsQBot is false
	_, err := tool.Execute(context.Background(), string(args))
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !strings.Contains(err.Error(), "only available for QQ Bot channel") {
		t.Errorf("unexpected error: %v", err)
	}
}
