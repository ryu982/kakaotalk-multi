//go:build windows

// KakaoTalkMulti는 실행 중인 카카오톡 PC판 옆에 카카오톡을 하나 더 띄운다.
//
// 카카오톡은 시작할 때 이름 붙은 세마포어가 이미 있으면 "이미 실행 중"으로 보고
// 바로 종료한다. 실행 중인 카카오톡이 쥐고 있는 그 세마포어 핸들을 닫아 객체를
// 없앤 뒤 KakaoTalk.exe를 새로 실행한다. 실행할 때마다 창이 하나씩 늘어난다.
package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	appTitle  = "카카오톡 멀티 실행"
	targetExe = "KakaoTalk.exe"

	// 카카오톡이 중복 실행을 막는 데 쓰는 객체 이름에 들어 있는 GUID.
	lockGUID = "97C4DDD9-D36D-48B5-BB47-2C8299BA7D1E"

	// 핸들 값은 4의 배수이고 낮은 값부터 재사용된다. 잠금 객체는 시작 직후
	// 만들어져 값이 작으므로 이 범위면 충분하다.
	maxHandleValue = 0x100000

	// 새 카카오톡이 이 시간 안에 종료되면 중복 실행으로 걸러진 것으로 본다.
	startupGrace = 5 * time.Second
)

// 이름을 조회할 객체 종류. File(파이프) 핸들은 이름 조회가 멈출 수 있어 제외한다.
var namedTypes = map[string]bool{"Semaphore": true, "Mutant": true, "Event": true, "Section": true}

var procNtQueryObject = windows.NewLazySystemDLL("ntdll.dll").NewProc("NtQueryObject")

const (
	objectNameInformation = 1
	objectTypeInformation = 2
)

func main() {
	var list, elevated bool
	var exeArg string
	for _, a := range os.Args[1:] {
		switch strings.ToLower(strings.TrimLeft(a, "/-")) {
		case "list":
			list = true
		case "elevated":
			elevated = true
		default:
			exeArg = a
		}
	}

	pids, err := kakaoPIDs()
	if err != nil {
		fail("프로세스 목록을 읽지 못했습니다.", err)
	}
	if list {
		writeDiagnostics(pids)
		return
	}

	exe := locateKakaoTalk(exeArg, pids)
	if exe == "" {
		fail("KakaoTalk.exe를 찾지 못했습니다.\n\n카카오톡을 먼저 실행한 뒤 다시 실행하거나,\n이 파일을 KakaoTalk.exe가 있는 폴더에 넣고 실행해 주세요.", nil)
	}

	for _, pid := range pids {
		_, err := releaseLock(pid)
		if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			// 카카오톡이 관리자 권한으로 떠 있으면 같은 권한이 있어야 핸들을 닫을 수 있다.
			if elevated || windows.GetCurrentProcessToken().IsElevated() {
				fail("실행 중인 카카오톡에 접근할 수 없습니다.", err)
			}
			if err := relaunchElevated(); err != nil {
				fail("실행 중인 카카오톡이 관리자 권한으로 켜져 있어 관리자 권한이 필요합니다.", err)
			}
			return
		}
	}

	proc, err := start(exe)
	if err != nil {
		fail("카카오톡을 실행하지 못했습니다.\n"+exe, err)
	}
	if proc == 0 || len(pids) == 0 {
		return // 첫 번째 카카오톡이면 확인할 것이 없다.
	}
	defer windows.CloseHandle(proc)

	if ev, _ := windows.WaitForSingleObject(proc, uint32(startupGrace/time.Millisecond)); ev != windows.WAIT_OBJECT_0 {
		return // 살아 있으면 성공.
	}
	// 스스로 재시작(업데이트 등)한 경우를 구분하기 위해 개수를 다시 센다.
	time.Sleep(1500 * time.Millisecond)
	if after, err := kakaoPIDs(); err == nil && len(after) > len(pids) {
		return
	}
	if ask("새 카카오톡이 바로 종료되었습니다.\n카카오톡 업데이트로 중복 실행 방지 방식이 바뀌었을 수 있습니다.\n\n원인 확인용 진단 파일을 만들까요?") {
		writeDiagnostics(pids)
	}
}

// kakaoPIDs는 현재 로그온 세션에서 실행 중인 카카오톡 프로세스 ID를 돌려준다.
func kakaoPIDs() ([]uint32, error) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(snap)

	self := windows.GetCurrentProcessId()
	var session uint32
	if err := windows.ProcessIdToSessionId(self, &session); err != nil {
		return nil, err
	}

	var pids []uint32
	var e windows.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		if e.ProcessID == self || !strings.EqualFold(windows.UTF16ToString(e.ExeFile[:]), targetExe) {
			continue
		}
		var s uint32
		if windows.ProcessIdToSessionId(e.ProcessID, &s) != nil || s != session {
			continue // 다른 사용자의 카카오톡은 건드리지 않는다.
		}
		pids = append(pids, e.ProcessID)
	}
	return pids, nil
}

// locateKakaoTalk은 실행할 KakaoTalk.exe 경로를 찾는다. 못 찾으면 빈 문자열.
func locateKakaoTalk(arg string, pids []uint32) string {
	candidates := []string{arg}
	for _, pid := range pids {
		candidates = append(candidates, imagePath(pid))
	}
	if self, err := os.Executable(); err == nil {
		candidates = append(candidates, filepath.Join(filepath.Dir(self), targetExe))
	}
	for _, env := range []string{"ProgramFiles(x86)", "ProgramFiles", "ProgramW6432", "LocalAppData"} {
		if base := os.Getenv(env); base != "" {
			candidates = append(candidates, filepath.Join(base, "Kakao", "KakaoTalk", targetExe))
		}
	}
	for _, c := range candidates {
		if c == "" {
			continue
		}
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c
		}
	}
	return ""
}

func imagePath(pid uint32) string {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n := uint32(len(buf))
	if windows.QueryFullProcessImageName(h, 0, &buf[0], &n) != nil {
		return ""
	}
	return windows.UTF16ToString(buf[:n])
}

// forEachHandle은 pid 프로세스의 핸들을 하나씩 이 프로세스로 복제해 fn에 넘긴다.
// fn이 true를 돌려주면 대상 프로세스 쪽 원본 핸들을 닫는다.
func forEachHandle(pid uint32, fn func(value uintptr, dup windows.Handle) (closeSource bool)) error {
	proc, err := windows.OpenProcess(windows.PROCESS_DUP_HANDLE, false, pid)
	if err != nil {
		if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
			return nil // 그 사이 종료된 프로세스.
		}
		return err
	}
	defer windows.CloseHandle(proc)

	self := windows.CurrentProcess()
	for v := uintptr(4); v <= maxHandleValue; v += 4 {
		var dup windows.Handle
		if windows.DuplicateHandle(proc, windows.Handle(v), self, &dup, 0, false, windows.DUPLICATE_SAME_ACCESS) != nil {
			continue
		}
		closeSource := fn(v, dup)
		windows.CloseHandle(dup) // 우리 쪽 사본이 남아 있으면 객체가 사라지지 않는다.
		if closeSource {
			var moved windows.Handle
			if windows.DuplicateHandle(proc, windows.Handle(v), self, &moved, 0, false,
				windows.DUPLICATE_CLOSE_SOURCE|windows.DUPLICATE_SAME_ACCESS) == nil {
				windows.CloseHandle(moved)
			}
		}
	}
	return nil
}

// releaseLock은 pid 카카오톡이 쥔 중복 실행 방지 객체의 핸들을 닫고 닫은 개수를 돌려준다.
func releaseLock(pid uint32) (closed int, err error) {
	err = forEachHandle(pid, func(_ uintptr, dup windows.Handle) bool {
		if !namedTypes[objectType(dup)] || !strings.Contains(strings.ToUpper(objectName(dup)), lockGUID) {
			return false
		}
		closed++
		return true
	})
	return closed, err
}

func objectType(h windows.Handle) string { return queryObject(h, objectTypeInformation) }
func objectName(h windows.Handle) string { return queryObject(h, objectNameInformation) }

// queryObject는 NtQueryObject 결과의 맨 앞 UNICODE_STRING(종류 이름 또는 객체 이름)을 읽는다.
func queryObject(h windows.Handle, class uintptr) string {
	buf := make([]uint64, 128) // UNICODE_STRING 정렬을 위해 8바이트 단위로 잡는다.
	for range 2 {
		var need uint32
		status, _, _ := procNtQueryObject.Call(uintptr(h), class,
			uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)*8), uintptr(unsafe.Pointer(&need)))
		if status == 0 {
			return (*windows.NTUnicodeString)(unsafe.Pointer(&buf[0])).String()
		}
		if int(need) <= len(buf)*8 {
			break
		}
		buf = make([]uint64, (need+7)/8)
	}
	return ""
}

// start는 카카오톡을 실행하고 프로세스 핸들을 돌려준다. 셸 실행으로 대신 띄운 경우 0.
func start(exe string) (windows.Handle, error) {
	cmdLine, err := windows.UTF16PtrFromString(`"` + exe + `"`)
	if err != nil {
		return 0, err
	}
	dir, err := windows.UTF16PtrFromString(filepath.Dir(exe))
	if err != nil {
		return 0, err
	}
	var si windows.StartupInfo
	si.Cb = uint32(unsafe.Sizeof(si))
	var pi windows.ProcessInformation
	if err := windows.CreateProcess(nil, cmdLine, nil, nil, false, 0, nil, dir, &si, &pi); err != nil {
		file, _ := windows.UTF16PtrFromString(exe)
		if windows.ShellExecute(0, nil, file, nil, dir, windows.SW_SHOWNORMAL) != nil {
			return 0, err
		}
		return 0, nil
	}
	windows.CloseHandle(pi.Thread)
	return pi.Process, nil
}

func relaunchElevated() error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	verb, _ := windows.UTF16PtrFromString("runas")
	file, err := windows.UTF16PtrFromString(self)
	if err != nil {
		return err
	}
	args, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(append(os.Args[1:], "/elevated")))
	if err != nil {
		return err
	}
	return windows.ShellExecute(0, verb, file, args, nil, windows.SW_SHOWNORMAL)
}

// writeDiagnostics는 카카오톡이 쥔 이름 붙은 동기화 객체 목록을 파일로 남기고 연다.
func writeDiagnostics(pids []uint32) {
	var b strings.Builder
	b.WriteString("\xef\xbb\xbf") // 메모장이 UTF-8로 읽도록 BOM을 붙인다.
	fmt.Fprintf(&b, "%s 진단 (%s)\r\n찾는 이름: %s\r\n", appTitle, time.Now().Format("2006-01-02 15:04:05"), lockGUID)
	if len(pids) == 0 {
		b.WriteString("\r\n실행 중인 카카오톡이 없습니다.\r\n")
	}
	for _, pid := range pids {
		fmt.Fprintf(&b, "\r\n[PID %d] %s\r\n", pid, imagePath(pid))
		err := forEachHandle(pid, func(v uintptr, dup windows.Handle) bool {
			if typ := objectType(dup); namedTypes[typ] {
				if name := objectName(dup); name != "" {
					fmt.Fprintf(&b, "  0x%04X  %-9s  %s\r\n", v, typ, name)
				}
			}
			return false
		})
		if err != nil {
			fmt.Fprintf(&b, "  핸들을 읽지 못했습니다: %v\r\n", err)
		}
	}

	path := filepath.Join(os.TempDir(), "KakaoTalkMulti_진단.txt")
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		fail("진단 파일을 만들지 못했습니다.\n"+path, err)
	}
	file, _ := windows.UTF16PtrFromString(path)
	if windows.ShellExecute(0, nil, file, nil, nil, windows.SW_SHOWNORMAL) != nil {
		messageBox("진단 파일을 만들었습니다.\n"+path, windows.MB_OK|windows.MB_ICONINFORMATION)
	}
}

func fail(msg string, err error) {
	if err != nil {
		msg += "\n\n" + err.Error()
	}
	messageBox(msg, windows.MB_OK|windows.MB_ICONERROR)
	os.Exit(1)
}

func ask(msg string) bool {
	return messageBox(msg, windows.MB_YESNO|windows.MB_ICONWARNING) == 6 // IDYES
}

func messageBox(msg string, flags uint32) int32 {
	text, _ := windows.UTF16PtrFromString(msg)
	title, _ := windows.UTF16PtrFromString(appTitle)
	ret, _ := windows.MessageBox(0, text, title, flags)
	return ret
}
