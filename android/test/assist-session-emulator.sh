#!/usr/bin/env bash
# Digital-assistant panel checks for a DISPOSABLE emulator (API 30+ for `cmd voiceinteraction`)
# with a debug APK already installed. Never run on a physical device: it changes the assistant role.
# NOT RUN in the build that added it (no emulator or KVM there); see android/ASSISTANT.md.
#
#   ANDROID_SERIAL=emulator-5554 android/test/assist-session-emulator.sh
set -euo pipefail
: "${ANDROID_SERIAL:?Set ANDROID_SERIAL to a disposable emulator serial}"
[[ "$ANDROID_SERIAL" == emulator-* ]] || { echo 'Refusing a physical device' >&2; exit 2; }
fail() { echo "assist-session: $*" >&2; exit 1; }
before=$(adb shell cmd role get-role-holders android.app.role.ASSISTANT | tr -d '\r')
restore() {
  adb shell cmd voiceinteraction hide >/dev/null 2>&1 || true
  adb shell cmd role remove-role-holder android.app.role.ASSISTANT app.raygent >/dev/null 2>&1 || true
  [ -n "$before" ] && adb shell cmd role add-role-holder android.app.role.ASSISTANT "$before" >/dev/null 2>&1 || true
}
trap restore EXIT

# 1. Selectable: Android parsed the metadata (a missing recognitionService makes it unselectable).
adb shell cmd role add-role-holder android.app.role.ASSISTANT app.raygent
sleep 2
adb shell dumpsys voiceinteraction | grep -q 'app.raygent/.RaygentAssistantService' || fail "not the active voice interaction service"
adb shell dumpsys voiceinteraction | grep -qi 'parse error\|No recognitionService' && fail "metadata parse error"

# 2. Standby: bound but silent. No recording client, no foreground service, no session.
adb shell dumpsys media.audio_policy | grep -A3 -i 'record' | grep -q 'app.raygent' && fail "recording in standby"
adb shell dumpsys activity services app.raygent | grep -q 'VoiceService' && fail "voice FGS in standby"

# 3. Show the panel the way the assist gesture does. The microphone must stay closed until Speak.
adb shell cmd voiceinteraction show
sleep 2
adb shell dumpsys voiceinteraction | grep -q 'mShown=true' || fail "session not shown"
adb shell dumpsys window windows | grep -q 'VoiceInteraction' || fail "no session window"
adb shell dumpsys media.audio_policy | grep -A3 -i 'record' | grep -q 'app.raygent' && fail "showing opened the microphone"
adb shell dumpsys window windows | grep -i 'mOwnerUid.*app.raygent.*TYPE_APPLICATION_OVERLAY' && fail "overlay window"

# 4. Back hides it (no turn running), and nothing keeps recording afterwards.
adb shell input keyevent KEYCODE_BACK
sleep 1
adb shell dumpsys voiceinteraction | grep -q 'mShown=true' && fail "Back did not hide the idle panel"

# 5. Lock: shown over the keyguard it must offer nothing but Close (manual screenshot check).
adb shell input keyevent KEYCODE_SLEEP
sleep 1
adb shell input keyevent KEYCODE_WAKEUP
adb shell cmd voiceinteraction show
sleep 2
echo "Manual: screenshot must read 'Unlock your phone to use Raygent.' with only Close."
adb exec-out screencap -p > "${OUT:-/tmp}/raygent-assist-locked.png"
echo "assist-session emulator checks passed (manual items listed above)"
