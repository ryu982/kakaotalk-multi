//go:build windows

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// 빌드 시 -ldflags "-X main.appVersion=1.0.0" 으로 주입한다.
var (
	appVersion        = "dev"
	updateManifestURL = "https://github.com/ryu982/kakaotalk-multi/releases/latest/download/update.json"
)

const (
	// 일반 실행 시 업데이트 확인 최소 간격. 연속 실행으로 네트워크를 반복 호출하지 않도록 한다.
	updateCheckInterval = 15 * time.Minute

	// 잠수함 패치 네트워크 제한 시간.
	updateCheckTimeout    = 5 * time.Second
	updateDownloadTimeout = 30 * time.Second
	maxUpdateBinaryBytes  = 50 << 20 // 50MB

	// 동시에 여러 인스턴스가 같은 바이너리를 교체하지 않도록 하는 뮤텍스 이름.
	updaterMutexName = `Local\KakaoTalkMulti_SubmarineUpdater`

	// Inno Setup 설치본의 프로그램 추가/제거 레지스트리 키.
	uninstallRegPath = `Software\Microsoft\Windows\CurrentVersion\Uninstall\KakaoTalkMulti_is1`

	// 로컬 테스트용 매니페스트 URL 오버라이드 환경변수(127.0.0.1 / localhost만 허용).
	envUpdateURL = "KAKAOTALK_MULTI_UPDATE_URL"
	envNoUpdate  = "KAKAOTALK_MULTI_NO_UPDATE"
)

var allowedDownloadHosts = map[string]bool{
	"github.com":                           true,
	"objects.githubusercontent.com":        true,
	"release-assets.githubusercontent.com": true,
	"github-releases.githubusercontent.com": true,
}

type updateManifest struct {
	Version        string `json:"version"`
	ExeURL         string `json:"exe_url"`
	SHA256         string `json:"sha256"`
	InstallerURL   string `json:"installer_url,omitempty"`
	InstallerSHA   string `json:"installer_sha256,omitempty"`
	PublishedAt    string `json:"published_at,omitempty"`
}

type updateState struct {
	LastChecked time.Time `json:"last_checked"`
	LastVersion string    `json:"last_version,omitempty"`
}

type updateConfig struct {
	CurrentVersion string
	ManifestURL    string
	SelfPath       string
	StatePath      string
	CheckInterval  time.Duration
	Force          bool
	AllowLocalHTTP bool
	HTTPClient     *http.Client
	Now            func() time.Time
}

type updateResult struct {
	Checked    bool
	Updated    bool
	NewVersion string
	Err        error
}

// defaultUpdateConfig는 현재 실행 환경에 맞는 잠수함 패치 설정을 구성한다.
func defaultUpdateConfig(selfPath string, force bool) updateConfig {
	manifestURL := updateManifestURL
	allowLocal := false
	if override := strings.TrimSpace(os.Getenv(envUpdateURL)); override != "" && isLoopbackHTTPURL(override) {
		manifestURL = override
		allowLocal = true
		force = true
	}
	return updateConfig{
		CurrentVersion: appVersion,
		ManifestURL:    manifestURL,
		SelfPath:       selfPath,
		StatePath:      defaultUpdateStatePath(),
		CheckInterval:  updateCheckInterval,
		Force:          force,
		AllowLocalHTTP: allowLocal,
		Now:            time.Now,
	}
}

func defaultUpdateStatePath() string {
	base := os.Getenv("LocalAppData")
	if base == "" {
		base = os.TempDir()
	}
	return filepath.Join(base, "KakaoTalkMulti", "update_state.json")
}

// startSubmarineUpdate는 백그라운드 고루틴에서 조용히 업데이트를 확인하고 적용한다.
// 어떤 오류가 나도 사용자에게 창을 띄우지 않고 로그에만 남긴다.
func startSubmarineUpdate(ctx context.Context, selfPath string, force bool) <-chan updateResult {
	ch := make(chan updateResult, 1)
	go func() {
		cfg := defaultUpdateConfig(selfPath, force)
		res := runSubmarineUpdate(ctx, cfg)
		if res.Err != nil {
			logf("잠수함 패치 건너뜀: %v", res.Err)
		} else if res.Updated {
			logf("잠수함 패치 완료: v%s → v%s", cfg.CurrentVersion, res.NewVersion)
		} else if res.Checked {
			logf("잠수함 패치 확인: 최신 상태(현재 v%s)", cfg.CurrentVersion)
		}
		ch <- res
	}()
	return ch
}

// runSubmarineUpdate는 잠수함 패치 확인·다운로드·검증·원자적 교체를 수행한다.
func runSubmarineUpdate(ctx context.Context, cfg updateConfig) updateResult {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.SelfPath == "" || cfg.ManifestURL == "" {
		return updateResult{}
	}
	// 개발 빌드(dev)는 명시적 강제 실행(/update 등)이 아니면 자동 교체를 건너뛴다.
	if !cfg.Force && !isValidSemver(cfg.CurrentVersion) {
		return updateResult{}
	}

	// 쿨다운 확인.
	if !cfg.Force && cfg.CheckInterval > 0 && cfg.StatePath != "" {
		if st, err := readUpdateState(cfg.StatePath); err == nil {
			if cfg.Now().Sub(st.LastChecked) < cfg.CheckInterval {
				return updateResult{}
			}
		}
	}

	// 다른 인스턴스가 이미 업데이트 중이면 충돌을 피하기 위해 건너뛴다.
	releaseMutex, ok := tryAcquireUpdaterMutex()
	if !ok {
		return updateResult{}
	}
	defer releaseMutex()

	if err := validateUpdateURL(cfg.ManifestURL, cfg.AllowLocalHTTP); err != nil {
		return updateResult{Err: fmt.Errorf("잘못된 매니페스트 주소: %w", err)}
	}

	client := cfg.HTTPClient
	if client == nil {
		client = newUpdateHTTPClient(cfg.AllowLocalHTTP)
	}

	// 1. 매니페스트 조회.
	checkCtx, cancelCheck := context.WithTimeout(ctx, updateCheckTimeout)
	defer cancelCheck()
	manifest, err := fetchUpdateManifest(checkCtx, client, cfg.ManifestURL)
	if err != nil {
		return updateResult{Checked: true, Err: fmt.Errorf("매니페스트 조회 실패: %w", err)}
	}

	// 조회에 성공했으면 확인 시각을 기록한다.
	if cfg.StatePath != "" {
		_ = writeUpdateState(cfg.StatePath, updateState{
			LastChecked: cfg.Now().UTC(),
			LastVersion: manifest.Version,
		})
	}

	// 2. 버전 비교: 원격 버전이 더 높을 때만 교체.
	if !isValidSemver(manifest.Version) {
		return updateResult{Checked: true, Err: fmt.Errorf("잘못된 원격 버전: %q", manifest.Version)}
	}
	if isValidSemver(cfg.CurrentVersion) && compareSemver(manifest.Version, cfg.CurrentVersion) <= 0 {
		return updateResult{Checked: true, NewVersion: manifest.Version}
	}

	if err := validateDownloadURL(manifest.ExeURL, cfg.AllowLocalHTTP); err != nil {
		return updateResult{Checked: true, Err: fmt.Errorf("허용되지 않은 다운로드 주소: %w", err)}
	}
	wantHash := strings.ToLower(strings.TrimSpace(manifest.SHA256))
	if !isValidSHA256(wantHash) {
		return updateResult{Checked: true, Err: errors.New("매니페스트 SHA-256 해시가 유효하지 않음")}
	}

	// 3. 실행파일이 있는 폴더에 임시 파일로 다운로드 (쓰기 권한도 동시에 확인된다).
	dlCtx, cancelDL := context.WithTimeout(ctx, updateDownloadTimeout)
	defer cancelDL()
	tempPath, err := downloadAndVerifyBinary(dlCtx, client, manifest.ExeURL, wantHash, filepath.Dir(cfg.SelfPath))
	if err != nil {
		return updateResult{Checked: true, Err: err}
	}

	// 4. 실행 중인 바이너리를 원자적으로 교체.
	if err := replaceExecutable(cfg.SelfPath, tempPath); err != nil {
		_ = os.Remove(tempPath)
		return updateResult{Checked: true, Err: fmt.Errorf("실행파일 교체 실패: %w", err)}
	}

	// 5. 설치본이라면 프로그램 추가/제거에 표시되는 버전도 함께 갱신한다.
	syncUninstallVersion(filepath.Dir(cfg.SelfPath), manifest.Version)

	return updateResult{
		Checked:    true,
		Updated:    true,
		NewVersion: manifest.Version,
	}
}

func newUpdateHTTPClient(allowLocalHTTP bool) *http.Client {
	return &http.Client{
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errors.New("리다이렉트 횟수 초과")
			}
			return validateDownloadURL(req.URL.String(), allowLocalHTTP)
		},
	}
}

func fetchUpdateManifest(ctx context.Context, client *http.Client, manifestURL string) (*updateManifest, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, manifestURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "KakaoTalkMulti/"+appVersion)
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return nil, err
	}
	var m updateManifest
	if err := json.Unmarshal(body, &m); err != nil {
		return nil, err
	}
	return &m, nil
}

func downloadAndVerifyBinary(ctx context.Context, client *http.Client, exeURL, wantSHA256, destDir string) (string, error) {
	tmp, err := os.CreateTemp(destDir, ".KakaoTalkMulti-*.new")
	if err != nil {
		return "", fmt.Errorf("업데이트 임시 파일 생성 불가(권한 부족 가능): %w", err)
	}
	tmpPath := tmp.Name()
	success := false
	defer func() {
		tmp.Close()
		if !success {
			_ = os.Remove(tmpPath)
		}
	}()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, exeURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "KakaoTalkMulti/"+appVersion)

	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("바이너리 다운로드 실패: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("바이너리 다운로드 HTTP %d", resp.StatusCode)
	}

	hasher := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, hasher), io.LimitReader(resp.Body, maxUpdateBinaryBytes+1))
	if err != nil {
		return "", fmt.Errorf("바이너리 저장 실패: %w", err)
	}
	if n > maxUpdateBinaryBytes {
		return "", errors.New("다운로드 파일 크기가 허용 한도를 초과함")
	}
	if n < 1024 {
		return "", fmt.Errorf("다운로드 파일이 너무 작음(%d바이트)", n)
	}

	// Windows PE 실행파일 시그니처("MZ") 확인.
	var magic [2]byte
	if _, err := tmp.ReadAt(magic[:], 0); err != nil || magic[0] != 'M' || magic[1] != 'Z' {
		return "", errors.New("유효한 Windows 실행파일(PE)이 아님")
	}

	gotSHA256 := hex.EncodeToString(hasher.Sum(nil))
	if !strings.EqualFold(gotSHA256, wantSHA256) {
		return "", fmt.Errorf("SHA-256 불일치(기대 %s, 실제 %s)", wantSHA256, gotSHA256)
	}

	if err := tmp.Sync(); err != nil {
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	success = true
	return tmpPath, nil
}

// replaceExecutable은 Windows에서 실행 중인 exe를 안전하게 새 파일로 바꾼다.
// 실행 중인 파일은 덮어쓰기/삭제는 불가하지만 같은 폴더 내 이름 변경은 허용된다.
func replaceExecutable(selfPath, newPath string) error {
	oldPath := selfPath + ".old"
	// 이전 .old 파일이 남아 있다면 먼저 제거를 시도한다. 아직 잠겨 있으면 PID를 붙여 충돌을 피한다.
	if _, err := os.Stat(oldPath); err == nil {
		if rmErr := os.Remove(oldPath); rmErr != nil {
			oldPath = fmt.Sprintf("%s.old.%d", selfPath, os.Getpid())
		}
	}

	if err := moveFileReplace(selfPath, oldPath); err != nil {
		return fmt.Errorf("기존 실행파일 백업 실패: %w", err)
	}
	if err := moveFileReplace(newPath, selfPath); err != nil {
		// 실패 시 기존 실행파일을 즉시 복구한다.
		_ = moveFileReplace(oldPath, selfPath)
		return fmt.Errorf("새 실행파일 배치 실패: %w", err)
	}
	return nil
}

func moveFileReplace(src, dst string) error {
	srcPtr, err := windows.UTF16PtrFromString(src)
	if err != nil {
		return err
	}
	dstPtr, err := windows.UTF16PtrFromString(dst)
	if err != nil {
		return err
	}
	return windows.MoveFileEx(srcPtr, dstPtr, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH)
}

// cleanupOldBinaries는 이전 잠수함 패치에서 남은 .old / .new 잔여 파일을 정리한다.
func cleanupOldBinaries(selfPath string) {
	if selfPath == "" {
		return
	}
	dir := filepath.Dir(selfPath)
	base := filepath.Base(selfPath)

	patterns := []string{
		filepath.Join(dir, base+".old"),
		filepath.Join(dir, base+".old.*"),
		filepath.Join(dir, ".KakaoTalkMulti-*.new"),
	}
	for _, p := range patterns {
		matches, _ := filepath.Glob(p)
		for _, m := range matches {
			_ = os.Remove(m)
		}
	}
}

// tryAcquireUpdaterMutex는 동시에 하나의 잠수함 패치 작업만 실행되도록 보장한다.
func tryAcquireUpdaterMutex() (release func(), ok bool) {
	name, err := windows.UTF16PtrFromString(updaterMutexName)
	if err != nil {
		return func() {}, true
	}
	h, err := windows.CreateMutex(nil, false, name)
	if h == 0 {
		return func() {}, false
	}
	if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		windows.CloseHandle(h)
		return func() {}, false
	}
	return func() { windows.CloseHandle(h) }, true
}

// syncUninstallVersion은 Inno Setup으로 설치된 경우 앱 및 기능 목록의 버전 표시를 최신화한다.
func syncUninstallVersion(installDir, newVersion string) {
	k, err := registry.OpenKey(registry.CURRENT_USER, uninstallRegPath, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return
	}
	defer k.Close()

	loc, _, err := k.GetStringValue("InstallLocation")
	if err != nil {
		return
	}
	cleanLoc := filepath.Clean(strings.Trim(strings.TrimSpace(loc), `"`))
	cleanDir := filepath.Clean(installDir)
	if !strings.EqualFold(cleanLoc, cleanDir) {
		return
	}
	_ = k.SetStringValue("DisplayVersion", strings.TrimPrefix(newVersion, "v"))
}

func readUpdateState(path string) (updateState, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return updateState{}, err
	}
	var st updateState
	if err := json.Unmarshal(data, &st); err != nil {
		return updateState{}, err
	}
	return st, nil
}

func writeUpdateState(path string, st updateState) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

func validateUpdateURL(raw string, allowLocalHTTP bool) error {
	return validateDownloadURL(raw, allowLocalHTTP)
}

func validateDownloadURL(raw string, allowLocalHTTP bool) error {
	u, err := url.Parse(raw)
	if err != nil {
		return err
	}
	host := strings.ToLower(u.Hostname())
	if allowLocalHTTP && (host == "127.0.0.1" || host == "localhost") && (u.Scheme == "http" || u.Scheme == "https") {
		return nil
	}
	if u.Scheme != "https" {
		return fmt.Errorf("HTTPS가 아님: %s", u.Scheme)
	}
	if !allowedDownloadHosts[host] {
		return fmt.Errorf("허용되지 않은 호스트: %s", host)
	}
	if host == "github.com" {
		prefix := allowedGitHubReleasesPrefix()
		if !strings.HasPrefix(strings.ToLower(u.Path), prefix) {
			return fmt.Errorf("허용되지 않은 저장소 경로: %s", u.Path)
		}
	}
	return nil
}

func allowedGitHubReleasesPrefix() string {
	if u, err := url.Parse(updateManifestURL); err == nil && strings.EqualFold(u.Hostname(), "github.com") {
		p := strings.ToLower(u.Path)
		if idx := strings.Index(p, "/releases/"); idx > 0 {
			return p[:idx+len("/releases/")]
		}
	}
	return "/ryu982/kakaotalk-multi/releases/"
}

func isLoopbackHTTPURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	h := strings.ToLower(u.Hostname())
	return h == "127.0.0.1" || h == "localhost"
}

func isValidSHA256(s string) bool {
	if len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

// parseSemver는 "1.2.3" 또는 "v1.2.3" 형식의 버전 문자열을 [major, minor, patch]로 분해한다.
func parseSemver(v string) (nums [3]int, pre string, ok bool) {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(v, "v")
	if v == "" {
		return nums, "", false
	}
	if i := strings.IndexByte(v, '+'); i >= 0 {
		v = v[:i]
	}
	if i := strings.IndexByte(v, '-'); i >= 0 {
		pre = v[i+1:]
		v = v[:i]
	}
	parts := strings.Split(v, ".")
	if len(parts) < 2 || len(parts) > 3 {
		return nums, "", false
	}
	for i, p := range parts {
		if p == "" {
			return nums, "", false
		}
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return nums, "", false
		}
		nums[i] = n
	}
	return nums, pre, true
}

func isValidSemver(v string) bool {
	_, _, ok := parseSemver(v)
	return ok
}

// compareSemver는 a > b 이면 1, a < b 이면 -1, 같으면 0을 돌려준다.
func compareSemver(a, b string) int {
	an, ap, aok := parseSemver(a)
	bn, bp, bok := parseSemver(b)
	if !aok || !bok {
		return strings.Compare(a, b)
	}
	for i := range 3 {
		if an[i] != bn[i] {
			if an[i] > bn[i] {
				return 1
			}
			return -1
		}
	}
	switch {
	case ap == "" && bp != "":
		return 1
	case ap != "" && bp == "":
		return -1
	default:
		return strings.Compare(ap, bp)
	}
}
