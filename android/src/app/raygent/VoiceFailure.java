package app.raygent;

/**
 * What went wrong in a voice call, said apart: the microphone permission, starting the call
 * service or capturing audio, the speech recognizer, and the text-to-speech voice. No Android
 * classes here, so android/test.sh runs it with plain javac. Texts never include what was said.
 * The numbers are SpeechRecognizer.ERROR_* (API 8 to 33), written out for that reason.
 */
final class VoiceFailure {
    static final String PERMISSION = "permission", SERVICE = "service", CAPTURE = "capture",
            RECOGNIZER = "recognizer", TTS = "tts";

    /** QUIET: nothing was heard, listen again. RETRY: rebuild the recognizer and listen again
     *  (a few times). FALLBACK: the on-device recognizer can't do it, use the phone's regular
     *  one and say so. FATAL: end the call and say why. NOTE: tell the person, keep the call. */
    enum Action { QUIET, RETRY, FALLBACK, FATAL, NOTE }

    final String kind;
    final Action action;
    final String text;

    VoiceFailure(String kind, Action action, String text) {
        this.kind = kind;
        this.action = action;
        this.text = text;
    }

    static VoiceFailure permissionDenied(boolean blocked) {
        return new VoiceFailure(PERMISSION, Action.FATAL, blocked
                ? "Microphone permission is blocked for Raygent. Allow it in Android Settings > Apps > Raygent > Permissions, then start the call again."
                : "Voice calls need the microphone. Allow it when Android asks, or type instead.");
    }

    /** The foreground service couldn't start (Android 14 only lets a microphone service start while the app is visible). */
    static VoiceFailure serviceStart(Throwable t) {
        String n = t == null ? "" : t.getClass().getSimpleName();
        if (t instanceof SecurityException) {
            return new VoiceFailure(PERMISSION, Action.FATAL, "Android refused the microphone service (permission). Check Raygent's microphone permission in Settings.");
        }
        if (n.contains("ForegroundServiceStartNotAllowed") || n.contains("MissingForegroundServiceType")) {
            return new VoiceFailure(SERVICE, Action.FATAL, "Android only lets a call start while Raygent is on screen. Open Raygent and press the call button again.");
        }
        return new VoiceFailure(SERVICE, Action.FATAL, "The call service couldn't start (" + (n.isEmpty() ? "unknown" : n) + ").");
    }

    static VoiceFailure noRecognizer() {
        return new VoiceFailure(RECOGNIZER, Action.FATAL, "This phone has no speech recognizer. Install or enable Google Speech Services, or type instead.");
    }

    static VoiceFailure ttsMissing() {
        return new VoiceFailure(TTS, Action.NOTE, "This phone has no text-to-speech voice set up, so replies stay on screen.");
    }

    static VoiceFailure ttsLanguage() {
        return new VoiceFailure(TTS, Action.NOTE, "The phone's text-to-speech has no voice for this language, so replies may stay on screen.");
    }

    static VoiceFailure ttsFailed(int code) {
        return new VoiceFailure(TTS, Action.NOTE, "Speaking the reply failed (text-to-speech error " + code + "). The reply is on screen.");
    }

    /** err is a SpeechRecognizer.ERROR_* code; onDevice says which recognizer produced it. */
    static VoiceFailure recognizer(int err, boolean onDevice) {
        switch (err) {
            case 6: // ERROR_SPEECH_TIMEOUT
            case 7: // ERROR_NO_MATCH
                return new VoiceFailure(RECOGNIZER, Action.QUIET, "");
            case 9: // ERROR_INSUFFICIENT_PERMISSIONS
                return new VoiceFailure(PERMISSION, Action.FATAL, "The speech recognizer says Raygent lacks the microphone permission. Allow it in Android Settings, then start the call again.");
            case 3: // ERROR_AUDIO
                return new VoiceFailure(CAPTURE, Action.RETRY, "The microphone couldn't be read. Another app (a phone call, a recorder) may be using it.");
            case 5: // ERROR_CLIENT
                return new VoiceFailure(RECOGNIZER, Action.RETRY, "The speech recognizer stopped unexpectedly (client error). Trying again.");
            case 8: // ERROR_RECOGNIZER_BUSY
                return new VoiceFailure(RECOGNIZER, Action.RETRY, "The speech recognizer is busy with another app. Trying again.");
            case 10: // ERROR_TOO_MANY_REQUESTS
                return new VoiceFailure(RECOGNIZER, Action.RETRY, "The speech recognizer is rate limited. Trying again.");
            case 11: // ERROR_SERVER_DISCONNECTED
                return new VoiceFailure(RECOGNIZER, Action.RETRY, "The speech recognizer service disconnected. Trying again.");
            case 12: // ERROR_LANGUAGE_NOT_SUPPORTED
            case 13: // ERROR_LANGUAGE_UNAVAILABLE
                return onDevice
                        ? new VoiceFailure(RECOGNIZER, Action.FALLBACK, "The on-device recognizer has no model for this language. Using the phone's regular recognizer, which may use its maker's service.")
                        : new VoiceFailure(RECOGNIZER, Action.FATAL, "The phone's speech recognizer doesn't support this language. Type instead or change the phone's language.");
            case 1: // ERROR_NETWORK_TIMEOUT
            case 2: // ERROR_NETWORK
            case 4: // ERROR_SERVER
                return new VoiceFailure(RECOGNIZER, Action.RETRY, "The speech recognizer needs a network and couldn't reach it. Trying again.");
            default:
                return new VoiceFailure(RECOGNIZER, Action.RETRY, "Speech recognition failed (error " + err + "). Trying again.");
        }
    }

    /** Whether to try again after the nth failure in a row (n counts from 1). */
    static boolean retryAgain(int n) { return n <= 3; }
}
