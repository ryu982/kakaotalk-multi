# 카카오톡 멀티 실행 (KakaoTalkMulti)

Windows용 카카오톡 PC판을 여러 개 띄우는 실행파일입니다.

## 사용법

1. [`dist/KakaoTalkMulti.exe`](dist/KakaoTalkMulti.exe)를 내려받아 바탕화면 등 편한 곳에 둡니다. (설치 불필요)
2. 더블클릭할 때마다 카카오톡이 **하나씩 더** 실행됩니다. 카카오톡이 꺼져 있으면 첫 번째 카카오톡을 켭니다.
3. 새로 뜬 창에서는 다른 계정으로 로그인합니다.

- 성공하면 새 카카오톡 창이 뜨는 것을 확인한 뒤 조용히 종료됩니다. 26.x는 창이 뜨기까지 20초쯤 걸립니다.
- 서명이 없는 파일이라 처음 실행할 때 Windows SmartScreen 경고가 뜨면 `추가 정보 → 실행`을 누릅니다.
- 카카오톡 실행파일은 실행 중인 카카오톡 → 이 파일과 같은 폴더 → 프로그램 설치 정보(레지스트리) → 기본 설치 폴더 순으로 찾습니다.
  - 26.x 이후: `%LocalAppData%\Programs\Kakao\KakaoTalk\bin\KakaoTalkUI.exe`
  - 이전 버전: `C:\Program Files (x86)\Kakao\KakaoTalk\KakaoTalk.exe`
- 그래도 찾지 못하면 카카오톡을 먼저 켠 뒤 실행하거나, 이 파일을 카카오톡 실행파일과 같은 폴더에 넣어 실행합니다.

## 동작 원리

카카오톡은 시작할 때 중복 실행 방지용 이름 붙은 객체가 이미 있으면 "이미 실행 중"으로 보고 종료합니다.
이 프로그램은 실행 중인 카카오톡이 쥔 그 객체의 핸들을 닫아 이름을 없앤 뒤 카카오톡을 새로 실행합니다.

| 버전 | 실행파일 | 중복 실행 방지 객체 |
|---|---|---|
| 26.x (Qt6) | `KakaoTalkUI.exe` | Qt SingleApplication 공유 메모리 `qipc_sharedmemory_…` (Section) |
| ~25.x | `KakaoTalk.exe` | 세마포어 `{97C4DDD9-D36D-48b5-BB47-2C8299BA7D1E}` |

카카오톡 파일은 수정하지 않으며 관리자 권한도 필요 없습니다.
(카카오톡이 관리자 권한으로 켜져 있을 때만 권한 상승을 묻습니다.)

## 한계

- 비공식 도구입니다. 카카오톡 업데이트로 중복 실행 방지 방식이 바뀌면 동작하지 않을 수 있습니다.
  이 경우 "새 카카오톡이 바로 종료되었습니다" 안내가 뜨고, `예`를 누르면 원인 확인용 진단 파일을 만듭니다.
  (`KakaoTalkMulti.exe /list`로도 만들 수 있습니다.) 진단 파일에는 카카오톡이 쥔 이름 붙은 동기화 객체·공유 메모리·파일·파이프와 최근 실행 기록이 담깁니다.
- 실행할 때마다 단계별 기록을 `%TEMP%\KakaoTalkMulti.log`에 남깁니다.
- 26.x는 실제 카카오톡 26.10.0.492에서 2개 동시 실행을 확인했습니다.
- ~25.x는 실제 카카오톡이 아니라 같은 방식으로 중복 실행을 막는 모의 프로그램으로 검증했습니다(`test/wine.sh`).
  세마포어 이름의 출처는 [Blue-B/KakaoTalk-Multi-Instance](https://github.com/Blue-B/KakaoTalk-Multi-Instance)입니다.
- Microsoft Store판 카카오톡과 macOS는 지원하지 않습니다.

## 빌드

Go 1.24 이상.

```bash
GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "-s -w -H windowsgui" -o dist/KakaoTalkMulti.exe .
```
