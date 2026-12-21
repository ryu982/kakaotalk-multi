//go:build windows

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCompareSemver(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"1.0.0", "1.0.0", 0},
		{"v1.0.0", "1.0.0", 0},
		{"1.0.1", "1.0.0", 1},
		{"1.0.0", "1.0.1", -1},
		{"1.10.0", "1.2.9", 1},
		{"2.0.0", "1.99.99", 1},
		{"1.0.0", "1.0.0-rc1", 1},
		{"1.0.0-beta", "1.0.0-alpha", 1},
		{"1.2", "1.2.0", 0},
	}
	for _, c := range cases {
		if got := compareSemver(c.a, c.b); got != c.want {
			t.Errorf("compareSemver(%q, %q) = %d, want %d", c.a, c.b, got, c.want)
		}
	}
	for _, bad := range []string{"", "dev", "abc", "1", "1.2.3.4", "1.-2.3"} {
		if isValidSemver(bad) {
			t.Errorf("isValidSemver(%q) = true, want false", bad)
		}
	}
}

func TestValidateDownloadURL(t *testing.T) {
	validProd := []string{
		"https://github.com/ryu982/kakaotalk-multi/releases/latest/download/update.json",
		"https://github.com/ryu982/kakaotalk-multi/releases/download/v1.0.1/KakaoTalkMulti.exe",
		"https://objects.githubusercontent.com/github-production-release-asset-2e65be/abc",
		"https://release-assets.githubusercontent.com/github-production-release-asset/abc",
	}
	for _, u := range validProd {
		if err := validateDownloadURL(u, false); err != nil {
			t.Errorf("validateDownloadURL(%q, false) unexpected err: %v", u, err)
		}
	}

	invalidProd := []string{
		"http://github.com/ryu982/kakaotalk-multi/releases/latest/download/update.json",
		"https://github.com/evil/repo/releases/download/v1.0.0/KakaoTalkMulti.exe",
		"https://evil.example.com/KakaoTalkMulti.exe",
		"http://127.0.0.1:8080/KakaoTalkMulti.exe",
	}
	for _, u := range invalidProd {
		if err := validateDownloadURL(u, false); err == nil {
			t.Errorf("validateDownloadURL(%q, false) = nil, want error", u)
		}
	}

	if err := validateDownloadURL("http://127.0.0.1:12345/update.json", true); err != nil {
		t.Errorf("allowLocalHTTP loopback failed: %v", err)
	}
	if err := validateDownloadURL("http://evil.example.com/update.json", true); err == nil {
		t.Error("allowLocalHTTP accepted non-loopback HTTP")
	}
}

func makeFakePE(tag string) ([]byte, string) {
	buf := make([]byte, 4096)
	buf[0] = 'M'
	buf[1] = 'Z'
	copy(buf[64:], []byte(tag))
	sum := sha256.Sum256(buf)
	return buf, hex.EncodeToString(sum[:])
}

func TestRunSubmarineUpdate_FullSwapAndCleanup(t *testing.T) {
	dir := t.TempDir()
	selfPath := filepath.Join(dir, "KakaoTalkMulti.exe")
	statePath := filepath.Join(dir, "state", "update_state.json")

	oldBin, _ := makeFakePE("OLD_BINARY_V100")
	newBin, newHash := makeFakePE("NEW_BINARY_V101")
	if err := os.WriteFile(selfPath, oldBin, 0o755); err != nil {
		t.Fatal(err)
	}

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/update.json":
			_ = json.NewEncoder(w).Encode(updateManifest{
				Version: "1.0.1",
				ExeURL:  srv.URL + "/KakaoTalkMulti.exe",
				SHA256:  newHash,
			})
		case "/KakaoTalkMulti.exe":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(newBin)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	now := time.Date(2026, 12, 21, 15, 0, 0, 0, time.UTC)
	res := runSubmarineUpdate(context.Background(), updateConfig{
		CurrentVersion: "1.0.0",
		ManifestURL:    srv.URL + "/update.json",
		SelfPath:       selfPath,
		StatePath:      statePath,
		CheckInterval:  15 * time.Minute,
		AllowLocalHTTP: true,
		Now:            func() time.Time { return now },
	})
	if res.Err != nil || !res.Updated || res.NewVersion != "1.0.1" {
		t.Fatalf("unexpected update result: %+v", res)
	}

	got, err := os.ReadFile(selfPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, newBin) {
		t.Fatalf("replaced binary content mismatch")
	}

	// .old 백업 파일이 생겼다가 cleanupOldBinaries로 제거되는지 확인.
	if _, err := os.Stat(selfPath + ".old"); err != nil {
		t.Fatalf("expected .old backup before cleanup: %v", err)
	}
	cleanupOldBinaries(selfPath)
	if _, err := os.Stat(selfPath + ".old"); !os.IsNotExist(err) {
		t.Fatalf("expected .old to be cleaned up, err=%v", err)
	}

	// 쿨다운 내 재실행은 네트워크를 호출하지 않고 건너뛰는지 확인.
	resCooldown := runSubmarineUpdate(context.Background(), updateConfig{
		CurrentVersion: "1.0.0",
		ManifestURL:    srv.URL + "/update.json",
		SelfPath:       selfPath,
		StatePath:      statePath,
		CheckInterval:  15 * time.Minute,
		AllowLocalHTTP: true,
		Now:            func() time.Time { return now.Add(5 * time.Minute) },
	})
	if resCooldown.Checked || resCooldown.Updated || resCooldown.Err != nil {
		t.Fatalf("expected cooldown skip, got %+v", resCooldown)
	}
}

func TestRunSubmarineUpdate_RejectsBadHashAndNonPE(t *testing.T) {
	dir := t.TempDir()
	selfPath := filepath.Join(dir, "KakaoTalkMulti.exe")
	origBin, _ := makeFakePE("ORIG_V100")
	if err := os.WriteFile(selfPath, origBin, 0o755); err != nil {
		t.Fatal(err)
	}

	t.Run("sha256 mismatch", func(t *testing.T) {
		newBin, _ := makeFakePE("TAMPERED")
		var srv *httptest.Server
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/update.json" {
				_ = json.NewEncoder(w).Encode(updateManifest{
					Version: "1.0.2",
					ExeURL:  srv.URL + "/bin.exe",
					SHA256:  strings.Repeat("a", 64),
				})
				return
			}
			_, _ = w.Write(newBin)
		}))
		defer srv.Close()

		res := runSubmarineUpdate(context.Background(), updateConfig{
			CurrentVersion: "1.0.0",
			ManifestURL:    srv.URL + "/update.json",
			SelfPath:       selfPath,
			Force:          true,
			AllowLocalHTTP: true,
		})
		if res.Updated || res.Err == nil {
			t.Fatalf("expected hash mismatch error, got %+v", res)
		}
		got, _ := os.ReadFile(selfPath)
		if !bytes.Equal(got, origBin) {
			t.Fatal("original binary was modified on hash mismatch")
		}
	})

	t.Run("non-PE payload", func(t *testing.T) {
		payload := bytes.Repeat([]byte("<html>error</html>"), 100)
		sum := sha256.Sum256(payload)
		var srv *httptest.Server
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/update.json" {
				_ = json.NewEncoder(w).Encode(updateManifest{
					Version: "1.0.2",
					ExeURL:  srv.URL + "/bin.exe",
					SHA256:  hex.EncodeToString(sum[:]),
				})
				return
			}
			_, _ = w.Write(payload)
		}))
		defer srv.Close()

		res := runSubmarineUpdate(context.Background(), updateConfig{
			CurrentVersion: "1.0.0",
			ManifestURL:    srv.URL + "/update.json",
			SelfPath:       selfPath,
			Force:          true,
			AllowLocalHTTP: true,
		})
		if res.Updated || res.Err == nil {
			t.Fatalf("expected non-PE rejection, got %+v", res)
		}
	})
}

func TestRunSubmarineUpdate_NoDowngradeAndDevSkip(t *testing.T) {
	dir := t.TempDir()
	selfPath := filepath.Join(dir, "KakaoTalkMulti.exe")
	origBin, origHash := makeFakePE("ORIG")
	_ = os.WriteFile(selfPath, origBin, 0o755)

	// dev 버전은 force=false일 때 건너뛴다.
	resDev := runSubmarineUpdate(context.Background(), updateConfig{
		CurrentVersion: "dev",
		ManifestURL:    "http://127.0.0.1:1/update.json",
		SelfPath:       selfPath,
		AllowLocalHTTP: true,
	})
	if resDev.Checked || resDev.Updated || resDev.Err != nil {
		t.Fatalf("dev build should skip update: %+v", resDev)
	}

	// 원격 버전이 같거나 낮으면 교체하지 않는다.
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(updateManifest{
			Version: "1.0.0",
			ExeURL:  srv.URL + "/bin.exe",
			SHA256:  origHash,
		})
	}))
	defer srv.Close()

	resSame := runSubmarineUpdate(context.Background(), updateConfig{
		CurrentVersion: "1.0.0",
		ManifestURL:    srv.URL + "/update.json",
		SelfPath:       selfPath,
		Force:          true,
		AllowLocalHTTP: true,
	})
	if resSame.Err != nil || !resSame.Checked || resSame.Updated {
		t.Fatalf("same version should not update: %+v", resSame)
	}
}

// TestLiveSelfReplacement는 실제 Windows에서 실행 중인 바이너리가 자기 자신을 잠수함 패치로
// 교체한 뒤 다음 실행에서 새 버전으로 뜨는지 end-to-end로 검증한다.
func TestLiveSelfReplacement(t *testing.T) {
	dir := t.TempDir()
	binV1 := filepath.Join(dir, "KakaoTalkMulti.exe")
	binV2 := filepath.Join(dir, "v2.exe")

	buildExe := func(out, ver string) {
		t.Helper()
		cmd := exec.Command("go", "build", "-ldflags", "-X main.appVersion="+ver, "-o", out, ".")
		if outBytes, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("go build v%s failed: %v\n%s", ver, err, outBytes)
		}
	}
	buildExe(binV1, "1.0.0")
	buildExe(binV2, "1.0.1")

	v2Bytes, err := os.ReadFile(binV2)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(v2Bytes)
	v2Hash := hex.EncodeToString(sum[:])

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/update.json":
			_ = json.NewEncoder(w).Encode(updateManifest{
				Version: "1.0.1",
				ExeURL:  srv.URL + "/KakaoTalkMulti.exe",
				SHA256:  v2Hash,
			})
		case "/KakaoTalkMulti.exe":
			_, _ = w.Write(v2Bytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	// 1) v1.0.0 실행파일이 /update-only로 자기 자신을 실행 중에 v1.0.1로 교체한다.
	cmd1 := exec.Command(binV1, "/update-only")
	cmd1.Env = append(os.Environ(), envUpdateURL+"="+srv.URL+"/update.json")
	if out, err := cmd1.CombinedOutput(); err != nil {
		t.Fatalf("v1.0.0 /update-only failed: %v\n%s", err, out)
	}

	// 교체 후 디스크 상의 바이너리가 정확히 v1.0.1과 일치해야 한다.
	afterBytes, err := os.ReadFile(binV1)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(afterBytes, v2Bytes) {
		t.Fatal("on-disk executable was not replaced with v1.0.1")
	}
	if _, err := os.Stat(binV1 + ".old"); err != nil {
		t.Fatalf("expected .old leftover right after self-replacement: %v", err)
	}

	// 2) 다음 실행(이미 v1.0.1)에서 이전 .old 파일이 자동 정리되고 더 이상 교체하지 않는지 확인.
	cmd2 := exec.Command(binV1, "/update-only")
	cmd2.Env = append(os.Environ(), envUpdateURL+"="+srv.URL+"/update.json")
	if out, err := cmd2.CombinedOutput(); err != nil {
		t.Fatalf("v1.0.1 /update-only failed: %v\n%s", err, out)
	}
	if _, err := os.Stat(binV1 + ".old"); !os.IsNotExist(err) {
		t.Fatalf("expected .old to be cleaned up on next launch, err=%v", err)
	}
}
