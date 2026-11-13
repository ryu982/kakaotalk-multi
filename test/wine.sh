#!/bin/bash
# 가짜 KakaoTalk.exe(test/fakekakao)로 런처 동작을 wine에서 확인한다.
# 필요: go, wine, xvfb-run.  사용: test/wine.sh
set -eu
cd "$(dirname "$0")/.."
work=$(mktemp -d)
trap 'wineserver -k 2>/dev/null || true; rm -rf "$work"' EXIT
export GOOS=windows GOARCH=amd64
go build -o "$work/KakaoTalkMulti.exe" .
go build -o "$work/KakaoTalk.exe" ./test/fakekakao
unset GOOS GOARCH

export WINEDEBUG=-all WINEPREFIX="$work/prefix" LANG=C.UTF-8
cd "$work"
xvfb-run -a bash -c '
  wineboot -i >/dev/null 2>&1
  wine KakaoTalk.exe & sleep 4
  wine KakaoTalk.exe && { echo "FAIL: 가짜 카카오톡이 중복 실행을 막지 않음"; exit 1; }
  wine KakaoTalkMulti.exe   # 2개째
  wine KakaoTalkMulti.exe   # 3개째
  n=$(wine tasklist 2>/dev/null | grep -ci "^KakaoTalk.exe")
  cat fake.log
  [ "$n" = 3 ] && echo "PASS: 카카오톡 $n개 실행 중" || { echo "FAIL: $n개 실행 중(기대 3)"; exit 1; }
'
