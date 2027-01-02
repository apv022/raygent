package app.raygent;

import android.media.AudioFormat;
import android.media.AudioManager;
import android.media.AudioRecord;
import android.media.AudioTrack;
import android.media.MediaRecorder;
import android.os.SystemClock;

// This owner never holds an Activity, WebView or JavaScript callback.
final class PhoneWorker extends Thread implements VoiceService.Owner {
    final PhoneConversation call = new PhoneConversation();
    final PhoneLink link;
    final String runner;
    volatile String id;
    private Runnable finish;

    PhoneWorker(PhoneLink link, String runner) {
        super("Raygent conversation");
        this.link = link;
        this.runner = runner;
    }

    void begin(Runnable finish) {
        this.finish = finish;
        start();
    }

    public void stopped(boolean hangUp) {
        if (!call.active()) return;
        call.stop();
        interrupt();
        new Thread(link::close, "Raygent stop").start();
    }

    @Override public void run() {
        try {
            id = link.open(runner);
            if (!call.active()) return;
            new Thread(() -> {
                try { link.monitor(); } catch (Exception lost) { /* fail closed */ }
                finally { finish.run(); }
            }, "Raygent call lifetime").start();
            try (Devices devices = new Devices()) {
                call.run(devices, link);
            }
        } catch (Exception failed) {
            // No retry after interruption, loss of permissions or transport.
        } finally { finish.run(); }
    }

    private final class Devices implements PhoneConversation.Audio, AutoCloseable {
        static final int RATE = 16000, PCM = AudioFormat.ENCODING_PCM_16BIT;
        final AudioRecord mic = new AudioRecord(MediaRecorder.AudioSource.VOICE_COMMUNICATION,
            RATE, AudioFormat.CHANNEL_IN_MONO, PCM,
            Math.max(16000, AudioRecord.getMinBufferSize(RATE, AudioFormat.CHANNEL_IN_MONO, PCM)));

        public void listen() {
            if (!call.active() || mic.getState() != AudioRecord.STATE_INITIALIZED) throw new IllegalStateException();
            mic.startRecording();
            if (mic.getRecordingState() != AudioRecord.RECORDSTATE_RECORDING) throw new IllegalStateException();
        }

        public void read(byte[] frame) throws Exception {
            long deadline = SystemClock.elapsedRealtime() + 2000;
            for (int offset = 0; offset < frame.length;) {
                if (!call.active() || SystemClock.elapsedRealtime() >= deadline) throw new InterruptedException();
                int n = mic.read(frame, offset, frame.length-offset, AudioRecord.READ_NON_BLOCKING);
                if (n < 0) throw new IllegalStateException();
                if (n == 0) Thread.sleep(5);
                offset += n;
            }
        }

        public void pause() { mic.stop(); }
        static final int PLAY_RATE = PhoneConversation.PLAY_RATE;
        final int size = Math.max(PhoneConversation.BUFFER_BYTES, AudioTrack.getMinBufferSize(PLAY_RATE, AudioFormat.CHANNEL_OUT_MONO, PCM));
        AudioTrack speaker;
        int written;

        public void close() {
            try { flush(); } finally { mic.release(); }
        }

        public void play(byte[] pcm, int generation) throws Exception {
            if (speaker == null) {
                speaker = new AudioTrack(AudioManager.STREAM_MUSIC, PLAY_RATE, AudioFormat.CHANNEL_OUT_MONO,
                    PCM, size, AudioTrack.MODE_STREAM);
                if (speaker.getState() != AudioTrack.STATE_INITIALIZED) throw new IllegalStateException();
                speaker.play();
            }
            long deadline = SystemClock.elapsedRealtime() + 3000;
            for (int offset = 0; offset < pcm.length && call.active() && generation == link.generation;) {
                if (SystemClock.elapsedRealtime() >= deadline) throw new IllegalStateException();
                int n = speaker.write(pcm, offset, pcm.length - offset, AudioTrack.WRITE_NON_BLOCKING);
                if (n < 0) throw new IllegalStateException();
                offset += n;
                written += n;
                if (n == 0) Thread.sleep(5);
            }
        }

        public void drain(int generation) throws Exception {
            if (speaker == null) return;
            // A very short final utterance may not have reached the platform's
            // start threshold. Never pad individual codec frames.
            int minimum = speaker.getBufferSizeInFrames() * 2;
            if (written < minimum) play(new byte[minimum - written], generation);
            long deadline = SystemClock.elapsedRealtime() + 3000;
            while (call.active() && generation == link.generation && speaker.getPlaybackHeadPosition() < written/2) {
                if (SystemClock.elapsedRealtime() >= deadline) throw new IllegalStateException();
                Thread.sleep(5);
            }
        }

        public void flush() {
            if (speaker == null) return;
            try { speaker.pause(); speaker.flush(); }
            finally { speaker.release(); speaker = null; written = 0; }
        }
    }
}
