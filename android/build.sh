#!/usr/bin/env bash
# Builds Raygent for Android (android/build/raygent.apk) with no Gradle, like Sol's android/build.sh:
# the Go program (../cmd/raygent) is cross-compiled and shipped as lib/<abi>/libraygent.so (Android
# runs programs only from an app's native library directory), the Java is built with javac + d8,
# and the APK is packed with aapt2 and zipalign and signed with apksigner.
#
#   android/build.sh               build/raygent.apk for arm64-v8a and x86_64 (debug key)
#   ABIS=arm64-v8a android/build.sh   phones only (smaller)
#   RELEASE=1 android/build.sh     build/raygent-release.apk, arm64-v8a, signed with RAYGENT_KEYSTORE /
#                                  RAYGENT_KEY_ALIAS / RAYGENT_KEYSTORE_PASS (environment only, never argv)
#
# Needs Sol's Android toolchain (JDK 17, build-tools 35.0.0, android-35) in TC, default
# ~/sol-mobile/.toolchain. No downloads.
set -euo pipefail
cd "$(dirname "$0")"
HERE=$PWD
TC=${TC:-$HOME/sol-mobile/.toolchain}
OUT=$HERE/build
BUILD_TOOLS=${BUILD_TOOLS:-35.0.0}
PLATFORM=${PLATFORM:-android-35}
MIN_SDK=26
TARGET_SDK=34
VERSION_NAME=${RAYGENT_VERSION:-0.1.0-dev}
VERSION_CODE=${RAYGENT_VERSION_CODE:-1}
RELEASE=${RELEASE:-}
if [ -n "$RELEASE" ]; then
  ABIS=${ABIS:-arm64-v8a}
  for v in RAYGENT_KEYSTORE RAYGENT_KEY_ALIAS RAYGENT_KEYSTORE_PASS; do
    [ -n "${!v:-}" ] || { echo "RELEASE=1 needs $v (passwords by env only)" >&2; exit 1; }
  done
  APK=$OUT/raygent-release.apk
else
  ABIS=${ABIS:-"arm64-v8a x86_64"}
  APK=$OUT/raygent.apk
fi

# Sol's toolchain when present, else a standard SDK in ANDROID_HOME (CI) with the JDK on PATH.
if [ -d "$TC/sdk" ]; then
  export JAVA_HOME=$TC/jdk PATH=$TC/jdk/bin:$PATH
  SDK=$TC/sdk
else
  SDK=${ANDROID_HOME:-${ANDROID_SDK_ROOT:-}}
fi
bt=$SDK/build-tools/$BUILD_TOOLS
jar=$SDK/platforms/$PLATFORM/android.jar
[ -x "$bt/aapt2" ] && [ -f "$jar" ] || { echo "Android SDK not found (set TC=... or ANDROID_HOME=...)" >&2; exit 1; }
KEYDIR=${KEYDIR:-$( [ -d "$TC" ] && echo "$TC" || echo "$HERE/build" )}
mkdir -p "$KEYDIR"
if [ -z "$RELEASE" ] && [ ! -f "$KEYDIR/raygent-debug.keystore" ]; then
  keytool -genkeypair -keystore "$KEYDIR/raygent-debug.keystore" -storepass android -keypass android -alias raygent-debug \
    -keyalg RSA -keysize 2048 -validity 10000 -dname "CN=Raygent debug build" >/dev/null 2>&1
  chmod 600 "$KEYDIR/raygent-debug.keystore"
fi

mkdir -p "$OUT" && rm -rf "$OUT/gen" "$OUT/classes" "$OUT/dex" "$OUT/lib" "$APK" && mkdir -p "$OUT/gen" "$OUT/classes" "$OUT/dex"

for abi in $ABIS; do
  # Go's android/amd64 needs cgo and the NDK, so the x86_64 build (emulator only) is a static
  # linux/amd64 program, which Android's kernel runs as is. Phones get the real android/arm64 build.
  case $abi in arm64-v8a) os=android; arch=arm64;; x86_64) os=linux; arch=amd64;; *) echo "unsupported ABI $abi" >&2; exit 1;; esac
  mkdir -p "$OUT/lib/$abi"
  (cd .. && CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath -ldflags "-s -w -X github.com/apv022/raygent/internal/version.Version=$VERSION_NAME" -o "$OUT/lib/$abi/libraygent.so" ./cmd/raygent)
done

"$bt/aapt2" compile --dir res -o "$OUT/res.zip"
"$bt/aapt2" link -o "$OUT/unsigned.apk" -I "$jar" --manifest AndroidManifest.xml --java "$OUT/gen" \
  --min-sdk-version $MIN_SDK --target-sdk-version $TARGET_SDK --version-name "$VERSION_NAME" --version-code "$VERSION_CODE" "$OUT/res.zip"
javac -Xlint:all -Xlint:-options -Xlint:-deprecation -source 11 -target 11 -classpath "$jar" -d "$OUT/classes" $(find src "$OUT/gen" -name '*.java')
"$bt/d8" --lib "$jar" --min-api $MIN_SDK --release --output "$OUT/dex" $(find "$OUT/classes" -name '*.class')

(cd "$OUT/dex" && zip -q "$OUT/unsigned.apk" classes.dex)
(cd "$OUT" && zip -q "$OUT/unsigned.apk" $(for abi in $ABIS; do echo lib/$abi/libraygent.so; done))
"$bt/zipalign" -f -p 4 "$OUT/unsigned.apk" "$OUT/aligned.apk"
if [ -n "$RELEASE" ]; then
  "$bt/apksigner" sign --ks "$RAYGENT_KEYSTORE" --ks-pass env:RAYGENT_KEYSTORE_PASS --key-pass env:RAYGENT_KEYSTORE_PASS \
    --ks-key-alias "$RAYGENT_KEY_ALIAS" --out "$APK" "$OUT/aligned.apk"
else
  "$bt/apksigner" sign --ks "$KEYDIR/raygent-debug.keystore" --ks-pass pass:android --key-pass pass:android \
    --out "$APK" "$OUT/aligned.apk"
fi
"$bt/apksigner" verify "$APK"
rm -f "$OUT/unsigned.apk" "$OUT/aligned.apk" "$OUT/res.zip" "$APK.idsig"
echo "built $APK ($(du -h "$APK" | cut -f1))"
