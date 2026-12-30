package app.raygent;

import java.io.IOException;

/**
 * One spoken turn from the assistant panel: explicit runner → listen → send once → play the reply.
 * Plain Java; RaygentSession supplies Android audio and the loopback link, tests supply fakes
 * (android/test/app/raygent/AssistTurnTest.java).
 *
 * It reuses the voice lane's pieces rather than a second stack: PhoneConversation.accept() for
 * onset detection, the 15-second bound and WAV framing, and PhoneLink for the authenticated
 * loopback call to the selected runner. Half duplex: the microphone is stopped before any
 * playback, so the reply can never be fed back into recognition. No retries, ever.
 */
final class AssistTurn implements Runnable {
    interface Mic {
        void start() throws Exception;
        /** Fills one 20 ms frame (PhoneConversation.FRAME bytes) or throws. */
        void read(byte[] frame) throws Exception;
        void stop();
    }

    interface Speaker { void play(byte[] pcm, Live live) throws Exception; }

    interface Live { boolean live(); }

    interface Link {
        /** The explicitly chosen runner, or null if Settings leave it automatic/local/unset. */
        String explicitRunner() throws IOException;
        void open(String runner) throws IOException;
        byte[] turn(byte[] wav) throws IOException;
        default byte[] next() throws IOException { return new byte[0]; }
        /** The Chat the call wrote to, read before closing; null if unknown. */
        String chat();
        void close();
    }

    interface Events {
        void runner(int turn, String name);
        void listening(int turn);
        void thinking(int turn);
        void speaking(int turn);
        void done(int turn, String chat);
        void fail(int turn, AssistSurface.Problem problem);
    }

    /** No onset within this many frames (8 s) ends the turn without sending anything. */
    static final int ONSET_FRAMES = 400;
    /** Exactly-zero samples for this long (1.5 s) means Android silenced the capture. */
    static final int SILENCED_FRAMES = 75;

    private final int turn;
    private final Mic mic;
    private final Speaker speaker;
    private final Link link;
    private final Events events;
    private volatile boolean cancelled;

    AssistTurn(int turn, Mic mic, Speaker speaker, Link link, Events events) {
        this.turn = turn;
        this.mic = mic;
        this.speaker = speaker;
        this.link = link;
        this.events = events;
    }

    /** Stops capture, the request and playback at once. Safe from any thread, idempotent. */
    void cancel() {
        cancelled = true;
        mic.stop();
        link.close();
    }

    boolean cancelled() { return cancelled; }

    @Override public void run() {
        try {
            String runner;
            try { runner = link.explicitRunner(); }
            catch (IOException e) { fail(AssistSurface.Problem.BACKEND); return; }
            if (cancelled) return;
            if (runner == null) { fail(AssistSurface.Problem.NO_RUNNER); return; }
            events.runner(turn, runner);
            try { link.open(runner); }
            catch (IOException e) { fail(AssistSurface.Problem.TRANSPORT); return; }
            if (cancelled) return;
            byte[] wav = capture();
            if (wav == null || cancelled) return;
            events.thinking(turn);
            byte[] reply;
            try { reply = link.turn(wav); }
            catch (IOException e) { fail(AssistSurface.Problem.TRANSPORT); return; }
            if (cancelled) return;
            if (reply.length > 0) {
                events.speaking(turn);
                try {
                    while (!cancelled && reply.length > 0) {
                        speaker.play(reply, () -> !cancelled);
                        if (!cancelled) reply = link.next();
                    }
                } catch (Exception e) { if (!cancelled) fail(AssistSurface.Problem.TRANSPORT); return; }
                if (cancelled) return;
            }
            events.done(turn, link.chat());
        } finally {
            mic.stop();
            link.close();
        }
    }

    /** Returns one finished utterance as WAV, or null after reporting why there is none. */
    private byte[] capture() {
        PhoneConversation vad = new PhoneConversation();
        byte[] frame = new byte[PhoneConversation.FRAME];
        try {
            try { mic.start(); }
            catch (Exception e) { fail(AssistSurface.Problem.MIC_BUSY); return null; }
            events.listening(turn);
            int frames = 0, loudRun = 0;
            boolean heard = false, allZero = true;
            while (!cancelled) {
                try { mic.read(frame); }
                catch (Exception e) { if (!cancelled) fail(AssistSurface.Problem.MIC_BUSY); return null; }
                frames++;
                if (allZero && !zero(frame)) allZero = false;
                if (allZero && frames >= SILENCED_FRAMES) { fail(AssistSurface.Problem.MIC_SILENCED); return null; }
                loudRun = loud(frame) ? loudRun + 1 : 0;
                if (loudRun >= 5) heard = true;
                byte[] wav;
                try { wav = vad.accept(frame); }
                catch (IllegalStateException tooLong) { fail(AssistSurface.Problem.TOO_LONG); return null; }
                // Continuous calls split at the limit. A one-shot assistant
                // must never submit a truncated command.
                if (wav != null && wav.length >= 44 + vad.maxSeconds * 32000) {
                    fail(AssistSurface.Problem.TOO_LONG);
                    return null;
                }
                if (wav != null) return wav;
                // accept() buffers speech once an onset is found; until then frames only rotate.
                if (!heard && frames >= ONSET_FRAMES) { fail(AssistSurface.Problem.NO_SPEECH); return null; }
            }
            return null;
        } finally {
            mic.stop();
        }
    }

    /** The same onset threshold PhoneConversation.accept() uses (5 loud frames in a row). */
    static boolean loud(byte[] frame) {
        long energy = 0;
        for (int i = 0; i + 1 < frame.length; i += 2) {
            int x = (frame[i] & 255) | (frame[i + 1] << 8);
            energy += (long) x * x;
        }
        return energy > 500L * 500 * (frame.length / 2);
    }

    private static boolean zero(byte[] frame) {
        for (byte b : frame) if (b != 0) return false;
        return true;
    }

    private void fail(AssistSurface.Problem p) { if (!cancelled) events.fail(turn, p); }
}
