#!/bin/sh
set -eu
out=${1:-./dist}
mkdir -p "$out"
out=$(cd "$out" && pwd)
cd "$(dirname "$0")"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
export GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local CGO_ENABLED=0
go test -mod=vendor ./...
if [ "$(go env GOHOSTOS)" != linux ]; then
  GOOS=linux GOARCH=amd64 go test -mod=vendor -c -o "$work/linux.test" .
fi
python_cmd=${PYTHON:-python3}
GOOS=windows GOARCH=amd64 go build -buildvcs=false -mod=vendor -trimpath -ldflags='-H=windowsgui -s -w' -o "$work/SCOPAgent.exe" .
"$python_cmd" embed_icon.py "$work/SCOPAgent.exe" assets/icon.ico
"$python_cmd" verify_icon.py "$work/SCOPAgent.exe" assets/icon.ico
GOOS=linux GOARCH=amd64 go build -buildvcs=false -mod=vendor -trimpath -ldflags='-s -w' -o "$work/SCOPAgent.bin" .
mv "$work/SCOPAgent.exe" "$work/SCOPAgent.bin" "$out/"
