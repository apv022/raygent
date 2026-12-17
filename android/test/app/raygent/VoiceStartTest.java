package app.raygent;

import static app.raygent.VoiceStart.Decision.*;

public final class VoiceStartTest {
    private static void expect(VoiceStart.Decision want, boolean owner, int incoming,
            boolean stop, boolean active) {
        VoiceStart.Decision got = VoiceStart.decide(owner, 7, incoming, stop, active);
        if (want != got) throw new AssertionError("wanted " + want + ", got " + got);
    }

    public static void main(String[] args) {
        expect(STOP_ORPHAN, false, 7, false, false); // process died; do not recreate audio
        expect(IGNORE, true, -1, false, false);    // null restart
        expect(START, true, 7, false, false);      // one explicit foreground start
        expect(IGNORE, true, 7, false, true);      // duplicate service delivery
        expect(IGNORE, true, 6, true, true);       // notification from earlier call
        expect(END, true, 7, true, true);          // current notification stops immediately
        expect(END, true, 7, true, false);         // stop before queued start executes
        expect(STOP_ORPHAN, false, 7, false, false); // late start after stop
        System.out.println("8 Android voice command lifecycle checks passed");
    }
}
