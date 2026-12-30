package app.raygent;

/**
 * The assistant panel's state machine, kept free of Android types so the host JDK can test it
 * (android/test/app/raygent/AssistSurfaceTest.java). RaygentSession renders whatever this says.
 *
 * Rules it enforces:
 *  - Showing the panel never opens the microphone. Only an explicit tap on Speak does.
 *  - While the phone is locked nothing reaches a runner: the panel only offers to unlock.
 *  - Every state that holds the microphone or a request has a visible, immediate Cancel.
 *  - Hiding the panel (Home, Back, app switch, screen off) ends the turn and forgets screen text.
 *  - A late event from a turn that was already cancelled or replaced is ignored (turn numbers).
 */
final class AssistSurface {
    enum State { READY, LOCKED, STARTING, LISTENING, THINKING, SPEAKING, DONE, CANCELED, ERROR, HIDDEN }

    /** Why a turn failed; each maps to one plain sentence and, where useful, one way out. */
    enum Problem {
        NO_MIC_PERMISSION, MIC_SILENCED, MIC_BUSY, NOT_CONNECTED, NO_RUNNER, BACKEND, TRANSPORT, TOO_LONG, NO_SPEECH
    }

    private State state = State.HIDDEN;
    private Problem problem;
    private int turn;
    private boolean locked;
    private String runner = "";
    private String chat;
    private ScreenContext screen = ScreenContext.NONE;

    State state() { return state; }
    Problem problem() { return problem; }
    int turn() { return turn; }
    String runner() { return runner; }
    /** The chat the last voice turn landed in, for "Open full Chat"; null before a turn. */
    String chat() { return chat; }
    ScreenContext screen() { return screen; }

    // ---- events -------------------------------------------------------------------------

    /** The OS showed the panel (assist gesture, button, etc.). The microphone stays closed. */
    void show(boolean keyguardLocked) {
        locked = keyguardLocked;
        problem = null;
        chat = null;
        screen = ScreenContext.NONE;
        turn++;
        state = locked ? State.LOCKED : State.READY;
    }

    /** The phone became unlocked or locked while the panel was up. */
    void lockChanged(boolean keyguardLocked) {
        if (state == State.HIDDEN || keyguardLocked == locked) return;
        locked = keyguardLocked;
        if (locked) { cancelInternal(); state = State.LOCKED; }
        else if (state == State.LOCKED) state = State.READY;
    }

    /** Screen context that Android itself delivered for this showing (never collected by us). */
    void screenContext(ScreenContext context) {
        if (state == State.HIDDEN || locked) return;
        screen = context == null ? ScreenContext.NONE : context;
    }

    /** The user tapped Speak. Returns the turn number the voice worker must quote back, or 0. */
    int speak() {
        if (locked || !(state == State.READY || state == State.DONE || state == State.CANCELED || state == State.ERROR))
            return 0;
        problem = null;
        state = State.STARTING;
        return ++turn;
    }

    void runner(int t, String name) { if (t == turn && name != null) runner = name; }
    void listening(int t) { if (t == turn && state == State.STARTING) state = State.LISTENING; }
    void thinking(int t) { if (t == turn && state == State.LISTENING) state = State.THINKING; }
    void speaking(int t) { if (t == turn && state == State.THINKING) state = State.SPEAKING; }

    /** The turn finished; chat is the Chat the runner wrote it to (may be null if unknown). */
    void done(int t, String chatId) {
        if (t != turn || !(state == State.THINKING || state == State.SPEAKING)) return;
        if (chatId != null) chat = chatId;
        state = State.DONE;
    }

    void fail(int t, Problem p) {
        if (t != turn || !busy()) return;
        problem = p;
        state = State.ERROR;
    }

    /** Cancel button, Back while busy, or a volume/headset key. Returns true if something stopped. */
    boolean cancel() {
        if (!busy()) return false;
        cancelInternal();
        state = State.CANCELED;
        return true;
    }

    /**
     * Back: cancels a running turn first; otherwise asks the caller to hide the panel.
     * Returns true when the panel should be hidden.
     */
    boolean back() {
        if (cancel()) return false;
        return true;
    }

    /** The panel went away (Home, Back, app switch, screen off, rotation is NOT a hide). */
    void hide() {
        cancelInternal();
        screen = ScreenContext.NONE;
        state = State.HIDDEN;
    }

    private void cancelInternal() { turn++; }

    // ---- what the panel shows -----------------------------------------------------------

    /** True while the microphone may be open: drives the red mic indicator. */
    boolean micOn() { return state == State.LISTENING; }

    /** True while a turn holds the mic, a request or the speaker: Cancel is shown and focused. */
    boolean busy() {
        return state == State.STARTING || state == State.LISTENING || state == State.THINKING || state == State.SPEAKING;
    }

    boolean canSpeak() {
        return !locked && (state == State.READY || state == State.DONE || state == State.CANCELED || state == State.ERROR);
    }

    /** Open full Chat needs an unlocked phone; it is never offered on the lock screen. */
    boolean canOpenChat() { return !locked && state != State.HIDDEN; }

    /** Ask about the screen: only with text Android delivered, never while a turn runs. */
    boolean canAskAboutScreen() { return !locked && !busy() && screen.hasText(); }

    /** The one-line status, also announced through the accessibility live region. */
    String status() {
        switch (state) {
            case LOCKED: return "Unlock your phone to use Raygent.";
            case READY: return "Tap Speak and ask Raygent.";
            case STARTING: return "Starting…";
            case LISTENING: return "Listening. Microphone on.";
            case THINKING: return runner.isEmpty() ? "Thinking…" : "Thinking on " + runner + "…";
            case SPEAKING: return "Speaking.";
            case DONE: return "Done. The reply is in your chat.";
            case CANCELED: return "Canceled. Nothing more will be sent.";
            case ERROR: return problemText(problem);
            default: return "";
        }
    }

    static String problemText(Problem p) {
        if (p == null) return "Something went wrong.";
        switch (p) {
            case NO_MIC_PERMISSION: return "Raygent needs microphone permission. Open Raygent to allow it.";
            case MIC_SILENCED: return "Android kept the microphone closed for this panel. Open full Chat to talk.";
            case MIC_BUSY: return "Another app is using the microphone.";
            case NOT_CONNECTED: return "Connect Raygent to Sol in full Chat before talking here.";
            case NO_RUNNER: return "Choose a computer under Settings, Run tasks on, then try again.";
            case BACKEND: return "Raygent is not running on this phone. Open full Chat to start it.";
            case TRANSPORT: return "Lost the connection to your runner. Nothing was retried.";
            case TOO_LONG: return "That was longer than 15 seconds, so nothing was sent.";
            case NO_SPEECH: return "Didn't hear anything, so nothing was sent.";
            default: return "Something went wrong.";
        }
    }

    /** Where speech and screen text are processed: always the explicitly chosen runner. */
    String processingNote() {
        if (locked) return "";
        return runner.isEmpty() ? "Speech is processed on your chosen Raygent runner, not on this phone."
                : "Speech is processed on " + runner + ", not on this phone.";
    }

    /** Short label for the animated icon, so TalkBack says what the animation means. */
    String iconDescription() {
        switch (state) {
            case LISTENING: return "Raygent is listening";
            case THINKING: return "Raygent is thinking";
            case SPEAKING: return "Raygent is speaking";
            case ERROR: return "Raygent hit a problem";
            default: return "Raygent";
        }
    }
}
