package app.raygent;

import java.io.ByteArrayOutputStream;
import java.nio.ByteBuffer;
import java.nio.ByteOrder;
import java.nio.charset.StandardCharsets;

// Half duplex. Buffer only a short onset and one bounded utterance. Never
// submit an unfinished utterance when capture stops or the time limit hits.
final class PhoneConversation {
    static final int FRAME = 640; // 20 ms of mono signed 16 kHz PCM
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

    String phase() { return ended ? "Ended" : phase; }
    void stop() { ended = true; }
    boolean active() { return !ended; }

    interface Audio {
        void listen() throws Exception;
        void read(byte[] frame) throws Exception;
        void pause();
        void play(byte[] pcm) throws Exception;
    }

    void run(Audio audio, PhoneLink link) throws Exception {
        byte[] frame = new byte[FRAME];
        while (!ended) {
            phase = "Listening";
            audio.listen();
            byte[] wav = null;
            try {
                while (!ended && wav == null) {
                    audio.read(frame);
                    // Let the room's echo of the reply die away before listening.
                    if (skip > 0) { skip--; continue; }
                    wav = accept(frame);
                }
            } finally { audio.pause(); }
            if (ended) break;
            phase = "Waiting for reply";
            byte[] reply = link.turn(wav);
            if (!ended && reply.length > 0) {
                phase = "Speaking";
                audio.play(reply);
                skip = 8; // 160 ms
            }
        }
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
        if (speech.size() > 15 * 32000) throw new IllegalStateException("utterance too long");
        if (quiet < 50) return null;
        int n = speech.size();
        ByteBuffer b = ByteBuffer.allocate(44 + n).order(ByteOrder.LITTLE_ENDIAN);
        b.put("RIFF".getBytes(StandardCharsets.US_ASCII)).putInt(n+36)
            .put("WAVEfmt ".getBytes(StandardCharsets.US_ASCII)).putInt(16)
            .putShort((short)1).putShort((short)1).putInt(16000).putInt(32000)
            .putShort((short)2).putShort((short)16)
            .put("data".getBytes(StandardCharsets.US_ASCII)).putInt(n).put(speech.toByteArray());
        speech.reset();
        for (byte[] old : onset) java.util.Arrays.fill(old, (byte)0);
        voiced = quiet = pos = 0;
        wasLoud = false;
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
