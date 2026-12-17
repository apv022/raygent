#!/usr/bin/env bash
# Plain-Java tests for the Android code that has no Android dependency (MicOrigin).
set -euo pipefail
cd "$(dirname "$0")"
TC=${TC:-$HOME/.local/share/android-toolchain}
JAVAC=javac
[ -x "$TC/jdk/bin/javac" ] && JAVAC=$TC/jdk/bin/javac
out=$(mktemp -d)
trap 'rm -rf "$out"' EXIT
"$JAVAC" -d "$out" src/app/raygent/MicOrigin.java test/app/raygent/MicOriginTest.java src/app/raygent/VoiceStart.java test/app/raygent/VoiceStartTest.java
"${JAVAC%javac}java" -cp "$out" app.raygent.MicOriginTest
"${JAVAC%javac}java" -cp "$out" app.raygent.VoiceStartTest
# WebView can start microphone capture only with both permissions (see the manifest).
for perm in RECORD_AUDIO MODIFY_AUDIO_SETTINGS; do
  grep -q "android:name=\"android.permission.$perm\"" AndroidManifest.xml || { echo "manifest lacks $perm" >&2; exit 1; }
done
