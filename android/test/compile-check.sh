#!/usr/bin/env bash
# Compile-and-package check for hosts without the Android SDK (dl.google.com unreachable).
# It links the resources and manifest with aapt2 against a real framework jar, compiles every Java
# source against the same jar, dexes, packs, aligns, signs and verifies an APK. It is a structural
# check, NOT the release build (android/build.sh) and NOT a runtime test:
#   - ANDROID_JAR: a framework jar with resources.arsc, e.g. Robolectric's
#     org.robolectric:android-all:15-robolectric-12650502 from Maven Central (API 35). It also
#     contains hidden APIs, so a hidden-API call would compile here; scripts below grep for that.
#   - aapt2, zipalign, apksigner, dalvik-exchange (dx): Ubuntu packages aapt, zipalign, apksigner,
#     dalvik-exchange. dx does not desugar Java 8 lambdas the way d8 does, so the dex here is a
#     packaging check: install android/build.sh's d8 output on a device, never this one.
#   - The Go binary is not built into this APK (lib/ is omitted unless WITH_GO=1).
#
#   - ANDROID_RES_JAR (default ANDROID_JAR): the jar aapt2 links resources against. Ubuntu's aapt2
#     (2.19-debian, from Android 14 sources) cannot read API 35's resources.arsc, so pass
#     android-all:14-robolectric-10818077 (API 34, the app's targetSdk) here.
#
#   ANDROID_JAR=/path/android-all-15.jar ANDROID_RES_JAR=/path/android-all-14.jar android/test/compile-check.sh
set -euo pipefail
cd "$(dirname "$0")/.."
: "${ANDROID_JAR:?set ANDROID_JAR to a framework jar with resources.arsc (see header)}"
for t in aapt2 zipalign apksigner dalvik-exchange keytool javac; do command -v $t >/dev/null || { echo "missing $t" >&2; exit 1; }; done
OUT=${OUT:-$(mktemp -d)}
mkdir -p "$OUT/gen" "$OUT/classes" "$OUT/dex"
aapt2 compile --dir res -o "$OUT/res.zip"
aapt2 link -o "$OUT/unsigned.apk" -I "${ANDROID_RES_JAR:-$ANDROID_JAR}" --manifest AndroidManifest.xml --java "$OUT/gen" \
  --min-sdk-version 26 --target-sdk-version 34 --version-name check --version-code 1 "$OUT/res.zip"
# -Werror on everything but deprecation (onHandleAssist(Bundle, ...) is deprecated since API 29 but
# is what the default onHandleAssist(AssistState) calls on every version 26..35).
javac -Xlint:all -Xlint:-options -Xlint:-deprecation -Xlint:-processing -Xlint:-classfile -Werror --release 8 \
  -classpath "$ANDROID_JAR" -d "$OUT/classes" $(find src "$OUT/gen" -name '*.java') 2>&1 \
  | grep -v '^Picked up JAVA_TOOL_OPTIONS' || true
[ -f "$OUT/classes/app/raygent/RaygentSession.class" ] || { echo "javac failed" >&2; exit 1; }
dalvik-exchange --dex --min-sdk-version=26 --output="$OUT/dex/classes.dex" "$OUT/classes" 2>&1 | grep -v '^Picked up' || true
[ -s "$OUT/dex/classes.dex" ] || { echo "dx failed" >&2; exit 1; }
(cd "$OUT/dex" && zip -q "$OUT/unsigned.apk" classes.dex)
zipalign -f -p 4 "$OUT/unsigned.apk" "$OUT/aligned.apk"
[ -f "$OUT/check.keystore" ] || keytool -genkeypair -keystore "$OUT/check.keystore" -storepass android -keypass android \
  -alias check -keyalg RSA -keysize 2048 -validity 1 -dname "CN=Raygent compile check" >/dev/null 2>&1
apksigner sign --ks "$OUT/check.keystore" --ks-pass pass:android --key-pass pass:android --out "$OUT/check.apk" "$OUT/aligned.apk" 2>&1 | grep -v '^Picked up' || true
apksigner verify -v "$OUT/check.apk" > "$OUT/verify.txt" 2>&1; grep -q '^Verifies' "$OUT/verify.txt" || { cat "$OUT/verify.txt" >&2; exit 1; }
aapt2 dump badging "$OUT/check.apk" > "$OUT/badging.txt" 2>/dev/null || true
aapt2 dump xmltree --file AndroidManifest.xml "$OUT/check.apk" > "$OUT/manifest.txt"
echo "compile-check ok: $OUT/check.apk ($(du -h "$OUT/check.apk" | cut -f1))"
