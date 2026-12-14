#!/usr/bin/env bash
# Plain-Java tests for the Android code that has no Android dependency (VoiceFailure).
set -euo pipefail
cd "$(dirname "$0")"
TC=${TC:-$HOME/.local/share/android-toolchain}
JAVAC=javac
[ -x "$TC/jdk/bin/javac" ] && JAVAC=$TC/jdk/bin/javac
out=$(mktemp -d)
trap 'rm -rf "$out"' EXIT
"$JAVAC" -d "$out" src/app/raygent/VoiceFailure.java test/app/raygent/VoiceFailureTest.java
"${JAVAC%javac}java" -cp "$out" app.raygent.VoiceFailureTest
