#!/usr/bin/env bash
# Plain-Java tests for the Android code that has no Android dependency (MicOrigin).
set -euo pipefail
cd "$(dirname "$0")"
TC=${TC:-$HOME/.local/share/android-toolchain}
JAVAC=javac
[ -x "$TC/jdk/bin/javac" ] && JAVAC=$TC/jdk/bin/javac
out=$(mktemp -d)
trap 'rm -rf "$out"' EXIT
"$JAVAC" -d "$out" src/app/raygent/MicOrigin.java test/app/raygent/MicOriginTest.java
"${JAVAC%javac}java" -cp "$out" app.raygent.MicOriginTest
