#!/bin/sh
# Build one service for the Echo and install it over ADB, announcing the
# restart to vigia so the planned restart is recorded but not alerted.
#   ECHO_SERIAL=<adb serial> tools/deploy.sh puente|vigia|ota
# ECHO_SERIAL is read from the environment only: this repository is
# public, so no serial is written into it.
set -eu
SVC=${1:?usage: deploy.sh puente|vigia|ota}
SERIAL="${ECHO_SERIAL:?set ECHO_SERIAL to the ADB serial of the Echo (adb devices); it is not kept in this repository}"
GO=$HOME/.local/share/go-echo/go1.27.4/bin/go
ROOT=$(cd "$(dirname "$0")/.." && pwd)
D=/data/libreecho/local/services/$SVC
OUT=$(mktemp -d)
trap 'rm -rf "$OUT"' EXIT
case "$SVC" in
	puente|vigia) (cd "$ROOT/$SVC" && GOTOOLCHAIN=local CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7 "$GO" build -buildvcs=false -trimpath -o "$OUT/$SVC" .) ;;
	ota) "$ROOT/tools/ota-release.sh" --build-agent >/dev/null && cp "$ROOT/dist/ota" "$OUT/ota" ;;
	*) echo "unknown service $SVC" >&2; exit 1 ;;
esac
adb -s "$SERIAL" push "$OUT/$SVC" "$D/$SVC.new" >/dev/null
adb -s "$SERIAL" shell "chmod 755 $D/$SVC.new && echo $SVC \$((\$(date +%s)+180)) >> /data/libreecho/local/vigia/planned && mv $D/$SVC.new $D/$SVC && kill \$(pidof $SVC) 2>/dev/null; sleep 8; grep service.$SVC= /run/libreecho/local.status"
