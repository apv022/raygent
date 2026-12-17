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
        public void close() { mic.release(); }

        public void play(byte[] pcm) throws Exception {
            int output = AudioFormat.CHANNEL_OUT_MONO;
            int size = Math.max(3840, AudioTrack.getMinBufferSize(RATE, output, PCM));
            AudioTrack speaker = new AudioTrack(AudioManager.STREAM_MUSIC, RATE, output, PCM, size, AudioTrack.MODE_STREAM);
            try {
                if (pcm.length < size) pcm = java.util.Arrays.copyOf(pcm, size);
                long deadline = SystemClock.elapsedRealtime() + 3000 + pcm.length / 32;
                speaker.play();
                int offset = 0;
                while (call.active() && speaker.getPlaybackHeadPosition() < pcm.length/2) {
                    if (SystemClock.elapsedRealtime() >= deadline) throw new IllegalStateException();
                    if (offset < pcm.length) {
                        int n = speaker.write(pcm, offset, pcm.length-offset, AudioTrack.WRITE_NON_BLOCKING);
                        if (n < 0) throw new IllegalStateException();
                        offset += n;
                    }
                    Thread.sleep(5);
                }
            } finally {
                try { speaker.pause(); speaker.flush(); } finally { speaker.release(); }
            }
        }
    }
}
