package app.raygent;

/** Classifies commands for the current foreground call; independent of Android for host tests. */
final class VoiceStart {
    enum Decision { STOP_ORPHAN, IGNORE, START, END }

    private VoiceStart() {}

    static Decision decide(boolean ownsSession, int expected, int incoming, boolean end,
            boolean alreadyActive) {
        if (!ownsSession) return Decision.STOP_ORPHAN;
        if (incoming != expected) return Decision.IGNORE;
        if (end) return Decision.END;
        return alreadyActive ? Decision.IGNORE : Decision.START;
    }
}
