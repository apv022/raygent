package app.raygent;

import java.io.IOException;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.Collections;
import java.util.List;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;

// Host test for one assistant voice turn. Without arguments: scripted microphone, speaker and link.
// With an origin (TestAssistTurnWithJava): the production AssistLink and PhoneLink against the real
// authenticated Go handler, a paired in-memory runner and the local speech fixture.
public final class AssistTurnTest {
    static void check(boolean ok, String what) { if (!ok) throw new AssertionError(what); }

    static final class Log implements AssistTurn.Events {
        final List<String> events = Collections.synchronizedList(new ArrayList<>());
        final CountDownLatch end = new CountDownLatch(1);
        public void runner(int t, String n) { events.add("runner:" + n); }
        public void listening(int t) { events.add("listening"); }
        public void thinking(int t) { events.add("thinking"); }
        public void speaking(int t) { events.add("speaking"); }
        public void done(int t, String chat) { events.add("done:" + chat); end.countDown(); }
        public void fail(int t, AssistSurface.Problem p) { events.add("fail:" + p); end.countDown(); }
    }

    /** Scripted mic: frames from a generator; records whether it is open. */
    static final class Mic implements AssistTurn.Mic {
        interface Frames { byte[] frame(int i); }
        final Frames frames;
        volatile boolean open, everOpened;
        volatile int read, opens;
        final CountDownLatch reading = new CountDownLatch(1);
        Mic(Frames f) { frames = f; }
        public void start() { open = true; everOpened = true; opens++; }
        public void read(byte[] out) throws Exception {
            if (!open) throw new IllegalStateException("closed");
            byte[] f = frames.frame(read++);
            System.arraycopy(f, 0, out, 0, out.length);
            if (read == 30) reading.countDown();
            Thread.sleep(0, 200_000);
        }
        public void stop() { open = false; }
    }

    static byte[] loud() { byte[] b = new byte[PhoneConversation.FRAME]; for (int i = 0; i < b.length; i += 2) { b[i] = 0x10; b[i + 1] = 0x10; } return b; }
    static byte[] quiet() { byte[] b = new byte[PhoneConversation.FRAME]; b[0] = 1; return b; }
    /** 0.5 s of speech then silence: one utterance. */
    static byte[] speech(int i) { return i >= 10 && i < 35 ? loud() : quiet(); }

    static final class Speaker implements AssistTurn.Speaker {
        volatile int plays;
        volatile boolean micOpenDuringPlay;
        Mic mic;
        public void play(byte[] pcm, AssistTurn.Live live) {
            plays++;
            if (mic != null && mic.open) micOpenDuringPlay = true;
        }
    }

    static class FakeLink implements AssistTurn.Link {
        String runner = "homelab";
        volatile int opens, turns, closes;
        byte[] reply = new byte[3200];
        IOException turnError;
        CountDownLatch inTurn = new CountDownLatch(1), release;
        public String explicitRunner() { return runner; }
        public void open(String r) { opens++; }
        public byte[] turn(byte[] wav) throws IOException {
            turns++;
            check(new String(wav, 0, 4).equals("RIFF"), "WAV framed by PhoneConversation");
            inTurn.countDown();
            if (release != null) try { release.await(5, TimeUnit.SECONDS); } catch (InterruptedException e) { throw new IOException(e); }
            if (closes > 0) throw new IOException("closed");
            if (turnError != null) throw turnError;
            return reply;
        }
        public String chat() { return "chat-7"; }
        public void close() { closes++; if (release != null) release.countDown(); }
    }

    static Log run(AssistTurn turn, Log log) throws Exception {
        Thread th = new Thread(turn);
        th.start();
        check(log.end.await(10, TimeUnit.SECONDS) || turn.cancelled(), "turn ended");
        th.join(5000);
        check(!th.isAlive(), "worker exits");
        return log;
    }

    public static void main(String[] args) throws Exception {
        if (args.length == 1) { live(args[0]); return; }
        happy();
        noRunner();
        silenced();
        noSpeech();
        tooLong();
        cancelListening();
        cancelThinking();
        transport();
        System.out.println("AssistTurnTest ok");
    }

    static void happy() throws Exception {
        Log l = new Log();
        Mic mic = new Mic(AssistTurnTest::speech);
        Speaker sp = new Speaker();
        sp.mic = mic;
        FakeLink link = new FakeLink();
        run(new AssistTurn(1, mic, sp, link, l), l);
        check(l.events.equals(Arrays.asList("runner:homelab", "listening", "thinking", "speaking", "done:chat-7")), "order " + l.events);
        check(link.turns == 1 && sp.plays == 1, "one send, one playback, no retry");
        check(!sp.micOpenDuringPlay && !mic.open && mic.opens == 1, "half duplex; mic closed after");
        check(link.closes >= 1, "link closed");
    }

    static void noRunner() throws Exception {
        Mic mic = new Mic(AssistTurnTest::speech);
        FakeLink link = new FakeLink();
        link.runner = null;
        Log l = new Log();
        run(new AssistTurn(1, mic, new Speaker(), link, l), l);
        check(l.events.equals(Arrays.asList("fail:NO_RUNNER")) && !mic.everOpened && link.opens == 0, "no runner never opens mic or link " + l.events);
    }

    static void silenced() throws Exception {
        Mic mic = new Mic(i -> new byte[PhoneConversation.FRAME]);
        FakeLink link = new FakeLink();
        Log l = new Log();
        run(new AssistTurn(1, mic, new Speaker(), link, l), l);
        check(l.events.contains("fail:MIC_SILENCED") && link.turns == 0 && !mic.open, "OS-silenced capture is reported, nothing sent " + l.events);
        check(mic.read == AssistTurn.SILENCED_FRAMES, "detected after 1.5 s");
    }

    static void noSpeech() throws Exception {
        Mic mic = new Mic(i -> quiet());
        FakeLink link = new FakeLink();
        Log l = new Log();
        run(new AssistTurn(1, mic, new Speaker(), link, l), l);
        check(l.events.contains("fail:NO_SPEECH") && link.turns == 0 && mic.read == AssistTurn.ONSET_FRAMES, "no onset in 8 s " + l.events);
    }

    static void tooLong() throws Exception {
        Mic mic = new Mic(i -> loud());
        FakeLink link = new FakeLink();
        Log l = new Log();
        run(new AssistTurn(1, mic, new Speaker(), link, l), l);
        check(l.events.contains("fail:TOO_LONG") && link.turns == 0 && !mic.open, "over 15 s never submits a partial " + l.events);
    }

    static void cancelListening() throws Exception {
        Mic mic = new Mic(i -> quiet());
        FakeLink link = new FakeLink();
        Log l = new Log();
        AssistTurn t = new AssistTurn(1, mic, new Speaker(), link, l);
        Thread th = new Thread(t);
        th.start();
        check(mic.reading.await(5, TimeUnit.SECONDS), "listening");
        t.cancel();
        th.join(3000);
        check(!th.isAlive() && !mic.open && link.turns == 0 && link.closes >= 1, "cancel closes mic at once, sends nothing");
        check(!l.events.contains("thinking") && l.events.stream().noneMatch(e -> e.startsWith("fail") || e.startsWith("done")), "no events after cancel " + l.events);
    }

    static void cancelThinking() throws Exception {
        Mic mic = new Mic(AssistTurnTest::speech);
        FakeLink link = new FakeLink();
        link.release = new CountDownLatch(1);
        Speaker sp = new Speaker();
        Log l = new Log();
        AssistTurn t = new AssistTurn(1, mic, sp, link, l);
        Thread th = new Thread(t);
        th.start();
        check(link.inTurn.await(5, TimeUnit.SECONDS), "request in flight");
        t.cancel();
        th.join(3000);
        check(!th.isAlive() && sp.plays == 0 && link.turns == 1, "cancel during request: no playback, no retry");
        check(l.events.stream().noneMatch(e -> e.startsWith("fail") || e.startsWith("done") || e.equals("speaking")), "no late reply " + l.events);
    }

    static void transport() throws Exception {
        Mic mic = new Mic(AssistTurnTest::speech);
        FakeLink link = new FakeLink();
        link.turnError = new IOException("runner offline");
        Log l = new Log();
        run(new AssistTurn(1, mic, new Speaker(), link, l), l);
        check(l.events.contains("fail:TRANSPORT") && link.turns == 1, "offline runner fails once, no retry " + l.events);
    }

    /** Production AssistLink + PhoneLink against the real handler. */
    static void live(String origin) throws Exception {
        Mic mic = new Mic(AssistTurnTest::speech);
        Speaker sp = new Speaker();
        sp.mic = mic;
        AssistLink link = new AssistLink(origin, "fixture", "native-fixture");
        Log l = new Log();
        run(new AssistTurn(3, mic, sp, link, l), l);
        check(l.events.size() == 5 && l.events.get(0).equals("runner:anchor") && l.events.get(1).equals("listening")
                && l.events.get(2).equals("thinking") && l.events.get(3).equals("speaking") && l.events.get(4).startsWith("done:"), "live order " + l.events);
        check(sp.plays == 1 && !sp.micOpenDuringPlay && !mic.open, "live: one reply played, half duplex");
        // A wrong control secret is refused by the server: no capture starts.
        Mic mic2 = new Mic(AssistTurnTest::speech);
        Log l2 = new Log();
        run(new AssistTurn(4, mic2, new Speaker(), new AssistLink(origin, "fixture", "wrong-secret"), l2), l2);
        check(l2.events.contains("fail:TRANSPORT") && !mic2.everOpened, "wrong native secret refused before capture " + l2.events);
        // A wrong cookie cannot even read settings.
        Log l3 = new Log();
        Mic mic3 = new Mic(AssistTurnTest::speech);
        run(new AssistTurn(5, mic3, new Speaker(), new AssistLink(origin, "nope", "native-fixture"), l3), l3);
        check(l3.events.equals(Arrays.asList("fail:BACKEND")) && !mic3.everOpened, "wrong cookie refused " + l3.events);
        System.out.println("AssistTurnTest live ok " + l.events);
    }
}
