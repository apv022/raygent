#!/usr/bin/env bash
# Host-side Java checks and a native conversation against the loopback Go fixture.
set -euo pipefail
cd "$(dirname "$0")"
TC=${TC:-$HOME/.local/share/android-toolchain}
JAVAC=javac
[ -x "$TC/jdk/bin/javac" ] && JAVAC=$TC/jdk/bin/javac
out=$(mktemp -d)
trap 'rm -rf "$out"' EXIT
"$JAVAC" -d "$out" src/app/raygent/MicOrigin.java test/app/raygent/MicOriginTest.java src/app/raygent/VoiceStart.java test/app/raygent/VoiceStartTest.java src/app/raygent/SystemBars.java test/app/raygent/SystemBarsTest.java
"${JAVAC%javac}java" -cp "$out" app.raygent.SystemBarsTest
"${JAVAC%javac}java" -cp "$out" app.raygent.MicOriginTest
"${JAVAC%javac}java" -cp "$out" app.raygent.VoiceStartTest
# WebView can start microphone capture only with both permissions (see the manifest).
for perm in RECORD_AUDIO MODIFY_AUDIO_SETTINGS; do
  grep -q "android:name=\"android.permission.$perm\"" AndroidManifest.xml || { echo "manifest lacks $perm" >&2; exit 1; }
done
"$JAVAC" -d "$out" src/app/raygent/PhoneConversation.java src/app/raygent/PhoneLink.java test/app/raygent/PhoneConversationTest.java
(cd .. && RAYGENT_PHONE_CLASSES="$out" RAYGENT_TEST_JAVA="${JAVAC%javac}java" go test -race -count=1 -v ./internal/solapp -run '^TestPhonePCMWithJava$')
