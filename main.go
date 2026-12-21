//go:build windows

// KakaoTalkMulti는 실행 중인 카카오톡 PC판 옆에 카카오톡을 하나 더 띄운다.
//
// 카카오톡은 시작할 때 중복 실행 방지용 이름 붙은 객체가 이미 있으면 "이미 실행 중"으로
// 보고 바로 종료한다. 실행 중인 카카오톡이 쥐고 있는 그 객체의 핸들을 닫아 이름을
// 없앤 뒤 카카오톡을 새로 실행한다. 실행할 때마다 창이 하나씩 늘어난다.
//   - ~25.x(KakaoTalk.exe): 세마포어 {97C4DDD9-D36D-48b5-BB47-2C8299BA7D1E}
//   - 26.x(KakaoTalkUI.exe, Qt6): Qt SingleApplication의 공유 메모리 qipc_sharedmemory_…
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	appTitle = "카카오톡 멀티 실행"

	// 26.x부터 카카오톡은 사용자 폴더(%LocalAppData%\Programs\Kakao\KakaoTalk\bin)에
	// KakaoTalkUI.exe로 설치된다. 그 전 버전은 Program Files 아래 KakaoTalk.exe.
	newExe    = "KakaoTalkUI.exe"
	legacyExe = "KakaoTalk.exe"

	// ~25.x 카카오톡이 중복 실행을 막는 세마포어 이름에 들어 있는 GUID.
	lockGUID = "97C4DDD9-D36D-48B5-BB47-2C8299BA7D1E"

	// 26.x 카카오톡이 쓰는 Qt SingleApplication은 QSharedMemory 블록을 만들 수 있으면
	// 첫 번째 실행, 이미 있으면 두 번째 실행으로 보고 기존 창에 알린 뒤 종료한다.
	// 블록의 Windows 이름은 "qipc_sharedmemory_" + 앱별 해시다.
	qtSharedMemoryPrefix = `\qipc_sharedmemory_`

	// 핸들 값은 4의 배수이고 낮은 값부터 재사용된다. 잠금 객체는 시작 직후
	// 만들어져 값이 작으므로 이 범위면 충분하다.
	maxHandleValue = 0x100000

	// 새 카카오톡이 창을 띄우기를 기다리는 최대 시간. 26.x는 켜지는 데 6초쯤 걸린다.
	// 그 전에 종료되면 중복 실행으로 걸러진 것으로 본다.
	startupTimeout = 60 * time.Second
)

// 카카오톡 실행파일 이름(우선순위 순).
var targetExes = []string{newExe, legacyExe}

// 설치 폴더(…\Kakao\KakaoTalk) 기준 실행파일 상대 경로(우선순위 순).
var installRelPaths = []string{filepath.Join("bin", newExe), newExe, legacyExe}

// 이름을 조회할 객체 종류. File(파이프) 핸들은 이름 조회가 멈출 수 있어 제외한다.
var namedTypes = map[string]bool{"Semaphore": true, "Mutant": true, "Event": true, "Section": true}

var procNtQueryObject = windows.NewLazySystemDLL("ntdll.dll").NewProc("NtQueryObject")

const (
	objectNameInformation = 1
	objectTypeInformation = 2
)

func main() {
	var list, elevated, showVersion, noUpdate, forceUpdate, updateOnly, postUpdate bool
	var exeArg string
	for _, a := range os.Args[1:] {
		switch strings.ToLower(strings.TrimLeft(a, "/-")) {
		case "list":
			list = true
		case "elevated":
			elevated = true
		case "version":
			showVersion = true
		case "no-update":
			noUpdate = true
		case "update", "check-update":
			forceUpdate = true
		case "update-only":
			updateOnly = true
			forceUpdate = true
		case "post-update":
			postUpdate = true
		default:
			exeArg = a
		}
	}
	if v := strings.TrimSpace(os.Getenv(envNoUpdate)); v == "1" || strings.EqualFold(v, "true") {
		noUpdate = true
	}

	selfPath, _ := os.Executable()

	openLog()
	defer closeLog()
	logf("시작: v%s %q (관리자 권한 %v)", appVersion, os.Args, windows.GetCurrentProcessToken().IsElevated())

	// 이전 잠수함 패치에서 남은 .old / .new 잔여 파일을 조용히 정리한다.
	cleanupOldBinaries(selfPath)

	if showVersion {
		messageBox(fmt.Sprintf("%s v%s", appTitle, appVersion), windows.MB_OK|windows.MB_ICONINFORMATION)
		return
	}

	if updateOnly {
		ctx, cancel := context.WithTimeout(context.Background(), updateCheckTimeout+updateDownloadTimeout)
		defer cancel()
		res := <-startSubmarineUpdate(ctx, selfPath, true)
		if res.Err != nil {
			os.Exit(1)
		}
		return
	}

	pids, err := kakaoPIDs()
	if err != nil {
		fail("프로세스 목록을 읽지 못했습니다.", err)
	}
	for _, pid := range pids {
		logf("실행 중인 카카오톡: PID %d %s", pid, imagePath(pid))
	}
	if list {
		writeDiagnostics(pids)
		return
	}

	exe := locateKakaoTalk(exeArg, pids)
	logf("실행파일: %q", exe)
	if exe == "" {
		fail("카카오톡 실행파일(KakaoTalkUI.exe 또는 KakaoTalk.exe)을 찾지 못했습니다.\n\n카카오톡을 먼저 실행한 뒤 다시 실행하거나,\n이 파일을 카카오톡 실행파일이 있는 폴더에 넣고 실행해 주세요.", nil)
	}

	released := 0
	for _, pid := range pids {
		closed, err := releaseLock(pid)
		logf("잠금 해제: PID %d, 닫은 핸들 %d개, 오류 %v", pid, closed, err)
		released += closed
		if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			// 카카오톡이 관리자 권한으로 떠 있으면 같은 권한이 있어야 핸들을 닫을 수 있다.
			if elevated || windows.GetCurrentProcessToken().IsElevated() {
				fail("실행 중인 카카오톡에 접근할 수 없습니다.", err)
			}
			logf("관리자 권한으로 다시 실행")
			if err := relaunchElevated(selfPath); err != nil {
				fail("실행 중인 카카오톡이 관리자 권한으로 켜져 있어 관리자 권한이 필요합니다.", err)
			}
			return
		}
	}

	// 카카오톡 실행을 지연시키지 않도록 잠수함 패치는 백그라운드에서 병렬 진행한다.
	var updateCtx context.Context
	var cancelUpdate context.CancelFunc
	var updateCh <-chan updateResult
	if !noUpdate {
		updateCtx, cancelUpdate = context.WithTimeout(context.Background(), updateCheckTimeout+updateDownloadTimeout)
		defer cancelUpdate()
		updateCh = startSubmarineUpdate(updateCtx, selfPath, forceUpdate)
	}

	proc, err := start(exe)
	logf("카카오톡 실행: 핸들 %v, 오류 %v", proc, err)
	if err != nil {
		fail("카카오톡을 실행하지 못했습니다.\n"+exe, err)
	}
	if proc == 0 || len(pids) == 0 {
		waitSubmarineUpdate(updateCh)
		return // 첫 번째 카카오톡이면 확인할 것이 없다.
	}
	defer windows.CloseHandle(proc)

	if waitStartup(proc) {
		waitSubmarineUpdate(updateCh)
		return
	}
	var code uint32
	windows.GetExitCodeProcess(proc, &code)
	// 스스로 재시작(업데이트 등)한 경우를 구분하기 위해 개수를 다시 센다.
	time.Sleep(1500 * time.Millisecond)
	after, err := kakaoPIDs()
	logf("새 카카오톡이 바로 종료됨: 종료 코드 %d, 이후 카카오톡 %d개(전 %d개)", code, len(after), len(pids))
	if err == nil && len(after) > len(pids) {
		waitSubmarineUpdate(updateCh)
		return
	}

	// 카카오톡 업데이트로 실패했을 때 새 패치가 있으면 즉시 적용해 1회 자동 재시도한다.
	if !noUpdate && !postUpdate {
		res := waitSubmarineUpdate(updateCh)
		if !res.Checked {
			retryCtx, retryCancel := context.WithTimeout(context.Background(), updateCheckTimeout+updateDownloadTimeout)
			res = <-startSubmarineUpdate(retryCtx, selfPath, true)
			retryCancel()
		}
		if res.Updated {
			logf("잠수함 패치 적용(v%s → v%s): 새 버전으로 자동 재실행", appVersion, res.NewVersion)
			if err := relaunchUpdated(selfPath, exeArg, elevated); err == nil {
				return
			} else {
				logf("새 버전 자동 재실행 실패: %v", err)
			}
		}
	}

	msg := "새 카카오톡이 바로 종료되었습니다.\n"
	if released == 0 {
		msg += "실행 중인 카카오톡에서 중복 실행 방지 객체를 찾지 못했습니다.\n"
	}
	msg += "카카오톡 업데이트로 중복 실행 방지 방식이 바뀌었을 수 있습니다.\n\n원인 확인용 진단 파일을 만들까요?"
	if ask(msg) {
		writeDiagnostics(pids)
	}
}

func waitSubmarineUpdate(ch <-chan updateResult) updateResult {
	if ch == nil {
		return updateResult{}
	}
	return <-ch
}

var logFile *os.File

// openLog는 %TEMP%\KakaoTalkMulti.log에 실행 기록을 덧붙인다. 1MB를 넘으면 새로 쓴다.
func openLog() {
	path := filepath.Join(os.TempDir(), "KakaoTalkMulti.log")
	flag := os.O_CREATE | os.O_WRONLY | os.O_APPEND
	if st, err := os.Stat(path); err == nil && st.Size() > 1<<20 {
		flag = os.O_CREATE | os.O_WRONLY | os.O_TRUNC
	}
	logFile, _ = os.OpenFile(path, flag, 0o644)
}

func closeLog() {
	if logFile != nil {
		logFile.Close()
	}
}

func logf(format string, args ...any) {
	if logFile == nil {
		return
	}
	fmt.Fprintf(logFile, "%s [%d] %s\r\n", time.Now().Format("2006-01-02 15:04:05.000"),
		os.Getpid(), fmt.Sprintf(format, args...))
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
		if e.ProcessID == self || !isKakaoExe(windows.UTF16ToString(e.ExeFile[:])) {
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

func isKakaoExe(name string) bool {
	return slices.ContainsFunc(targetExes, func(t string) bool { return strings.EqualFold(name, t) })
}

// locateKakaoTalk은 실행할 카카오톡 실행파일 경로를 찾는다. 못 찾으면 빈 문자열.
// 순서: 인자 → 실행 중인 카카오톡 → 이 파일과 같은 폴더 → 설치 정보(레지스트리) → 기본 설치 폴더.
func locateKakaoTalk(arg string, pids []uint32) string {
	candidates := []string{arg}
	for _, pid := range pids {
		candidates = append(candidates, imagePath(pid))
	}
	if self, err := os.Executable(); err == nil {
		dir := filepath.Dir(self)
		for _, rel := range installRelPaths {
			candidates = append(candidates, filepath.Join(dir, rel))
		}
	}
	candidates = append(candidates, registeredPaths()...)
	candidates = append(candidates, defaultPaths()...)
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

// defaultPaths는 기본 설치 폴더 기준 실행파일 후보를 돌려준다.
func defaultPaths() []string {
	var bases, paths []string
	if local := os.Getenv("LocalAppData"); local != "" {
		bases = append(bases, filepath.Join(local, "Programs")) // 26.x 이후 기본 설치 위치
	}
	for _, env := range []string{"ProgramFiles(x86)", "ProgramFiles", "ProgramW6432", "LocalAppData"} {
		if base := os.Getenv(env); base != "" {
			bases = append(bases, base)
		}
	}
	for _, base := range bases {
		for _, rel := range installRelPaths {
			paths = append(paths, filepath.Join(base, "Kakao", "KakaoTalk", rel))
		}
	}
	return paths
}

// registeredPaths는 프로그램 추가/제거 목록에 등록된 카카오톡의 실행파일 경로를 돌려준다.
// 26.x 설치본은 HKCU\…\Uninstall\Talk 아래 DisplayIcon에 KakaoTalkUI.exe 경로를 남긴다.
func registeredPaths() []string {
	const uninstall = `Software\Microsoft\Windows\CurrentVersion\Uninstall`
	var paths []string
	for _, root := range []registry.Key{registry.CURRENT_USER, registry.LOCAL_MACHINE} {
		for _, view := range []uint32{registry.WOW64_64KEY, registry.WOW64_32KEY} {
			parent, err := registry.OpenKey(root, uninstall, registry.ENUMERATE_SUB_KEYS|view)
			if err != nil {
				continue
			}
			names, _ := parent.ReadSubKeyNames(-1)
			parent.Close()
			for _, name := range names {
				k, err := registry.OpenKey(root, uninstall+`\`+name, registry.QUERY_VALUE|view)
				if err != nil {
					continue
				}
				publisher, _, _ := k.GetStringValue("Publisher")
				icon, _, _ := k.GetStringValue("DisplayIcon")
				location, _, _ := k.GetStringValue("InstallLocation")
				k.Close()
				if !strings.Contains(strings.ToLower(publisher), "kakao") {
					continue
				}
				if exe := iconPath(icon); isKakaoExe(filepath.Base(exe)) {
					paths = append(paths, exe)
				}
				if location = strings.Trim(strings.TrimSpace(location), `"`); location != "" {
					for _, rel := range installRelPaths {
						paths = append(paths, filepath.Join(location, rel))
					}
				}
			}
		}
	}
	return paths
}

// iconPath는 DisplayIcon 값(`"C:\…\KakaoTalkUI.exe",0` 꼴)에서 따옴표와 아이콘 번호를 뗀다.
func iconPath(v string) string {
	if i := strings.LastIndex(v, ","); i > strings.LastIndex(v, `\`) {
		v = v[:i]
	}
	return strings.Trim(strings.TrimSpace(v), `"`)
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
		typ := objectType(dup)
		if !namedTypes[typ] || !isLockObject(typ, objectName(dup)) {
			return false
		}
		closed++
		return true
	})
	return closed, err
}

// isLockObject는 카카오톡이 중복 실행을 막는 데 쓰는 객체인지 판단한다.
func isLockObject(typ, name string) bool {
	if strings.Contains(strings.ToUpper(name), lockGUID) {
		return true // ~25.x 세마포어
	}
	// 26.x: 같은 이름의 qipc_systemsem_ 세마포어는 블록 접근용 잠금일 뿐이라 그대로 둔다.
	return typ == "Section" && strings.Contains(name, qtSharedMemoryPrefix)
}

// waitStartup은 새 카카오톡이 창을 띄우면(또는 startupTimeout 동안 살아 있으면) true,
// 그 전에 종료되면 false를 돌려준다.
func waitStartup(proc windows.Handle) bool {
	pid, _ := windows.GetProcessId(proc)
	began := time.Now()
	for time.Since(began) < startupTimeout {
		if ev, _ := windows.WaitForSingleObject(proc, 500); ev == windows.WAIT_OBJECT_0 {
			return false
		}
		if hasVisibleWindow(pid) {
			logf("새 카카오톡 창이 %.1f초 만에 뜸: 성공", time.Since(began).Seconds())
			return true
		}
	}
	logf("새 카카오톡이 %v 넘게 살아 있음(창은 못 찾음): 성공으로 봄", startupTimeout)
	return true
}

var (
	enumPID   uint32
	enumFound bool
	// NewCallback은 만들 수 있는 개수에 한도가 있어 하나만 만들어 재사용한다.
	enumWindowsProc = windows.NewCallback(func(h windows.HWND, _ uintptr) uintptr {
		var pid uint32
		if _, err := windows.GetWindowThreadProcessId(h, &pid); err == nil && pid == enumPID && windows.IsWindowVisible(h) {
			enumFound = true
			return 0 // 찾았으면 열거를 멈춘다.
		}
		return 1
	})
)

// hasVisibleWindow는 pid 프로세스에 보이는 최상위 창이 있는지 확인한다.
func hasVisibleWindow(pid uint32) bool {
	enumPID, enumFound = pid, false
	windows.EnumWindows(enumWindowsProc, nil) // 콜백이 0을 돌려 멈추면 오류가 나므로 무시한다.
	return enumFound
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
	// 26.x 바로가기는 bin 폴더가 아니라 설치 폴더를 작업 폴더로 쓴다. 같게 맞춘다.
	wd := filepath.Dir(exe)
	if strings.EqualFold(filepath.Base(wd), "bin") {
		wd = filepath.Dir(wd)
	}
	dir, err := windows.UTF16PtrFromString(wd)
	if err != nil {
		return 0, err
	}
	var si windows.StartupInfo
	si.Cb = uint32(unsafe.Sizeof(si))
	var pi windows.ProcessInformation
	if err := windows.CreateProcess(nil, cmdLine, nil, nil, false, 0, nil, dir, &si, &pi); err != nil {
		logf("CreateProcess 실패(%v): 셸 실행으로 대신 띄움", err)
		file, _ := windows.UTF16PtrFromString(exe)
		if windows.ShellExecute(0, nil, file, nil, dir, windows.SW_SHOWNORMAL) != nil {
			return 0, err
		}
		return 0, nil
	}
	windows.CloseHandle(pi.Thread)
	return pi.Process, nil
}

func relaunchElevated(selfPath string) error {
	if selfPath == "" {
		var err error
		if selfPath, err = os.Executable(); err != nil {
			return err
		}
	}
	verb, _ := windows.UTF16PtrFromString("runas")
	file, err := windows.UTF16PtrFromString(selfPath)
	if err != nil {
		return err
	}
	args, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(append(os.Args[1:], "/elevated")))
	if err != nil {
		return err
	}
	return windows.ShellExecute(0, verb, file, args, nil, windows.SW_SHOWNORMAL)
}

func relaunchUpdated(selfPath, exeArg string, elevated bool) error {
	file, err := windows.UTF16PtrFromString(selfPath)
	if err != nil {
		return err
	}
	var argv []string
	if exeArg != "" {
		argv = append(argv, exeArg)
	}
	if elevated {
		argv = append(argv, "/elevated")
	}
	argv = append(argv, "/post-update", "/no-update")
	args, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(argv))
	if err != nil {
		return err
	}
	return windows.ShellExecute(0, nil, file, args, nil, windows.SW_SHOWNORMAL)
}

// writeDiagnostics는 카카오톡이 쥔 이름 붙은 객체(동기화 객체·공유 메모리·파일·파이프) 목록과
// 최근 실행 기록을 파일로 남기고 연다. 파일·파이프는 잠금 파일이나 로컬 서버 방식을 찾기 위해 넣는다.
func writeDiagnostics(pids []uint32) {
	var b strings.Builder
	b.WriteString("\xef\xbb\xbf") // 메모장이 UTF-8로 읽도록 BOM을 붙인다.
	fmt.Fprintf(&b, "%s v%s 진단 (%s)\r\n찾는 이름: %s\r\n", appTitle, appVersion, time.Now().Format("2006-01-02 15:04:05"), lockGUID)
	if len(pids) == 0 {
		b.WriteString("\r\n실행 중인 카카오톡이 없습니다.\r\n")
	}
	for _, pid := range pids {
		fmt.Fprintf(&b, "\r\n[PID %d] %s\r\n", pid, imagePath(pid))
		timeouts := 0
		err := forEachHandle(pid, func(v uintptr, dup windows.Handle) bool {
			typ := objectType(dup)
			var name string
			switch {
			case namedTypes[typ]:
				name = objectName(dup)
			case typ == "File" && timeouts < maxFileTimeouts:
				var ok bool
				if name, ok = withTimeout(fileQueryTimeout, func() string { return fileName(dup) }); !ok {
					timeouts++
					name = "(이름 조회 시간 초과)"
				}
			}
			if name != "" {
				fmt.Fprintf(&b, "  0x%04X  %-9s  %s\r\n", v, typ, name)
			}
			return false
		})
		if err != nil {
			fmt.Fprintf(&b, "  핸들을 읽지 못했습니다: %v\r\n", err)
		}
		if timeouts >= maxFileTimeouts {
			b.WriteString("  (시간 초과가 잦아 나머지 파일·파이프 이름은 건너뜀)\r\n")
		}
	}
	if logFile != nil {
		if data, err := os.ReadFile(logFile.Name()); err == nil {
			lines := strings.Split(strings.TrimRight(string(data), "\r\n"), "\r\n")
			b.WriteString("\r\n[최근 실행 기록]\r\n")
			for _, l := range lines[max(0, len(lines)-60):] {
				b.WriteString("  " + l + "\r\n")
			}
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

const (
	fileQueryTimeout = 300 * time.Millisecond
	maxFileTimeouts  = 5
)

// withTimeout은 f를 d 안에 끝나면 그 결과를 돌려준다. 동기 파이프 등은 이름 조회가
// 멈출 수 있어 별도 고루틴에서 돌리고, 시간을 넘기면 기다리지 않고 넘어간다.
func withTimeout(d time.Duration, f func() string) (string, bool) {
	ch := make(chan string, 1)
	go func() { ch <- f() }()
	select {
	case s := <-ch:
		return s, true
	case <-time.After(d):
		return "", false
	}
}

// fileName은 파일 핸들이 가리키는 디스크 파일 경로나 파이프 이름을 돌려준다.
func fileName(h windows.Handle) string {
	t, err := windows.GetFileType(h)
	if err != nil {
		return ""
	}
	switch t {
	case windows.FILE_TYPE_DISK:
		buf := make([]uint16, windows.MAX_LONG_PATH)
		n, err := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), 0)
		if err != nil || int(n) >= len(buf) {
			return ""
		}
		return strings.TrimPrefix(windows.UTF16ToString(buf[:n]), `\\?\`)
	case windows.FILE_TYPE_PIPE:
		return objectName(h)
	}
	return ""
}

func fail(msg string, err error) {
	if err != nil {
		msg += "\n\n" + err.Error()
	}
	logf("실패: %s", strings.ReplaceAll(msg, "\n", " "))
	messageBox(msg, windows.MB_OK|windows.MB_ICONERROR)
	os.Exit(1)
}

func ask(msg string) bool {
	return messageBox(msg, windows.MB_YESNO|windows.MB_ICONWARNING) == 6 // IDYES
}

// messageBox는 안내창을 맨 위에 띄운다. 새로 띄운 카카오톡이 기존 창을 앞으로
// 가져오면 이 프로그램은 포그라운드 권한을 잃어 안내창이 뒤에 숨을 수 있다.
func messageBox(msg string, flags uint32) int32 {
	text, _ := windows.UTF16PtrFromString(msg)
	title, _ := windows.UTF16PtrFromString(appTitle)
	ret, _ := windows.MessageBox(0, text, title, flags|windows.MB_SETFOREGROUND|windows.MB_TOPMOST)
	return ret
}
