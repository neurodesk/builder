package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/neurodesk/builder/pkg/ir"
)

func TestStageRecipeProducesValidJSON(t *testing.T) {
	workDir := t.TempDir()
	t.Chdir(workDir)

	recipeDir := filepath.Join(workDir, "recipes", "demo")
	if err := os.MkdirAll(recipeDir, 0o755); err != nil {
		t.Fatalf("mkdir recipeDir: %v", err)
	}
	recipeYAML := `name: demo
version: "1.2.3"
architectures:
  - x86_64
build:
  kind: neurodocker
  base-image: ubuntu:24.04
  pkg-manager: apt
  directives:
    - run:
        - echo hello
`
	if err := os.WriteFile(filepath.Join(recipeDir, "build.yaml"), []byte(recipeYAML), 0o644); err != nil {
		t.Fatalf("write build.yaml: %v", err)
	}

	cfg := builderConfig{
		RecipeRoots: []string{filepath.Join(workDir, "recipes")},
	}
	res, err := stageRecipe(cfg, "demo", []string{"mydata=" + workDir})
	if err != nil {
		t.Fatalf("stageRecipe failed: %v", err)
	}

	raw, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("marshal stage result: %v", err)
	}
	if string(raw) == "{}" {
		t.Fatalf("stage result marshaled to empty JSON object")
	}

	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal stage result: %v", err)
	}
	for _, key := range []string{"name", "version", "tag", "arch", "build_dir", "dockerfile", "cache_dir"} {
		val, ok := decoded[key].(string)
		if !ok || val == "" {
			t.Fatalf("expected non-empty string field %q in stage JSON %s", key, string(raw))
		}
	}
	if decoded["name"] != "demo" || decoded["version"] != "1.2.3" || decoded["tag"] != "demo:1.2.3" {
		t.Fatalf("unexpected stage metadata: %v", decoded)
	}
	if _, err := os.Stat(res.DockerfilePath); err != nil {
		t.Fatalf("expected staged Dockerfile at %s: %v", res.DockerfilePath, err)
	}
}

func TestLinkOrCopyCacheFileHardLinksWhenPossible(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "cached.tar.gz")
	dst := filepath.Join(dir, "ctx", "cached.tar.gz")
	if err := os.WriteFile(src, []byte("artifact-bytes"), 0o644); err != nil {
		t.Fatalf("write src: %v", err)
	}

	if err := linkOrCopyCacheFile(src, dst, false); err != nil {
		t.Fatalf("linkOrCopyCacheFile(exec=false): %v", err)
	}
	srcInfo, err := os.Stat(src)
	if err != nil {
		t.Fatalf("stat src: %v", err)
	}
	dstInfo, err := os.Stat(dst)
	if err != nil {
		t.Fatalf("stat dst: %v", err)
	}
	if !os.SameFile(srcInfo, dstInfo) {
		t.Fatalf("expected hard link sharing inode on same filesystem")
	}

	// When exec=true on a non-executable source, it should copy rather than mutating source permissions.
	dstExec := filepath.Join(dir, "ctx", "tool.sh")
	if err := linkOrCopyCacheFile(src, dstExec, true); err != nil {
		t.Fatalf("linkOrCopyCacheFile(exec=true): %v", err)
	}
	srcAfter, err := os.Stat(src)
	if err != nil {
		t.Fatalf("stat src after: %v", err)
	}
	if srcAfter.Mode()&0o111 != 0 {
		t.Fatalf("expected source permissions to remain non-executable, got %v", srcAfter.Mode())
	}
	dstExecInfo, err := os.Stat(dstExec)
	if err != nil {
		t.Fatalf("stat dstExec: %v", err)
	}
	if dstExecInfo.Mode()&0o111 == 0 {
		t.Fatalf("expected destination to be executable, got %v", dstExecInfo.Mode())
	}
}

func TestBuildSessionNonBlockingEventPublishing(t *testing.T) {
	_, cancel := context.WithCancel(context.Background())
	defer cancel()
	sess := newBuildSession("test-build", cancel)
	evCh, pumpDone := sess.startEventPump()

	// Attach a slow subscriber that never reads until after all events are produced.
	slowSub, unsubSlow := sess.subscribe()
	defer unsubSlow()

	// Send far more than the old 32-event buffer without blocking.
	sendDone := make(chan struct{})
	go func() {
		defer close(sendDone)
		for i := 0; i < 500; i++ {
			evCh <- ir.Event{Type: ir.EventTypeStatus}
		}
		evCh <- ir.Event{Type: ir.EventTypeResult}
		close(evCh)
	}()

	select {
	case <-sendDone:
	case <-time.After(3 * time.Second):
		t.Fatal("publishing events to buildSession blocked with slow/absent subscribers")
	}

	select {
	case <-pumpDone:
	case <-time.After(3 * time.Second):
		t.Fatal("buildSession event pump did not terminate after evCh closed")
	}

	// Slow subscriber channel must be drained and closed cleanly.
	drained := 0
	for range slowSub {
		drained++
	}
	if drained == 0 {
		t.Fatalf("expected slow subscriber to receive buffered events before close")
	}
}

func TestWebAPIHostAndOriginValidation(t *testing.T) {
	root := t.TempDir()
	srv := newAPIServer(builderConfig{RecipeRoots: []string{root}})
	handler := srv.routes()

	cases := []struct {
		name       string
		host       string
		origin     string
		path       string
		wantStatus int
	}{
		{name: "ipv4 loopback no origin", host: "127.0.0.1:8080", path: "/api/v1/files", wantStatus: http.StatusOK},
		{name: "localhost matching origin", host: "localhost:8080", origin: "http://localhost:8080", path: "/api/v1/files", wantStatus: http.StatusOK},
		{name: "ipv6 loopback matching origin", host: "[::1]:8080", origin: "http://[::1]:8080", path: "/", wantStatus: http.StatusOK},
		{name: "non-loopback host rejected", host: "evil.example.com:8080", path: "/api/v1/files", wantStatus: http.StatusForbidden},
		{name: "spoofed localhost suffix host rejected", host: "localhost.evil.com:8080", path: "/api/v1/files", wantStatus: http.StatusForbidden},
		{name: "cross-origin evil origin rejected", host: "127.0.0.1:8080", origin: "https://evil.example.com", path: "/api/v1/files", wantStatus: http.StatusForbidden},
		{name: "null origin rejected", host: "127.0.0.1:8080", origin: "null", path: "/api/v1/files", wantStatus: http.StatusForbidden},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "http://"+tc.host+tc.path, nil)
			req.Host = tc.host
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d (body=%q)", rec.Code, tc.wantStatus, rec.Body.String())
			}
		})
	}
}

func TestWebAPIMaxBodySizeAndLocalWrite(t *testing.T) {
	root := t.TempDir()
	srv := newAPIServer(builderConfig{RecipeRoots: []string{root}})
	handler := srv.routes()

	// Oversized POST /api/v1/builds (> 1 MiB) must return 413.
	oversizedBuild := `{"filePath":"x","method":"llb","builderName":"` + strings.Repeat("a", int(maxBuildReqBodyBytes)+128) + `"}`
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/v1/builds", strings.NewReader(oversizedBuild))
	req.Host = "127.0.0.1:8080"
	req.Header.Set("Origin", "http://127.0.0.1:8080")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized POST /api/v1/builds status = %d, want %d", rec.Code, http.StatusRequestEntityTooLarge)
	}

	// Normal local PUT /api/v1/files/... must succeed.
	payload, _ := json.Marshal(map[string]string{"content": "name: test\n"})
	putReq := httptest.NewRequest(http.MethodPut, "http://127.0.0.1:8080/api/v1/files/demo/build.yaml", bytes.NewReader(payload))
	putReq.Host = "127.0.0.1:8080"
	putReq.Header.Set("Origin", "http://127.0.0.1:8080")
	putRec := httptest.NewRecorder()
	handler.ServeHTTP(putRec, putReq)
	if putRec.Code != http.StatusOK {
		t.Fatalf("local PUT /api/v1/files status = %d, want %d (body=%q)", putRec.Code, http.StatusOK, putRec.Body.String())
	}

	// Oversized PUT /api/v1/files/... (> 10 MiB) must return 413.
	oversizedFile := `{"content":"` + strings.Repeat("b", int(maxFileWriteBodyBytes)+128) + `"}`
	bigPutReq := httptest.NewRequest(http.MethodPut, "http://127.0.0.1:8080/api/v1/files/demo/build.yaml", strings.NewReader(oversizedFile))
	bigPutReq.Host = "127.0.0.1:8080"
	bigPutReq.Header.Set("Origin", "http://127.0.0.1:8080")
	bigPutRec := httptest.NewRecorder()
	handler.ServeHTTP(bigPutRec, bigPutReq)
	if bigPutRec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized PUT /api/v1/files status = %d, want %d", bigPutRec.Code, http.StatusRequestEntityTooLarge)
	}
}
