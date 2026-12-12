package selfupdate

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	DefaultReleasesAPIURL = "https://api.github.com/repos/telagod/safeguard/releases/latest"
	smokeEnv              = "SAFEGUARD_SELFUPDATE_SMOKE"
	markerFilename        = ".update_marker.json"
	maxBootAttempts       = 3
	maxBinarySize         = 512 << 20
)

type ReleaseAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
	Size               int64  `json:"size"`
}

type ReleaseInfo struct {
	TagName     string         `json:"tag_name"`
	HTMLURL     string         `json:"html_url"`
	Body        string         `json:"body"`
	PublishedAt string         `json:"published_at"`
	Assets      []ReleaseAsset `json:"assets"`
}

type Status struct {
	CurrentVersion       string     `json:"current_version"`
	LatestVersion        string     `json:"latest_version,omitempty"`
	UpdateAvailable      bool       `json:"update_available"`
	ContainerManaged     bool       `json:"container_managed"`
	DockerUpgradeCommand string     `json:"docker_upgrade_command,omitempty"`
	RollbackAvailable    bool       `json:"rollback_available"`
	CheckedAt            *time.Time `json:"checked_at,omitempty"`
	ReleaseURL           string     `json:"release_url,omitempty"`
	ReleaseNotes         string     `json:"release_notes,omitempty"`
	PendingRestart       bool       `json:"pending_restart,omitempty"`
	LastError            string     `json:"last_error,omitempty"`
}

type bootMarker struct {
	From     string `json:"from"`
	To       string `json:"to"`
	Attempts int    `json:"attempts"`
	StagedAt int64  `json:"staged_at"`
}

type Updater struct {
	ExePath    string
	DataDir    string
	APIBaseURL string
	Detector   ContainerDetector

	mu         sync.Mutex
	lastCheck  *time.Time
	lastRel    *ReleaseInfo
	lastErr    string
	pendingRes bool
}

func NewUpdater(dataDir string) *Updater {
	exe, _ := os.Executable()
	if resolved, err := filepath.EvalSymlinks(exe); err == nil && resolved != "" {
		exe = resolved
	}
	if strings.TrimSpace(dataDir) == "" && exe != "" {
		dataDir = filepath.Dir(exe)
	}
	apiURL := strings.TrimSpace(os.Getenv("SAFEGUARD_UPDATE_API_URL"))
	if apiURL == "" {
		apiURL = DefaultReleasesAPIURL
	}
	return &Updater{
		ExePath:    exe,
		DataDir:    dataDir,
		APIBaseURL: apiURL,
		Detector:   defaultDetector,
	}
}

func (u *Updater) IsContainerManaged() bool {
	return u.Detector.IsContainerRuntime()
}

func (u *Updater) oldPath() string {
	if u.ExePath == "" {
		return ""
	}
	return u.ExePath + ".old"
}

func (u *Updater) markerPath() string {
	if u.DataDir == "" {
		return ""
	}
	return filepath.Join(u.DataDir, markerFilename)
}

func (u *Updater) hasRollbackBackup() bool {
	p := u.oldPath()
	if p == "" {
		return false
	}
	fi, err := os.Stat(p)
	return err == nil && fi.Mode().IsRegular()
}

func (u *Updater) StatusSnapshot(currentVersion string) Status {
	u.mu.Lock()
	defer u.mu.Unlock()
	st := Status{
		CurrentVersion:    currentVersion,
		ContainerManaged:  u.IsContainerManaged(),
		RollbackAvailable: u.hasRollbackBackup(),
		CheckedAt:         u.lastCheck,
		PendingRestart:    u.pendingRes,
		LastError:         u.lastErr,
	}
	if st.ContainerManaged {
		st.DockerUpgradeCommand = DockerUpgradeCommand
	}
	if u.lastRel != nil {
		st.LatestVersion = u.lastRel.TagName
		st.ReleaseURL = u.lastRel.HTMLURL
		st.ReleaseNotes = u.lastRel.Body
		st.UpdateAvailable = VersionLess(currentVersion, u.lastRel.TagName)
	}
	return st
}

// CheckLatest fetches the latest GitHub release metadata.
func (u *Updater) CheckLatest(ctx context.Context, client *http.Client, currentVersion, githubToken string) (*Status, *ReleaseInfo, error) {
	if client == nil {
		client = &http.Client{Timeout: 20 * time.Second}
	}
	apiURL := strings.TrimSpace(u.APIBaseURL)
	if envURL := strings.TrimSpace(os.Getenv("SAFEGUARD_UPDATE_API_URL")); envURL != "" && u.APIBaseURL == DefaultReleasesAPIURL {
		apiURL = envURL
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("User-Agent", "safeguard-updater")
	req.Header.Set("Accept", "application/vnd.github+json")
	if tok := strings.TrimSpace(githubToken); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := client.Do(req)
	if err != nil {
		u.mu.Lock()
		u.lastErr = err.Error()
		u.mu.Unlock()
		return nil, nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		err = fmt.Errorf("release check HTTP %d", resp.StatusCode)
		u.mu.Lock()
		u.lastErr = err.Error()
		u.mu.Unlock()
		return nil, nil, err
	}
	var rel ReleaseInfo
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&rel); err != nil {
		return nil, nil, err
	}
	now := time.Now().UTC()
	u.mu.Lock()
	u.lastCheck = &now
	u.lastRel = &rel
	u.lastErr = ""
	u.mu.Unlock()
	st := u.StatusSnapshot(currentVersion)
	return &st, &rel, nil
}

// Apply downloads, SHA-256 verifies, smoke-tests, and swaps the binary (bare-metal only).
func (u *Updater) Apply(ctx context.Context, client *http.Client, rel *ReleaseInfo, currentVersion, githubToken string) (*Status, error) {
	if u.IsContainerManaged() {
		return nil, ErrContainerManaged
	}
	if u.ExePath == "" {
		return nil, errors.New("cannot resolve current executable path")
	}
	if rel == nil {
		var err error
		_, rel, err = u.CheckLatest(ctx, client, currentVersion, githubToken)
		if err != nil {
			return nil, err
		}
	}
	if client == nil {
		client = &http.Client{Timeout: 60 * time.Second}
	}

	asset, sumAsset, err := selectReleaseAssets(rel, runtime.GOOS, runtime.GOARCH)
	if err != nil {
		return nil, err
	}
	if sumAsset == nil {
		return nil, errors.New("release does not provide checksums.txt / SHA256SUMS")
	}
	sums, err := fetchChecksums(ctx, client, sumAsset.BrowserDownloadURL, githubToken)
	if err != nil {
		return nil, err
	}
	wantHex, ok := sums[asset.Name]
	if !ok || wantHex == "" {
		return nil, fmt.Errorf("checksum manifest missing entry for %s", asset.Name)
	}

	dir := filepath.Dir(u.ExePath)
	dlPath := u.ExePath + ".dl.part"
	stagePath := u.ExePath + ".new"
	defer func() {
		_ = os.Remove(dlPath)
		_ = os.Remove(stagePath)
	}()

	gotHex, err := downloadFileVerified(ctx, client, asset.BrowserDownloadURL, githubToken, dlPath)
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(gotHex, wantHex) {
		return nil, fmt.Errorf("SHA-256 mismatch for %s: want %s, got %s", asset.Name, wantHex, gotHex)
	}

	if err := extractOrMoveBinary(dlPath, asset.Name, stagePath); err != nil {
		return nil, err
	}
	if err := os.Chmod(stagePath, 0o755); err != nil {
		return nil, err
	}
	if err := smokeTestBinary(ctx, stagePath); err != nil {
		return nil, fmt.Errorf("smoke test failed: %w", err)
	}

	oldPath := u.oldPath()
	_ = os.Remove(oldPath)
	if err := os.Rename(u.ExePath, oldPath); err != nil {
		return nil, fmt.Errorf("backup old binary: %w", err)
	}
	if err := os.Rename(stagePath, u.ExePath); err != nil {
		// Restore old binary on swap failure.
		_ = os.Rename(oldPath, u.ExePath)
		return nil, fmt.Errorf("install new binary: %w", err)
	}
	_ = writeBootMarker(u.markerPath(), bootMarker{
		From:     currentVersion,
		To:       rel.TagName,
		Attempts: 0,
		StagedAt: time.Now().Unix(),
	})

	u.mu.Lock()
	u.pendingRes = true
	u.lastErr = ""
	u.mu.Unlock()
	_ = dir
	st := u.StatusSnapshot(currentVersion)
	return &st, nil
}

// Rollback restores <exe>.old over <exe> on bare-metal deployments.
func (u *Updater) Rollback() error {
	if u.IsContainerManaged() {
		return ErrContainerManaged
	}
	oldPath := u.oldPath()
	if oldPath == "" || !u.hasRollbackBackup() {
		return errors.New("no previous binary backup (.old) found")
	}
	tmp := u.ExePath + ".rollback.tmp"
	_ = os.Remove(tmp)
	if err := os.Rename(u.ExePath, tmp); err != nil {
		return err
	}
	if err := os.Rename(oldPath, u.ExePath); err != nil {
		_ = os.Rename(tmp, u.ExePath)
		return err
	}
	_ = os.Remove(tmp)
	_ = os.Remove(u.markerPath())
	u.mu.Lock()
	u.pendingRes = true
	u.mu.Unlock()
	return nil
}

// RecordBootAndCheckRollback increments boot attempt counter if an unconfirmed upgrade
// marker exists; if attempts reaches maxBootAttempts, it automatically swaps .old back.
func RecordBootAndCheckRollback(dataDir, exePath string) (bool, error) {
	if os.Getenv(smokeEnv) == "1" || dataDir == "" || exePath == "" {
		return false, nil
	}
	mp := filepath.Join(dataDir, markerFilename)
	raw, err := os.ReadFile(mp)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	var m bootMarker
	if json.Unmarshal(raw, &m) != nil {
		_ = os.Remove(mp)
		return false, nil
	}
	m.Attempts++
	if m.Attempts >= maxBootAttempts {
		old := exePath + ".old"
		if fi, serr := os.Stat(old); serr == nil && fi.Mode().IsRegular() {
			tmp := exePath + ".failed"
			_ = os.Remove(tmp)
			if rerr := os.Rename(exePath, tmp); rerr == nil {
				if err := os.Rename(old, exePath); err != nil {
					_ = os.Rename(tmp, exePath)
					return false, err
				}
				_ = os.Remove(tmp)
				_ = os.Remove(mp)
				return true, nil
			}
		}
	}
	_ = writeBootMarker(mp, m)
	return false, nil
}

// ClearBootStrikes clears any pending upgrade stability marker once startup succeeds.
func ClearBootStrikes(dataDir string) {
	if dataDir == "" {
		return
	}
	_ = os.Remove(filepath.Join(dataDir, markerFilename))
}

func selectReleaseAssets(rel *ReleaseInfo, goos, goarch string) (bin *ReleaseAsset, sums *ReleaseAsset, err error) {
	candidates := AssetCandidateNames(goos, goarch)
	for i := range rel.Assets {
		a := &rel.Assets[i]
		lower := strings.ToLower(a.Name)
		if lower == "checksums.txt" || lower == "sha256sums" {
			sums = a
			continue
		}
		for _, cand := range candidates {
			if strings.EqualFold(a.Name, cand) && bin == nil {
				bin = a
			}
		}
	}
	if bin == nil {
		return nil, sums, fmt.Errorf("no release asset found matching %s/%s", goos, goarch)
	}
	return bin, sums, nil
}

func AssetCandidateNames(goos, goarch string) []string {
	ext := ""
	if goos == "windows" {
		ext = ".exe"
	}
	return []string{
		fmt.Sprintf("safeguard_%s_%s%s", goos, goarch, ext),
		fmt.Sprintf("safeguard-%s-%s%s", goos, goarch, ext),
		fmt.Sprintf("safeguard_%s_%s.tar.gz", goos, goarch),
		fmt.Sprintf("safeguard-%s-%s.tar.gz", goos, goarch),
		fmt.Sprintf("safeguard_%s_%s.zip", goos, goarch),
		fmt.Sprintf("safeguard-%s-%s.zip", goos, goarch),
	}
}

func fetchChecksums(ctx context.Context, client *http.Client, rawURL, token string) (map[string]string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "safeguard-updater")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download checksums HTTP %d", resp.StatusCode)
	}
	out := make(map[string]string)
	sc := bufio.NewScanner(io.LimitReader(resp.Body, 1<<20))
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) >= 2 {
			sum := strings.TrimSpace(fields[0])
			name := strings.TrimPrefix(strings.TrimSpace(fields[1]), "*")
			out[filepath.Base(name)] = sum
		}
	}
	return out, sc.Err()
}

func downloadFileVerified(ctx context.Context, client *http.Client, rawURL, token, dstPath string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "safeguard-updater")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download asset HTTP %d", resp.StatusCode)
	}
	f, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(resp.Body, maxBinarySize+1))
	cerr := f.Close()
	if err != nil {
		return "", err
	}
	if cerr != nil {
		return "", cerr
	}
	if n > maxBinarySize {
		return "", errors.New("downloaded binary exceeds max allowed size")
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func extractOrMoveBinary(srcPath, assetName, dstPath string) error {
	lower := strings.ToLower(assetName)
	switch {
	case strings.HasSuffix(lower, ".tar.gz") || strings.HasSuffix(lower, ".tgz"):
		f, err := os.Open(srcPath)
		if err != nil {
			return err
		}
		defer f.Close()
		gz, err := gzip.NewReader(f)
		if err != nil {
			return err
		}
		defer gz.Close()
		tr := tar.NewReader(gz)
		for {
			hdr, err := tr.Next()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return err
			}
			if hdr.Typeflag == tar.TypeReg && (filepath.Base(hdr.Name) == "safeguard" || filepath.Base(hdr.Name) == "safeguard.exe") {
				out, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
				if err != nil {
					return err
				}
				_, cerr := io.Copy(out, io.LimitReader(tr, maxBinarySize))
				out.Close()
				return cerr
			}
		}
		return errors.New("tar.gz archive missing safeguard binary")
	case strings.HasSuffix(lower, ".zip"):
		zr, err := zip.OpenReader(srcPath)
		if err != nil {
			return err
		}
		defer zr.Close()
		for _, zf := range zr.File {
			if filepath.Base(zf.Name) == "safeguard" || filepath.Base(zf.Name) == "safeguard.exe" {
				rc, err := zf.Open()
				if err != nil {
					return err
				}
				out, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
				if err != nil {
					rc.Close()
					return err
				}
				_, cerr := io.Copy(out, io.LimitReader(rc, maxBinarySize))
				out.Close()
				rc.Close()
				return cerr
			}
		}
		return errors.New("zip archive missing safeguard binary")
	default:
		return os.Rename(srcPath, dstPath)
	}
}

func smokeTestBinary(ctx context.Context, binPath string) error {
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, binPath, "-version")
	cmd.Env = append(os.Environ(), smokeEnv+"=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func writeBootMarker(path string, m bootMarker) error {
	if path == "" {
		return nil
	}
	_ = os.MkdirAll(filepath.Dir(path), 0o700)
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o600)
}

// VersionLess compares leading semver major.minor.patch tuples.
func VersionLess(a, b string) bool {
	pa, oka := parseSemver(a)
	pb, okb := parseSemver(b)
	if !oka || !okb {
		return false
	}
	for i := range pa {
		if pa[i] != pb[i] {
			return pa[i] < pb[i]
		}
	}
	return false
}

func parseSemver(s string) ([3]int, bool) {
	var out [3]int
	s = strings.TrimPrefix(strings.TrimSpace(s), "v")
	if i := strings.IndexAny(s, "+-"); i >= 0 {
		s = s[:i]
	}
	parts := strings.Split(s, ".")
	if len(parts) < 2 || len(parts) > 3 {
		return out, false
	}
	for i, p := range parts {
		v, err := strconv.Atoi(p)
		if err != nil || v < 0 {
			return out, false
		}
		out[i] = v
	}
	return out, true
}
