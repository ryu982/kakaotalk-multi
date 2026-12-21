# 카카오톡 멀티 실행 (KakaoTalkMulti)

<p align="center">
  <img src="assets/icon.png" alt="카카오톡 멀티 실행 아이콘" width="96" height="96">
</p>

Windows용 카카오톡 PC판을 여러 개 띄우는 실행파일입니다.

## 설치 및 사용법

### 설치파일로 설치 (권장)

1. [최신 릴리스](https://github.com/ryu982/kakaotalk-multi/releases/latest)에서 **`KakaoTalkMultiSetup.exe`**를 내려받아 실행합니다.
   - 관리자 권한 없이 현재 사용자 폴더(`%LocalAppData%\Programs\KakaoTalkMulti`)에 설치되며, 바탕화면과 시작 메뉴에 바로가기가 생성됩니다.
   - 제어판 / Windows `설치된 앱`에서 언제든 깔끔하게 제거할 수 있습니다.
2. 바탕화면 또는 시작 메뉴의 **카카오톡 멀티 실행** 아이콘을 더블클릭할 때마다 카카오톡이 **하나씩 더** 실행됩니다. 카카오톡이 꺼져 있으면 첫 번째 카카오톡을 켭니다.
3. 새로 뜬 창에서는 다른 계정으로 로그인합니다.

### 단독 실행파일 (무설치)

- 설치 없이 쓰고 싶다면 [최신 릴리스](https://github.com/ryu982/kakaotalk-multi/releases/latest)의 `KakaoTalkMulti.exe`(또는 [`dist/KakaoTalkMulti.exe`](dist/KakaoTalkMulti.exe))를 내려받아 원하는 폴더에 두고 실행할 수 있습니다.

### 안내

- 성공하면 새 카카오톡 창이 뜨는 것을 확인한 뒤 조용히 종료됩니다. 26.x는 창이 뜨기까지 20초쯤 걸립니다.
- 코드 서명이 없는 파일이라 처음 실행할 때 Windows SmartScreen 경고가 뜨면 `추가 정보 → 실행`을 누릅니다.
- 카카오톡 실행파일은 실행 중인 카카오톡 → 이 파일과 같은 폴더 → 프로그램 설치 정보(레지스트리) → 기본 설치 폴더 순으로 찾습니다.
  - 26.x 이후: `%LocalAppData%\Programs\Kakao\KakaoTalk\bin\KakaoTalkUI.exe`
  - 이전 버전: `C:\Program Files (x86)\Kakao\KakaoTalk\KakaoTalk.exe`
- 그래도 찾지 못하면 카카오톡을 먼저 켠 뒤 실행하거나, 이 파일을 카카오톡 실행파일과 같은 폴더에 넣어 실행합니다.

## 잠수함 패치 (자동 업데이트)

별도의 업데이트 안내창이나 재설치 과정 없이 백그라운드에서 조용히 최신 버전을 유지합니다.

- 실행 시 카카오톡을 먼저 띄운 뒤, 백그라운드에서 GitHub Releases의 `update.json`을 확인합니다(최소 15분 간격).
- 새 버전이 있으면 `KakaoTalkMulti.exe`를 내려받아 **HTTPS 호스트 검증 + PE 실행파일 확인 + SHA-256 해시 일치 검증**을 통과한 경우에만 실행 중인 바이너리를 원자적으로 교체합니다.
- 이전 바이너리 백업(`.old`)은 다음 실행 시 자동으로 정리되며, 설치본이라면 Windows `설치된 앱`의 버전 표시도 함께 갱신됩니다.
- 카카오톡 업데이트로 실행이 막힌 경우 새 패치가 배포돼 있으면 즉시 적용한 뒤 1회 자동 재실행합니다.
- 오프라인이거나 네트워크 오류가 발생해도 사용자에게 방해 창을 띄우지 않고 기존 기능만 정상 수행합니다.

### 실행 옵션

| 옵션 | 설명 |
|---|---|
| `/version` | 현재 버전을 표시합니다. |
| `/update` | 쿨다운을 무시하고 즉시 업데이트를 확인하면서 카카오톡을 실행합니다. |
| `/update-only` | 카카오톡을 띄우지 않고 조용히 업데이트만 확인·적용합니다. |
| `/no-update` | 이번 실행에서 잠수함 패치를 건너뜁니다. (`KAKAOTALK_MULTI_NO_UPDATE=1` 환경변수 지원) |
| `/list` | 원인 확인용 진단 파일(`%TEMP%\KakaoTalkMulti_진단.txt`)을 생성합니다. |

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

## 빌드 및 배포

필요 도구: Go 1.24 이상, [Inno Setup 6](https://jrsoftware.org/isinfo.php) (`winget install --id JRSoftware.InnoSetup --scope user`).

```powershell
# 실행파일(아이콘·리소스 포함) + 설치파일(KakaoTalkMultiSetup.exe) + update.json 일괄 빌드
.\scripts\build.ps1 -Version 1.0.0
```

GitHub에 버전 태그(`v1.0.0` 등)를 푸시하면 `.github/workflows/release.yml`이 자동으로 테스트, 바이너리·설치파일 빌드, `update.json` 생성 및 GitHub Release 배포를 수행합니다.
