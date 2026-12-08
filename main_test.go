//go:build windows

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestIsKakaoExe(t *testing.T) {
	for name, want := range map[string]bool{
		"KakaoTalkUI.exe":    true,
		"kakaotalkui.EXE":    true,
		"KakaoTalk.exe":      true,
		"KakaoTalkMulti.exe": false,
		"CrashReporter.exe":  false,
	} {
		if got := isKakaoExe(name); got != want {
			t.Errorf("isKakaoExe(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestIconPath(t *testing.T) {
	for in, want := range map[string]string{
		`C:\K\bin\KakaoTalkUI.exe`:      `C:\K\bin\KakaoTalkUI.exe`,
		`"C:\K\bin\KakaoTalkUI.exe",0`:  `C:\K\bin\KakaoTalkUI.exe`,
		` "C:\K\KakaoTalk.exe" `:        `C:\K\KakaoTalk.exe`,
		`C:\a,b\KakaoTalkUI.exe`:        `C:\a,b\KakaoTalkUI.exe`,
		`"C:\a,b\KakaoTalkUI.exe",-101`: `C:\a,b\KakaoTalkUI.exe`,
	} {
		if got := iconPath(in); got != want {
			t.Errorf("iconPath(%q) = %q, want %q", in, got, want)
		}
	}
}

// 기본 설치 폴더 후보의 첫 번째가 26.x 배치(%LocalAppData%\Programs\…\bin\KakaoTalkUI.exe)인지 확인한다.
func TestDefaultPaths(t *testing.T) {
	t.Setenv("LocalAppData", `C:\L`)
	t.Setenv("ProgramFiles(x86)", `C:\P86`)
	t.Setenv("ProgramFiles", "")
	t.Setenv("ProgramW6432", "")
	got := defaultPaths()
	want := map[string]bool{
		`C:\L\Programs\Kakao\KakaoTalk\bin\KakaoTalkUI.exe`: true,
		`C:\P86\Kakao\KakaoTalk\KakaoTalk.exe`:              true,
	}
	if got[0] != `C:\L\Programs\Kakao\KakaoTalk\bin\KakaoTalkUI.exe` {
		t.Errorf("첫 후보 = %q", got[0])
	}
	for _, p := range got {
		delete(want, p)
	}
	if len(want) > 0 {
		t.Errorf("빠진 후보: %v (전체 %v)", want, got)
	}
}

func TestIsLockObject(t *testing.T) {
	const qt = `\Sessions\1\BaseNamedObjects\qipc_sharedmemory_NWqkttjxhUugayYsJjBnXPUxyPztGOuPYxM4b956f3962744215b14a40e825fc66fb235e7473`
	for _, c := range []struct {
		typ, name string
		want      bool
	}{
		{"Semaphore", `\Sessions\1\BaseNamedObjects\{97C4DDD9-D36D-48b5-BB47-2C8299BA7D1E}`, true},
		{"Section", qt, true},
		{"Semaphore", `\Sessions\1\BaseNamedObjects\qipc_systemsem_NWqkttjxhUugayYsJjBnXPUxyPztGOuPYxM4b956f3962744215b14a40e825fc66fb235e7473`, false},
		{"Event", qt, false},
		{"Section", `\BaseNamedObjects\F932B6C7-3A20-46A0-B8A0-8894AA421973`, false},
		{"Section", `\BaseNamedObjects\__ComCatalogCache__`, false},
	} {
		if got := isLockObject(c.typ, c.name); got != c.want {
			t.Errorf("isLockObject(%s, %s) = %v, want %v", c.typ, c.name, got, c.want)
		}
	}
}

func TestWithTimeout(t *testing.T) {
	if s, ok := withTimeout(time.Second, func() string { return "a" }); !ok || s != "a" {
		t.Errorf("빠른 함수: %q %v", s, ok)
	}
	if _, ok := withTimeout(10*time.Millisecond, func() string { time.Sleep(time.Second); return "" }); ok {
		t.Error("느린 함수가 시간 초과로 처리되지 않음")
	}
}

// 진단에서 파일 핸들의 경로를 읽는지 확인한다.
func TestFileName(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "lock-*.tmp")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	got := fileName(windows.Handle(f.Fd()))
	if !strings.EqualFold(filepath.Base(got), filepath.Base(f.Name())) {
		t.Errorf("fileName = %q, want …\\%s", got, filepath.Base(f.Name()))
	}
}

// 이 PC에 설치된 카카오톡을 실제로 찾는지 확인한다(설치돼 있지 않으면 건너뜀).
func TestLocateInstalled(t *testing.T) {
	t.Logf("레지스트리 후보: %v", registeredPaths())
	got := locateKakaoTalk("", nil)
	if got == "" {
		t.Skip("이 PC에서 카카오톡 설치본을 찾지 못함")
	}
	if _, err := os.Stat(got); err != nil || !isKakaoExe(filepath.Base(got)) {
		t.Errorf("locateKakaoTalk = %q (%v)", got, err)
	}
	t.Logf("찾은 경로: %s", got)
}
