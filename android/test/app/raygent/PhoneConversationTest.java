package app.raygent;

import java.net.HttpURLConnection;
import java.net.URL;
import java.nio.charset.StandardCharsets;
import java.util.Arrays;
import java.util.concurrent.atomic.AtomicBoolean;

// Run by TestPhonePCMWithJava against the app's real authenticated HTTP handler.
public final class PhoneConversationTest {
    static String status(String origin) throws Exception {
        HttpURLConnection c = (HttpURLConnection)new URL(origin + "/api/android/voice-control/status").openConnection();
        c.setRequestProperty("Cookie", "raygent_ui=fixture");
        c.setReadTimeout(2000);
        try { return new String(c.getInputStream().readAllBytes(), StandardCharsets.UTF_8); }
        finally { c.disconnect(); }
    }

    static byte[] frame(int amplitude, boolean sine) {
        byte[] f = new byte[PhoneConversation.FRAME];
        for (int j = 0; j < f.length / 2; j++) {
            short x = (short)(sine ? amplitude * Math.sin(2*Math.PI*400*j/16000) : (j % 2 == 0 ? amplitude : -amplitude));
            f[2*j] = (byte)x; f[2*j+1] = (byte)(x >> 8);
        }
        return f;
    }

    // Steady noise above the fixed level must neither start a turn nor hold
    // one open; speech over it still ends after the usual quiet second.
    static void noiseChecks() {
        PhoneConversation c = new PhoneConversation();
        byte[] fan = frame(560, false), voice = frame(8000, true);
        for (int i = 0; i < 200; i++) if (c.accept(fan) != null) throw new AssertionError("noise started a turn");
        for (int i = 0; i < 40; i++) if (c.accept(voice) != null) throw new AssertionError("ended during speech");
        byte[] wav = null;
        int n = 0;
        while (wav == null && n < 80) { wav = c.accept(fan); n++; }
        if (wav == null || n != 50) throw new AssertionError("no endpoint in noise: " + n);
        // A lone burst in the pause is ignored; two loud frames resume speech.
        c = new PhoneConversation();
        for (int i = 0; i < 40; i++) c.accept(voice);
        byte[] silent = new byte[PhoneConversation.FRAME];
        for (int i = 0; i < 50; i++) { // 49 quiet frames and one burst
            if (c.accept(i == 25 ? voice : silent) != null) throw new AssertionError("early endpoint");
        }
        if (c.accept(silent) == null) throw new AssertionError("burst reset the pause");
        // A long request is sent at the limit, and what follows is captured as the next one.
        c = new PhoneConversation();
        c.maxSeconds = 15;
        wav = null;
        for (n = 0; wav == null && n < 760; n++) wav = c.accept(voice);
        if (wav == null || wav.length != 44 + 15 * 32000) throw new AssertionError("no turn at the limit: " + n);
        for (int i = 0; i < 40; i++) if (c.accept(voice) != null) throw new AssertionError("ended during speech");
        wav = null;
        for (n = 0; wav == null && n < 60; n++) wav = c.accept(silent);
        if (wav == null || wav.length < 44 + 40 * 640) throw new AssertionError("the rest was lost");
        c.stop();
        try { c.accept(silent); throw new AssertionError("capture after End"); }
        catch (IllegalStateException expected) { /* stopped */ }
    }

    public static void main(String[] args) throws Exception {
        noiseChecks();
        String origin = args[0];
        PhoneConversation call = new PhoneConversation();
        PhoneLink link = new PhoneLink(origin, "fixture", "native-fixture");
        String id = link.open("anchor");
        AtomicBoolean lost = new AtomicBoolean();
        Thread monitor = new Thread(() -> {
            try { link.monitor(); } catch (Exception ignored) {}
            finally { lost.set(true); }
        });
        monitor.start();
        if (args.length == 2) {
            // Stop while transcription is in flight. No final or replay is allowed.
            AtomicBoolean replied = new AtomicBoolean();
            Thread send = new Thread(() -> {
                try {
                    byte[] loud = new byte[PhoneConversation.FRAME];
                    Arrays.fill(loud, (byte)10);
                    for (int i=0;i<25;i++) call.accept(loud);
                    byte[] wav = null;
                    while (wav == null) wav = call.accept(new byte[PhoneConversation.FRAME]);
                    link.turn(wav);
                    replied.set(true);
                } catch (java.io.IOException expected) {}
            });
            send.start();
            // The Go fixture signals from inside transcription, after the WAV upload.
            if (System.in.read() != 1 || !status(origin).contains("\"busy\":true"))
                throw new AssertionError("no pending turn");
            call.stop();
            link.close();
            send.join(3000);
            monitor.join(3000);
            if (send.isAlive() || replied.get() || !lost.get()) throw new AssertionError("late audio");
            return;
        }
        try {
            call.run(new PhoneConversation.Audio() {
                int i, plays;
                boolean listening;
                public void listen() {
                    if (listening) throw new AssertionError("capture restarted");
                    listening = true;
                }
                public void read(byte[] frame) throws Exception {
                    if (!listening || ++i > 5000) throw new AssertionError("no reply");
                    // The microphone stays open while the reply is being worked on.
                    if (i > 100) Thread.sleep(2);
                    Arrays.fill(frame, (byte)0);
                    if (i > 10 && i <= 40) {
                        for (int j=0; j<frame.length/2; ++j) {
                            short x = (short)(8000 * Math.sin(2*Math.PI*400*j/16000));
                            frame[2*j]=(byte)x; frame[2*j+1]=(byte)(x>>8);
                        }
                    }
                }
                public void pause() { listening = false; }
                int frames, drains;
                public void flush() {
                    if (plays == 1 && (frames != 1 || drains != 0)) throw new AssertionError("did not cut pending audio");
                    if (plays == 2 && (frames != 4 || drains != 1)) throw new AssertionError("missing PCM or drain");
                    frames = 0;
                    i = 0;
                }
                public void drain(int generation) {
                    if (plays != 2 || frames != 4 || generation != link.generation) throw new AssertionError("stale playback");
                    drains++;
                    call.stop();
                }
                public void play(byte[] pcm, int generation) throws Exception {
                    if (listening || i < 90 || pcm.length != 3200 || pcm[0] != 42) throw new AssertionError("bad playback");
                    if (!"Speaking".equals(call.phase())) throw new AssertionError(call.phase());
                    if (++frames > 1) return;
                    if (++plays == 1) {
                        // A new observer after a renderer gap must see the same generation.
                        Thread.sleep(1100);
                        String snapshot = status(origin);
                        if (lost.get() || !snapshot.contains(id) || !snapshot.contains("fixture-chat")) throw new AssertionError(snapshot);
                        link.interruptSpeech();
                    }
                }
            }, link);
        } finally { link.close(); }
        monitor.join(3000);
        if (!lost.get() || !status(origin).contains("\"control_connected\":false")) throw new AssertionError("still active");
        System.out.println("Native PCM, interrupt, rejoin, four-frame reply, drain and End passed");
    }
}
