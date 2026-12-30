#!/usr/bin/env bash
# Static guards for the digital-assistant integration (android/ASSISTANT.md). Cheap greps that fail
# if someone adds an overlay, an accessibility workaround, a hotword/standby listener, screen
# recording or a protected-window bypass, or drops the ACTION_ASSIST fallback.
set -euo pipefail
cd "$(dirname "$0")/.."
fail() { echo "assistant-manifest: $*" >&2; exit 1; }
m=AndroidManifest.xml
grep -q 'android:name=".RaygentAssistantService"' $m || fail "no VoiceInteractionService"
grep -A2 'android:name=".RaygentAssistantService"' $m | grep -q 'BIND_VOICE_INTERACTION' || fail "assistant service unprotected"
grep -A1 'android:name=".RaygentSessionService"' $m | grep -q 'BIND_VOICE_INTERACTION' || fail "session service unprotected"
grep -q 'android.service.voice.VoiceInteractionService' $m || fail "no VIS intent filter"
grep -q 'android:resource="@xml/raygent_assistant"' $m || fail "no voice_interaction metadata"
grep -q 'android.speech.RecognitionService' $m || fail "no RecognitionService (required to be selectable)"
grep -q 'android.intent.action.ASSIST' $m || fail "ACTION_ASSIST fallback removed"
x=res/xml/raygent_assistant.xml
grep -q 'android:sessionService="app.raygent.RaygentSessionService"' $x || fail "sessionService"
grep -q 'android:recognitionService="app.raygent.RaygentRecognitionService"' $x || fail "recognitionService"
grep -q 'supportsLaunchVoiceAssistFromKeyguard="false"' $x || fail "must not launch from keyguard voice assist"
grep -q 'hotwordDetectionService\|visualQueryDetectionService' $x && fail "no hotword/visual standby service"
grep -q 'selectableAsDefault="false"' res/xml/raygent_recognizer.xml || fail "recognizer must not be selectable"
for bad in SYSTEM_ALERT_WINDOW BIND_ACCESSIBILITY_SERVICE FOREGROUND_SERVICE_MEDIA_PROJECTION CAPTURE_AUDIO_HOTWORD QUERY_ALL_PACKAGES; do
  grep -q "$bad" $m && fail "manifest must not use $bad"
done
s=src/app/raygent
grep -q 'setDisabledShowContext(SHOW_WITH_SCREENSHOT)' $s/RaygentSession.java || fail "screenshots must stay disabled"
grep -lE 'MediaProjection|TYPE_APPLICATION_OVERLAY|AccessibilityService|FLAG_SECURE|FLAG_SHOW_WHEN_LOCKED|setShowWhenLocked' $s/*.java && fail "forbidden capture/overlay/lock-screen API in sources"
grep -qE 'AudioRecord|SpeechRecognizer\.createSpeechRecognizer|AlwaysOnHotwordDetector' $s/RaygentAssistantService.java $s/RaygentRecognitionService.java && fail "standby services must not capture audio"
echo "assistant-manifest ok"
