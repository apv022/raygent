package app.raygent;

/** Plain javac test (android/test.sh): no Android, no JUnit. */
public class VoiceFailureTest {
    static int fails;

    static void eq(String what, Object got, Object want) {
        if (!got.equals(want)) { fails++; System.out.println("FAIL " + what + ": got " + got + " want " + want); }
    }

    public static void main(String[] a) {
        eq("no match is quiet", VoiceFailure.recognizer(7, true).action, VoiceFailure.Action.QUIET);
        eq("timeout is quiet", VoiceFailure.recognizer(6, false).action, VoiceFailure.Action.QUIET);
        eq("insufficient permissions", VoiceFailure.recognizer(9, true).kind, VoiceFailure.PERMISSION);
        eq("insufficient permissions ends the call", VoiceFailure.recognizer(9, true).action, VoiceFailure.Action.FATAL);
        eq("audio is capture", VoiceFailure.recognizer(3, false).kind, VoiceFailure.CAPTURE);
        eq("client retries", VoiceFailure.recognizer(5, false).action, VoiceFailure.Action.RETRY);
        eq("busy retries", VoiceFailure.recognizer(8, false).action, VoiceFailure.Action.RETRY);
        eq("busy says busy", VoiceFailure.recognizer(8, false).text.contains("busy"), true);
        eq("on-device language falls back", VoiceFailure.recognizer(12, true).action, VoiceFailure.Action.FALLBACK);
        eq("on-device unavailable falls back", VoiceFailure.recognizer(13, true).action, VoiceFailure.Action.FALLBACK);
        eq("regular recognizer language is fatal", VoiceFailure.recognizer(12, false).action, VoiceFailure.Action.FATAL);
        eq("network retries", VoiceFailure.recognizer(2, false).action, VoiceFailure.Action.RETRY);
        eq("unknown code names itself", VoiceFailure.recognizer(99, false).text.contains("99"), true);
        eq("denied", VoiceFailure.permissionDenied(false).kind, VoiceFailure.PERMISSION);
        eq("blocked points to settings", VoiceFailure.permissionDenied(true).text.contains("Settings"), true);
        eq("security exception is permission", VoiceFailure.serviceStart(new SecurityException("x")).kind, VoiceFailure.PERMISSION);
        eq("fgs not allowed is service", VoiceFailure.serviceStart(new ForegroundServiceStartNotAllowedException()).kind, VoiceFailure.SERVICE);
        eq("fgs not allowed says open the app", VoiceFailure.serviceStart(new ForegroundServiceStartNotAllowedException()).text.contains("on screen"), true);
        eq("other start failure is service", VoiceFailure.serviceStart(new IllegalStateException()).kind, VoiceFailure.SERVICE);
        eq("tts is a note, the call goes on", VoiceFailure.ttsMissing().action, VoiceFailure.Action.NOTE);
        eq("tts kind", VoiceFailure.ttsFailed(-1).kind, VoiceFailure.TTS);
        eq("retries three times", VoiceFailure.retryAgain(3) && !VoiceFailure.retryAgain(4), true);
        for (int e = 1; e <= 15; e++) {
            VoiceFailure f = VoiceFailure.recognizer(e, e % 2 == 0);
            if (f.action != VoiceFailure.Action.QUIET && f.text.isEmpty()) { fails++; System.out.println("FAIL empty text for " + e); }
        }
        if (fails > 0) { System.out.println(fails + " failed"); System.exit(1); }
        System.out.println("ok");
    }

    static class ForegroundServiceStartNotAllowedException extends RuntimeException {}
}
