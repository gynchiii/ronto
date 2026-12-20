package update

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func makeTarGz(t *testing.T, name string, content []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	hdr := &tar.Header{
		Name: name,
		Mode: 0o755,
		Size: int64(len(content)),
	}
	if err := tw.WriteHeader(hdr); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestCompareVersions(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"0.5.0", "v0.6.0", -1},
		{"v0.6.0", "0.6.0", 0},
		{"0.10.0", "0.9.9", 1},
		{"0.4.2", "0.4.1", 1},
		{"v0.5.0-dev", "v0.5.0", 0},
	}
	for _, tc := range cases {
		if got := CompareVersions(tc.a, tc.b); got != tc.want {
			t.Errorf("CompareVersions(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestCheckCachedAndApplyWithSHA256Verification(t *testing.T) {
	newBin := []byte("#!/bin/sh\necho ronto-v0.6.0\n")
	archive := makeTarGz(t, "ronto", newBin)
	sum := sha256.Sum256(archive)
	hashHex := hex.EncodeToString(sum[:])

	assetName := AssetName("v0.6.0", "darwin", "arm64")
	var apiHits atomic.Int32
	var badHash atomic.Bool

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/gynchiii/ronto/releases/latest":
			apiHits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v0.6.0",
				"html_url": "https://github.com/gynchiii/ronto/releases/tag/v0.6.0",
				"assets": []map[string]any{
					{"name": assetName, "browser_download_url": srv.URL + "/download/" + assetName},
					{"name": "checksums.txt", "browser_download_url": srv.URL + "/download/checksums.txt"},
				},
			})
		case "/download/checksums.txt":
			h := hashHex
			if badHash.Load() {
				h = strings.Repeat("0", 64)
			}
			_, _ = w.Write([]byte(h + "  " + assetName + "\n"))
		case "/download/" + assetName:
			_, _ = w.Write(archive)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	stateDir := t.TempDir()
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	c := &Client{
		HTTP:     srv.Client(),
		APIBase:  srv.URL,
		Repo:     "gynchiii/ronto",
		StateDir: stateDir,
		GOOS:     "darwin",
		GOARCH:   "arm64",
		Now:      func() time.Time { return now },
	}

	// First CheckCached hits network; second call within 24h uses cache.
	info, err := c.CheckCached(context.Background(), "0.5.0")
	if err != nil || !info.Available || info.Latest != "v0.6.0" {
		t.Fatalf("first CheckCached = (%+v, %v)", info, err)
	}
	info2, err := c.CheckCached(context.Background(), "0.5.0")
	if err != nil || !info2.Available || apiHits.Load() != 1 {
		t.Fatalf("second CheckCached hit network or failed: hits=%d info=%+v err=%v", apiHits.Load(), info2, err)
	}

	// Target binary accessed via symlink (like /opt/homebrew/bin/ronto -> ./ronto).
	binDir := t.TempDir()
	realBin := filepath.Join(binDir, "ronto")
	if err := os.WriteFile(realBin, []byte("old-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	linkBin := filepath.Join(binDir, "ronto-link")
	if err := os.Symlink(realBin, linkBin); err != nil {
		t.Fatal(err)
	}

	// Checksum mismatch must refuse and leave old binary untouched.
	badHash.Store(true)
	if _, err := c.Apply(context.Background(), "0.5.0", linkBin); err == nil || !strings.Contains(err.Error(), "SHA-256 mismatch") {
		t.Fatalf("expected SHA-256 mismatch error, got %v", err)
	}
	if got, _ := os.ReadFile(realBin); string(got) != "old-binary" {
		t.Fatalf("failed update mutated binary: %q", string(got))
	}

	// Valid checksum replaces target atomically via symlink.
	badHash.Store(false)
	applied, err := c.Apply(context.Background(), "0.5.0", linkBin)
	if err != nil || !applied.Available || applied.Latest != "v0.6.0" {
		t.Fatalf("Apply = (%+v, %v)", applied, err)
	}
	if got, _ := os.ReadFile(realBin); !bytes.Equal(got, newBin) {
		t.Fatalf("updated binary = %q, want %q", string(got), string(newBin))
	}

	// Already on v0.6.0 reports Available=false and does nothing.
	same, err := c.Apply(context.Background(), "0.6.0", linkBin)
	if err != nil || same.Available {
		t.Fatalf("Apply on current version = (%+v, %v)", same, err)
	}
}
