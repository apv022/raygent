package app.raygent;

import java.io.ByteArrayOutputStream;
import java.nio.ByteBuffer;
import java.nio.ByteOrder;
import java.nio.charset.StandardCharsets;

// The microphone is open whenever Raygent is not speaking, also while it works, so the owner
// can add to the task or stop it. Buffer only a short onset and one bounded utterance. One that
// reaches the limit is sent and the rest follows as the next. Never submit one cut off by End.
final class PhoneConversation {
    static final int FRAME = 640; // 20 ms of mono signed 16 kHz PCM
    // Three 80 ms blocks protect the beginning of a reply during cold startup.
    static final int PLAY_RATE = 24000, BLOCK_BYTES = 3840, BUFFER_BYTES = 3 * BLOCK_BYTES;
    private final ByteArrayOutputStream speech = new ByteArrayOutputStream();
    private final byte[][] onset = new byte[10][FRAME];
    private int pos, voiced, quiet, skip;
    private boolean wasLoud;
    // Noise floor: the quietest frame (mean square) of the last ~3 s, kept
    // as six half-second bins plus the current one, as in ui/voice-audio.js.
    private final long[] mins = new long[6];
    private int bins, binFrames;
    private long binMin = Long.MAX_VALUE;
    private volatile boolean ended;
    private volatile String phase = "Connecting";
    private volatile PhoneLink link;
    int maxSeconds = 15;

    private final java.util.concurrent.atomic.AtomicInteger sending = new java.util.concurrent.atomic.AtomicInteger();

    String phase() {
        PhoneLink l = link;
        if (ended || !phase.isEmpty() || l == null) return ended ? "Ended" : phase;
        return sending.get() > 0 ? "Recognizing" : l.phase;
    }
    void stop() { ended = true; }
    boolean active() { return !ended; }

    interface Audio {
        void listen() throws Exception;
        void read(byte[] frame) throws Exception;
        void pause();
        void play(byte[] pcm, int generation) throws Exception;
        void drain(int generation) throws Exception;
        void flush();
    }

    void run(Audio audio, PhoneLink link) throws Exception {
        this.link = link;
        maxSeconds = link.maxSeconds;
        byte[] frame = new byte[FRAME];
        // Utterances go out in order on their own thread. A failed one ends the call: whether it
        // arrived is unknown, and it is never sent again.
        java.util.concurrent.LinkedBlockingQueue<byte[]> out = new java.util.concurrent.LinkedBlockingQueue<>();
        java.util.concurrent.atomic.AtomicReference<Exception> failed = new java.util.concurrent.atomic.AtomicReference<>();
        Thread sender = new Thread(() -> {
            try { while (!ended) { link.turn(out.take()); sending.decrementAndGet(); } }
            catch (InterruptedException stop) { /* the call is over */ }
            catch (Exception e) { failed.set(e); }
        }, "Raygent words");
        sender.start();
        phase = "";
        boolean open = false;
        PhoneLink.Sound pending = null;
        try {
            while (!ended) {
                if (failed.get() != null) throw failed.get();
                // Let the owner finish a sentence before the next piece of speech plays.
                PhoneLink.Sound words = pending;
                pending = null;
                if (words == null && speech.size() == 0) words = link.speech();
                if (words != null && words.generation == link.generation && words.pcm.length > 0) {
                    if (open) { audio.pause(); open = false; }
                    phase = "Speaking";
                    int generation = words.generation;
                    try {
                        while (!ended && generation == link.generation) {
                            if (words != null) {
                                if (words.generation != generation) break;
                                if (words.pcm.length == 0) {
                                    audio.drain(generation);
                                    break;
                                }
                                audio.play(words.pcm, generation);
                            }
                            if (generation != link.generation) break;
                            words = link.next();
                            // A cut may have arrived while poll was sleeping.
                            // Leave the first frame of the new reply intact.
                            if (words != null && words.generation != generation) pending = words;
                        }
                    } finally { audio.flush(); }
                    phase = "";
                    forget();
                    skip = 8; // 160 ms, until the room's echo of the voice has died away
                    continue;
                }
                if (!open) { audio.listen(); open = true; }
                audio.read(frame);
                if (skip > 0) { skip--; continue; }
                byte[] wav = ended ? null : accept(frame);
                if (wav != null) { sending.incrementAndGet(); out.add(wav); }
            }
        } finally {
            sender.interrupt();
            if (open) audio.pause();
        }
    }

    private void forget() {
        speech.reset();
        for (byte[] old : onset) java.util.Arrays.fill(old, (byte)0);
        voiced = quiet = pos = 0;
        wasLoud = false;
    }

    byte[] accept(byte[] frame) {
        if (ended || frame.length != FRAME) throw new IllegalStateException();
        long energy = 0;
        for (int i = 0; i < FRAME; i += 2) {
            int x = (frame[i] & 255) | (frame[i+1] << 8);
            energy += x*x;
        }
        long meanSquare = energy / (FRAME / 2);
        // Louder than a fixed level and than 2.5 times the room's noise
        // (capped), so a steady fan or hum does not hold the turn open.
        long noise = Math.min(floor(meanSquare), 655L * 655);
        boolean loud = meanSquare > Math.max(500L * 500, noise * 25 / 4);
        if (speech.size() == 0) {
            System.arraycopy(frame, 0, onset[pos], 0, FRAME);
            pos = (pos + 1) % onset.length;
            voiced = loud ? voiced + 1 : 0;
            if (voiced < 5) return null;
            for (int i = 0; i < onset.length; i++) speech.write(onset[(pos+i)%onset.length], 0, FRAME);
        } else speech.write(frame, 0, FRAME);
        // A lone loud frame in a pause is a noise burst, not speech resuming.
        if (!loud) quiet++;
        else if (wasLoud) quiet = 0;
        wasLoud = loud;
        if (quiet < 50 && speech.size() + FRAME <= maxSeconds * 32000) return null;
        int n = speech.size();
        ByteBuffer b = ByteBuffer.allocate(44 + n).order(ByteOrder.LITTLE_ENDIAN);
        b.put("RIFF".getBytes(StandardCharsets.US_ASCII)).putInt(n+36)
            .put("WAVEfmt ".getBytes(StandardCharsets.US_ASCII)).putInt(16)
            .putShort((short)1).putShort((short)1).putInt(16000).putInt(32000)
            .putShort((short)2).putShort((short)16)
            .put("data".getBytes(StandardCharsets.US_ASCII)).putInt(n).put(speech.toByteArray());
        forget();
        return b.array();
    }

    private long floor(long meanSquare) {
        binMin = Math.min(binMin, meanSquare);
        if (++binFrames == 25) {
            mins[bins++ % mins.length] = binMin;
            binMin = Long.MAX_VALUE;
            binFrames = 0;
        }
        long low = binMin;
        for (int i = 0; i < Math.min(bins, mins.length); i++) low = Math.min(low, mins[i]);
        return low;
    }
}
