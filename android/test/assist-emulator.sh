#!/usr/bin/env bash
# Run against an already installed debug APK on a disposable emulator only.
set -euo pipefail
: "${ANDROID_SERIAL:?Set ANDROID_SERIAL to a disposable emulator serial}"
[[ "$ANDROID_SERIAL" == emulator-* ]] || { echo 'Refusing a physical device' >&2; exit 2; }
adb shell am force-stop app.raygent
trap 'adb shell am force-stop app.raygent >/dev/null 2>&1 || true' EXIT
adb shell cmd package query-activities --brief -a android.intent.action.ASSIST -c android.intent.category.DEFAULT -p app.raygent | grep -q 'app.raygent/.AssistActivity'
adb shell am start -W -a android.intent.action.ASSIST -n app.raygent/.AssistActivity \
  -d content://invalid.example/private --es chat bogus --es android.intent.extra.REFERRER ignored
adb shell dumpsys activity activities | grep -E 'mResumedActivity|topResumedActivity' | grep -q 'app.raygent/.AssistActivity'
if adb shell dumpsys activity services app.raygent | grep -q 'app.raygent/.VoiceService'; then
  echo 'Assist unexpectedly started microphone service' >&2; exit 1
fi
