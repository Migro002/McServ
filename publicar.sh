#!/bin/sh
# Prueba, compila y empaqueta la versión que dice appVersion en main.go: deja todo en dist/<versión>/.
set -eu
cd "$(dirname "$0")"
v=$(sed -n 's/^const appVersion = "\(.*\)"$/\1/p' main.go)
[ -n "$v" ] || { echo "no encontré appVersion en main.go" >&2; exit 1; }
out=dist/$v
[ ! -e "$out" ] || { echo "$out ya existe: sube appVersion en main.go o borra esa carpeta" >&2; exit 1; }
go vet . && go test .
mkdir -p "$out"
tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT
export CGO_ENABLED=0 GOARCH=amd64
GOOS=linux go build -trimpath -ldflags="-s -w" -o "$tmp/mcserv" .
GOOS=windows go build -trimpath -ldflags="-s -w" -o "$tmp/mcserv-cli.exe" .
cp LICENSE-lucide.txt "$tmp"
tar -C "$tmp" --owner=0 --group=0 -czf "$out/mcserv-$v-linux.tar.gz" mcserv LICENSE-lucide.txt
(cd "$tmp" && zip -qX w.zip mcserv-cli.exe LICENSE-lucide.txt)
mv "$tmp/w.zip" "$out/mcserv-$v-windows.zip"
ls -l "$out"
