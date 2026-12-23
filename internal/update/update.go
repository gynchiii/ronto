// Package update checks GitHub Releases for newer Ronto versions and installs
// prebuilt static binaries after verifying their SHA-256 checksums.
package update

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultRepo      = "gynchiii/ronto"
	DefaultAPIBase   = "https://api.github.com"
	cacheTTL         = 24 * time.Hour
	checkTimeout     = 8 * time.Second
	downloadTimeout  = 2 * time.Minute
	maxChecksumsSize = 64 << 10
	maxArchiveBytes  = 64 << 20
	maxBinaryBytes   = 64 << 20
)

// Client queries GitHub Releases and performs atomic self-updates.
type Client struct {
	HTTP     *http.Client
	APIBase  string
	Repo     string
	StateDir string
	GOOS     string
	GOARCH   string
	Now      func() time.Time
}

// Info describes the latest published release compared against the running version.
type Info struct {
	Current      string `json:"current"`
	Latest       string `json:"latest"`
	Available    bool   `json:"available"`
	ReleaseURL   string `json:"release_url,omitempty"`
	AssetName    string `json:"asset_name,omitempty"`
	AssetURL     string `json:"asset_url,omitempty"`
	ChecksumsURL string `json:"checksums_url,omitempty"`
}

type cachedCheck struct {
	CheckedAt    time.Time `json:"checked_at"`
	Latest       string    `json:"latest"`
	ReleaseURL   string    `json:"release_url,omitempty"`
	AssetName    string    `json:"asset_name,omitempty"`
	AssetURL     string    `json:"asset_url,omitempty"`
	ChecksumsURL string    `json:"checksums_url,omitempty"`
}

// NewClient returns a Client targeting gynchiii/ronto using stateDir for its
// 24-hour check cache.
func NewClient(stateDir string) *Client {
	return &Client{
		HTTP:     &http.Client{},
		APIBase:  DefaultAPIBase,
		Repo:     DefaultRepo,
		StateDir: stateDir,
		GOOS:     runtime.GOOS,
		GOARCH:   runtime.GOARCH,
		Now:      time.Now,
	}
}

func (c *Client) apiBase() string {
	if strings.TrimSpace(c.APIBase) != "" {
		return strings.TrimRight(c.APIBase, "/")
	}
	return DefaultAPIBase
}

func (c *Client) repo() string {
	if strings.TrimSpace(c.Repo) != "" {
		return c.Repo
	}
	return DefaultRepo
}

func (c *Client) goos() string {
	if c.GOOS != "" {
		return c.GOOS
	}
	return runtime.GOOS
}

func (c *Client) goarch() string {
	if c.GOARCH != "" {
		return c.GOARCH
	}
	return runtime.GOARCH
}

func (c *Client) httpClient() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return http.DefaultClient
}

func (c *Client) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// AssetName returns the expected archive filename for a given version and platform.
func AssetName(version, goos, goarch string) string {
	v := strings.TrimPrefix(strings.TrimSpace(version), "v")
	if goos == "windows" {
		return fmt.Sprintf("ronto_%s_%s_%s.zip", v, goos, goarch)
	}
	return fmt.Sprintf("ronto_%s_%s_%s.tar.gz", v, goos, goarch)
}

// CompareVersions compares two semantic versions ("0.5.0" or "v0.6.0").
// It returns -1 if a < b, 0 if equal, and +1 if a > b.
func CompareVersions(a, b string) int {
	pa, oka := parseSemver(a)
	pb, okb := parseSemver(b)
	if !oka || !okb {
		return strings.Compare(strings.TrimPrefix(a, "v"), strings.TrimPrefix(b, "v"))
	}
	for i := 0; i < 3; i++ {
		if pa[i] < pb[i] {
			return -1
		}
		if pa[i] > pb[i] {
			return 1
		}
	}
	return 0
}

func parseSemver(s string) ([3]int, bool) {
	var out [3]int
	s = strings.TrimPrefix(strings.TrimSpace(s), "v")
	if i := strings.IndexAny(s, "-+"); i >= 0 {
		s = s[:i]
	}
	parts := strings.Split(s, ".")
	if len(parts) < 2 || len(parts) > 3 {
		return out, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return out, false
		}
		out[i] = n
	}
	return out, true
}

// CheckCached returns a cached update check when fresh (under 24 hours old),
// otherwise queries GitHub Releases once and persists the result.
func (c *Client) CheckCached(ctx context.Context, currentVersion string) (Info, error) {
	if cached, ok := c.readCache(); ok && c.now().Sub(cached.CheckedAt) < cacheTTL && cached.Latest != "" {
		return Info{
			Current:      normalizeVersion(currentVersion),
			Latest:       cached.Latest,
			Available:    CompareVersions(currentVersion, cached.Latest) < 0,
			ReleaseURL:   cached.ReleaseURL,
			AssetName:    cached.AssetName,
			AssetURL:     cached.AssetURL,
			ChecksumsURL: cached.ChecksumsURL,
		}, nil
	}
	return c.Check(ctx, currentVersion)
}

// Check queries GitHub's latest release endpoint directly and updates the cache.
func (c *Client) Check(ctx context.Context, currentVersion string) (Info, error) {
	cctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()

	endpoint := fmt.Sprintf("%s/repos/%s/releases/latest", c.apiBase(), c.repo())
	req, err := http.NewRequestWithContext(cctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return Info{}, fmt.Errorf("build release check request: %w", err)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "ronto/"+normalizeVersion(currentVersion))

	resp, err := c.httpClient().Do(req)
	if err != nil {
		return Info{}, fmt.Errorf("check latest release: %w", err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 512<<10))
	if err != nil {
		return Info{}, fmt.Errorf("read release metadata: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return Info{}, fmt.Errorf("GitHub releases returned %s", resp.Status)
	}

	var rel struct {
		TagName string `json:"tag_name"`
		HTMLURL string `json:"html_url"`
		Assets  []struct {
			Name               string `json:"name"`
			BrowserDownloadURL string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.Unmarshal(raw, &rel); err != nil {
		return Info{}, fmt.Errorf("decode release metadata: %w", err)
	}
	latest := strings.TrimSpace(rel.TagName)
	if latest == "" {
		return Info{}, errors.New("GitHub release metadata had no tag_name")
	}

	wantAsset := AssetName(latest, c.goos(), c.goarch())
	info := Info{
		Current:    normalizeVersion(currentVersion),
		Latest:     latest,
		Available:  CompareVersions(currentVersion, latest) < 0,
		ReleaseURL: strings.TrimSpace(rel.HTMLURL),
		AssetName:  wantAsset,
	}
	for _, a := range rel.Assets {
		switch a.Name {
		case wantAsset:
			info.AssetURL = a.BrowserDownloadURL
		case "checksums.txt":
			info.ChecksumsURL = a.BrowserDownloadURL
		}
	}
	c.writeCache(cachedCheck{
		CheckedAt:    c.now().UTC(),
		Latest:       info.Latest,
		ReleaseURL:   info.ReleaseURL,
		AssetName:    info.AssetName,
		AssetURL:     info.AssetURL,
		ChecksumsURL: info.ChecksumsURL,
	})
	return info, nil
}

// Apply downloads the latest release archive, verifies its SHA-256 checksum
// against checksums.txt, extracts the ronto binary, and atomically replaces
// targetPath (resolving symlinks first).
func (c *Client) Apply(ctx context.Context, currentVersion, targetPath string) (Info, error) {
	info, err := c.Check(ctx, currentVersion)
	if err != nil {
		return Info{}, err
	}
	if !info.Available {
		return info, nil
	}
	if info.AssetURL == "" {
		return info, fmt.Errorf("Release %s has no prebuilt archive %s: update from source with `git pull && make build`", info.Latest, info.AssetName)
	}
	if info.ChecksumsURL == "" {
		return info, fmt.Errorf("Release %s is missing checksums.txt: refusing unverified update", info.Latest)
	}

	realTarget, err := filepath.EvalSymlinks(targetPath)
	if err != nil {
		return info, fmt.Errorf("Resolve binary path %s: %w", targetPath, err)
	}

	dctx, cancel := context.WithTimeout(ctx, downloadTimeout)
	defer cancel()

	sumsRaw, err := c.download(dctx, info.ChecksumsURL, maxChecksumsSize, currentVersion)
	if err != nil {
		return info, fmt.Errorf("Download checksums.txt: %w", err)
	}
	wantHash, ok := parseChecksum(string(sumsRaw), info.AssetName)
	if !ok {
		return info, fmt.Errorf("checksums.txt has no SHA-256 entry for %s", info.AssetName)
	}

	archive, err := c.download(dctx, info.AssetURL, maxArchiveBytes, currentVersion)
	if err != nil {
		return info, fmt.Errorf("Download %s: %w", info.AssetName, err)
	}
	gotSum := sha256.Sum256(archive)
	gotHash := hex.EncodeToString(gotSum[:])
	if subtle.ConstantTimeCompare([]byte(gotHash), []byte(wantHash)) != 1 {
		return info, fmt.Errorf("SHA-256 mismatch for %s: got %s, want %s", info.AssetName, gotHash, wantHash)
	}

	var binBytes []byte
	if strings.HasSuffix(info.AssetName, ".zip") {
		binBytes, err = extractBinaryFromZip(archive, "ronto.exe")
	} else {
		binBytes, err = extractBinaryFromTarGz(archive, "ronto")
	}
	if err != nil {
		return info, fmt.Errorf("Extract %s: %w", info.AssetName, err)
	}

	if err := replaceBinaryAtomic(realTarget, binBytes); err != nil {
		return info, err
	}
	return info, nil
}

func (c *Client) download(ctx context.Context, rawURL string, maxBytes int64, ver string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "ronto/"+normalizeVersion(ver))
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %s", resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("download exceeded %d byte limit", maxBytes)
	}
	return data, nil
}

func parseChecksum(sums, assetName string) (string, bool) {
	for _, line := range strings.Split(sums, "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) < 2 {
			continue
		}
		name := strings.TrimPrefix(fields[1], "*")
		if name == assetName && len(fields[0]) == 64 {
			return strings.ToLower(fields[0]), true
		}
	}
	return "", false
}

func extractBinaryFromZip(archive []byte, wantName string) ([]byte, error) {
	zr, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		return nil, err
	}
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		if filepath.Base(f.Name) != wantName {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		data, err := io.ReadAll(io.LimitReader(rc, maxBinaryBytes+1))
		_ = rc.Close()
		if err != nil {
			return nil, err
		}
		if int64(len(data)) > maxBinaryBytes {
			return nil, fmt.Errorf("%s exceeds %d byte limit", wantName, maxBinaryBytes)
		}
		if len(data) == 0 {
			return nil, fmt.Errorf("%s in archive is empty", wantName)
		}
		return data, nil
	}
	return nil, fmt.Errorf("archive does not contain %s", wantName)
}

func extractBinaryFromTarGz(archive []byte, wantName string) ([]byte, error) {
	gz, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return nil, err
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		if filepath.Base(hdr.Name) == wantName {
			data, err := io.ReadAll(io.LimitReader(tr, maxBinaryBytes+1))
			if err != nil {
				return nil, err
			}
			if int64(len(data)) > maxBinaryBytes {
				return nil, fmt.Errorf("binary %s exceeds size limit", wantName)
			}
			return data, nil
		}
	}
	return nil, fmt.Errorf("archive does not contain %q", wantName)
}

func replaceBinaryAtomic(targetPath string, data []byte) error {
	dir := filepath.Dir(targetPath)
	tmp, err := os.CreateTemp(dir, ".ronto-update-*")
	if err != nil {
		return fmt.Errorf("Create temp binary in %s: %w", dir, err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("Write temp binary: %w", err)
	}
	if err := tmp.Chmod(0o755); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("Set permissions on temp binary: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("Close temp binary: %w", err)
	}
	if err := os.Rename(tmpPath, targetPath); err != nil {
		return fmt.Errorf("Replace %s: %w", targetPath, err)
	}
	cleanup = false
	return nil
}

func normalizeVersion(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return "v0.0.0"
	}
	if !strings.HasPrefix(v, "v") {
		return "v" + v
	}
	return v
}

func (c *Client) cachePath() string {
	if c.StateDir == "" {
		return ""
	}
	return filepath.Join(c.StateDir, "update-check.json")
}

func (c *Client) readCache() (cachedCheck, bool) {
	p := c.cachePath()
	if p == "" {
		return cachedCheck{}, false
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return cachedCheck{}, false
	}
	var out cachedCheck
	if json.Unmarshal(raw, &out) != nil {
		return cachedCheck{}, false
	}
	return out, true
}

func (c *Client) writeCache(v cachedCheck) {
	p := c.cachePath()
	if p == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return
	}
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return
	}
	tmp := p + ".tmp"
	if os.WriteFile(tmp, raw, 0o600) == nil {
		_ = os.Rename(tmp, p)
	}
}
