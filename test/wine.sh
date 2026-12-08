#!/bin/bash
# 가짜 카카오톡(test/fakekakao)으로 런처 동작을 wine에서 확인한다.
#   - 구버전 배치: 런처와 같은 폴더의 KakaoTalk.exe
#   - 26.x 배치: kakao/bin/KakaoTalkUI.exe (실행 중인 프로세스에서 경로를 찾는다)
# 필요: go, wine, xvfb-run.  사용: test/wine.sh
set -eu
cd "$(dirname "$0")/.."
work=$(mktemp -d)
trap 'wineserver -k 2>/dev/null || true; rm -rf "$work"' EXIT
export GOOS=windows GOARCH=amd64
go build -o "$work/KakaoTalkMulti.exe" .
go build -o "$work/fake.exe" ./test/fakekakao
unset GOOS GOARCH

export WINEDEBUG=-all WINEPREFIX="$work/prefix" LANG=C.UTF-8
cd "$work"
xvfb-run -a bash -c '
  set -u
  wineboot -i >/dev/null 2>&1
  check() { # $1: 가짜 카카오톡 경로
    name=$(basename "$1")
    wine "$1" & sleep 4
    wine "$1" && { echo "FAIL: 가짜 카카오톡이 중복 실행을 막지 않음"; exit 1; }
    wine KakaoTalkMulti.exe   # 2개째
    wine KakaoTalkMulti.exe   # 3개째
    n=$(wine tasklist 2>/dev/null | grep -ci "^$name")
    [ "$n" = 3 ] && echo "PASS: $name $n개 실행 중" || { cat "$(dirname "$1")/fake.log"; echo "FAIL: $name $n개 실행 중(기대 3)"; exit 1; }
    wineserver -k; wineboot -i >/dev/null 2>&1
  }
  cp fake.exe KakaoTalk.exe && check KakaoTalk.exe && rm KakaoTalk.exe
  mkdir -p kakao/bin && cp fake.exe kakao/bin/KakaoTalkUI.exe && check kakao/bin/KakaoTalkUI.exe
'
