package netcache

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
)

func TestCacheConditionalGetAndOfflineFallback(t *testing.T) {
	var mode atomic.Int32 // 0: v1, 1: v2, 2: server error
	var sawIfNoneMatch atomic.Bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch mode.Load() {
		case 0:
			if r.Header.Get("If-None-Match") == `"v1"` {
				sawIfNoneMatch.Store(true)
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("ETag", `"v1"`)
			_, _ = w.Write([]byte("payload-v1"))
		case 1:
			w.Header().Set("ETag", `"v2"`)
			_, _ = w.Write([]byte("payload-v2"))
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer srv.Close()

	cache := &Cache{Dir: t.TempDir(), Client: srv.Client()}
	ctx := context.Background()
	url := srv.URL + "/artifact.tar.gz"

	// 1. Initial download populates cache.
	p1, fromCache, err := cache.Get(ctx, url)
	if err != nil {
		t.Fatalf("first Get() error = %v", err)
	}
	if fromCache {
		t.Fatal("first Get() reported fromCache = true, want false")
	}
	if got, _ := os.ReadFile(p1); string(got) != "payload-v1" {
		t.Fatalf("first payload = %q, want payload-v1", got)
	}

	// 2. Second request sends If-None-Match and reuses cache on 304.
	p2, fromCache, err := cache.Get(ctx, url)
	if err != nil {
		t.Fatalf("second Get() error = %v", err)
	}
	if !fromCache || !sawIfNoneMatch.Load() {
		t.Fatalf("expected 304 cache hit with If-None-Match (fromCache=%v, sawIfNoneMatch=%v)", fromCache, sawIfNoneMatch.Load())
	}
	if p2 != p1 {
		t.Fatalf("cache hit returned different path %q vs %q", p2, p1)
	}

	// 3. Updated upstream response replaces cached payload.
	mode.Store(1)
	p3, fromCache, err := cache.Get(ctx, url)
	if err != nil {
		t.Fatalf("third Get() error = %v", err)
	}
	if fromCache {
		t.Fatal("updated Get() reported fromCache = true, want false")
	}
	if got, _ := os.ReadFile(p3); string(got) != "payload-v2" {
		t.Fatalf("updated payload = %q, want payload-v2", got)
	}

	// 4. Server failure falls back to existing cached file.
	mode.Store(2)
	p4, fromCache, err := cache.Get(ctx, url)
	if err != nil {
		t.Fatalf("fallback Get() error = %v", err)
	}
	if !fromCache {
		t.Fatal("fallback Get() reported fromCache = false, want true")
	}
	if got, _ := os.ReadFile(p4); string(got) != "payload-v2" {
		t.Fatalf("fallback payload = %q, want payload-v2", got)
	}
}
