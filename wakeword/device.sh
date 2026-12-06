#!/bin/sh
# Wake word operations on the Echo, with the checks this project learned the
# hard way. Config only: nothing here touches the bootloader or reflashes.
#
#   status                       what waked runs and which classifier is staged
#   capture [seconds]            record what the DETECTOR hears, into data/real/
#   install <model.onnx> <name>  stage a classifier as the second wake word
#   rollback                     stop listening for the second word
#
# ECHO_SERIAL must hold the ADB serial of the Echo (adb devices). It is read
# from the environment only: this repository is public, so no serial is
# written into it.
#
# Why each check is here:
#   - The classifier filename must be alexa_v0.1.onnx: second_model_root() in
#     /etc/init.d/libreecho-waked.init demands that exact regular file and
#     rejects a symlink. So the name proves nothing about the contents, and on
#     2026-11-29 I read the name as proof the model was missing. This script
#     compares sha256 after pushing instead.
#   - waked is never restarted while the speaker is talking: doing that cut a
#     sentence in half on 2026-11-26.
#   - Capture goes through waked's own --dump-pcm. tinycap is NEVER run here:
#     it is libreecho-micd's capture child, and killing one left the device
#     with no wake word at all on 2026-11-29.
set -eu
A="adb -s ${ECHO_SERIAL:?set ECHO_SERIAL to the ADB serial of the Echo (adb devices); it is not kept in this repository}"
DATA=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)/data
DUMP=/data/libreecho/config/wake-dump.raw
SECONDS_FILE=/data/libreecho/config/wake-dump-seconds
SECOND_FILE=/data/libreecho/config/wake-second
MODELS=/data/libreecho/wakeword-models

die() { echo "$*" >&2; exit 1; }

wait_idle() {
    n=0
    while [ "$n" -lt 60 ]; do
        state=$($A shell 'cat /run/libreecho-audio/status.json 2>/dev/null' | tr -d '\r' |
                sed -n 's/.*"state":"\([a-z]*\)".*/\1/p')
        [ "$state" = "idle" ] && return 0
        echo "the speaker is '${state:-unknown}', waiting"
        n=$((n + 1))
        sleep 2
    done
    die "the speaker never went idle; not restarting waked"
}

restart_waked() {
    wait_idle
    $A shell '/etc/init.d/libreecho-waked.init restart 2>&1 | tail -2'
    sleep 5
    $A shell 'P=$(pidof libreecho-waked); echo "waked pid=$P"; tr "\0" " " < /proc/$P/cmdline; echo'
}

cmd_status() {
    $A shell '
      echo "== second word"; cat '"$SECOND_FILE"' 2>/dev/null || echo "(none)"
      echo "== staged models"; ls -l '"$MODELS"'/*/ 2>/dev/null || echo "(none)"
      echo "== sha256"; sha256sum '"$MODELS"'/*/*.onnx 2>/dev/null
      echo "== waked"; P=$(pidof libreecho-waked); echo "pid=$P"
      tr "\0" " " < /proc/$P/cmdline 2>/dev/null; echo
      echo "== last wake lines"
      grep -i wake /var/log/libreecho/system.log | tail -5 | cut -c1-200'
}

cmd_capture() {
    secs=${1:-15}
    { [ "$secs" -ge 1 ] && [ "$secs" -le 20 ]; } 2>/dev/null ||
        die "seconds must be 1..20 (the init script caps it at 20)"
    echo "$secs" | $A shell "cat > $SECONDS_FILE"
    restart_waked
    echo
    echo ">>> SAY THE WAKE WORD NOW, several times, the way you normally would,"
    echo ">>> including once followed straight away by a command."
    echo ">>> Recording $secs seconds."
    sleep $((secs + 4))
    $A shell "ls -l $DUMP" || die "waked wrote no dump; check its log"
    mkdir -p "$DATA/real"
    out="$DATA/real/mic-$(date +%Y%m%d-%H%M%S).raw"
    $A pull "$DUMP" "$out" >/dev/null
    $A shell "rm -f $SECONDS_FILE $DUMP"
    restart_waked
    bytes=$(wc -c < "$out")
    echo "pulled $out ($bytes bytes)"
    echo "waked feeds the model 16 kHz mono s16, so that is $((bytes / 32000)) s of audio."
}

cmd_install() {
    [ $# -eq 2 ] || die "usage: $0 install <model.onnx> <name>"
    model=$1; name=$2
    [ -f "$model" ] || die "no such file: $model"
    case "$name" in ''|.*|*[!A-Za-z0-9._-]*) die "invalid name '$name': waked's init script ignores it";; esac
    want=$(sha256sum "$model" | cut -d' ' -f1)
    dir=$MODELS/$name
    stamp=$(date +%Y%m%d)
    $A shell "mkdir -p $dir
              [ -f $dir/alexa_v0.1.onnx ] && cp -p $dir/alexa_v0.1.onnx $dir/alexa_v0.1.onnx.bak-$stamp
              exit 0"
    $A push "$model" "$dir/alexa_v0.1.onnx.new" >/dev/null
    got=$($A shell "sha256sum $dir/alexa_v0.1.onnx.new" | tr -d '\r' | cut -d' ' -f1)
    [ "$got" = "$want" ] || die "sha256 mismatch after push: wanted $want, device has $got"
    $A shell "cd $dir && chmod 644 alexa_v0.1.onnx.new && mv alexa_v0.1.onnx.new alexa_v0.1.onnx && ls -l"
    echo "$name" | $A shell "cat > $SECOND_FILE"
    restart_waked
    $A shell 'grep -i "second wake word" /var/log/libreecho/system.log | tail -2 | cut -c1-200'
    echo "installed $model as the second wake word '$name' (sha256 $want)"
}

cmd_rollback() {
    $A shell "rm -f $SECOND_FILE"
    restart_waked
    echo "second wake word removed; only the stock word is listening"
}

case "${1:-}" in
    status)   shift; cmd_status "$@";;
    capture)  shift; cmd_capture "$@";;
    install)  shift; cmd_install "$@";;
    rollback) shift; cmd_rollback "$@";;
    *) sed -n '2,12p' "$0"; exit 1;;
esac
