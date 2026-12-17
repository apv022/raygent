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
    private int pos, voiced, quiet;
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
                    wav = accept(frame);
                }
            } finally { audio.pause(); }
            if (ended) break;
            phase = "Waiting for reply";
            byte[] reply = link.turn(wav);
            if (!ended && reply.length > 0) {
                phase = "Speaking";
                audio.play(reply);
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
        boolean loud = energy > 500L * 500 * (FRAME / 2);
        if (speech.size() == 0) {
            System.arraycopy(frame, 0, onset[pos], 0, FRAME);
            pos = (pos + 1) % onset.length;
            voiced = loud ? voiced + 1 : 0;
            if (voiced < 5) return null;
            for (int i = 0; i < onset.length; i++) speech.write(onset[(pos+i)%onset.length], 0, FRAME);
        } else speech.write(frame, 0, FRAME);
        quiet = loud ? 0 : quiet + 1;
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
        return b.array();
    }
}
