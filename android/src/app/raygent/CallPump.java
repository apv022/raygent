package app.raygent;

import android.media.AudioFormat;
import android.media.AudioManager;
import android.media.AudioRecord;
import android.media.AudioTrack;
import android.media.MediaRecorder;
import android.media.audiofx.AcousticEchoCanceler;
import android.os.Handler;
import android.os.Looper;
import android.util.Base64;
import org.json.JSONObject;
import java.util.concurrent.ArrayBlockingQueue;
import java.util.concurrent.TimeUnit;

// One round trip at a time. Android owns the audio clock. The authenticated
// page still runs turn detection, cancellation and the paired-host protocol.
final class CallPump extends Thread {
    private static final int RATE = 16000, PLAY_RATE = PhoneConversation.PLAY_RATE, PCM = AudioFormat.ENCODING_PCM_16BIT;
    private final Handler main = new Handler(Looper.getMainLooper());
    private final VoiceService.Listener page;
    private final Runnable failed;
    private volatile boolean closed;

    CallPump(VoiceService.Listener page, Runnable failed) {
        super("Raygent audio");
        this.page = page;
        this.failed = failed;
    }

    void close() {
        closed = true;
        interrupt();
    }

    private JSONObject exchange(String args) throws Exception {
        ArrayBlockingQueue<String> result = new ArrayBlockingQueue<>(1);
        main.post(() -> {
            if (!closed) page.tick(args, value -> result.offer(value == null ? "null" : value));
        });
        String reply = result.poll(3, TimeUnit.SECONDS);
        if (reply == null || closed) throw new InterruptedException();
        return new JSONObject(reply);
    }

    @Override public void run() {
        AudioRecord mic = null;
        AcousticEchoCanceler echo = null;
        AudioTrack speaker = null;
        try {
            int input = AudioFormat.CHANNEL_IN_MONO, output = AudioFormat.CHANNEL_OUT_MONO;
            mic = new AudioRecord(MediaRecorder.AudioSource.VOICE_COMMUNICATION, RATE, input,
                    PCM, Math.max(16000, AudioRecord.getMinBufferSize(RATE, input, PCM)));
            if (mic.getState() != AudioRecord.STATE_INITIALIZED) throw new IllegalStateException();
            if (AcousticEchoCanceler.isAvailable()) echo = AcousticEchoCanceler.create(mic.getAudioSessionId());
            boolean aec = echo != null && echo.setEnabled(true) == 0 && echo.getEnabled();
            speaker = new AudioTrack(AudioManager.STREAM_MUSIC, PLAY_RATE, output, PCM,
                    Math.max(PhoneConversation.BUFFER_BYTES, AudioTrack.getMinBufferSize(PLAY_RATE, output, PCM)), AudioTrack.MODE_STREAM);
            if (speaker.getState() != AudioTrack.STATE_INITIALIZED) throw new IllegalStateException();
            // A foreground notification alone does not prove that the audio devices opened.
            main.post(() -> { if (!closed) page.ready(); });
            byte[] frame = new byte[1280]; // two 20 ms frames
            int capture = -1, playback = -1, written = 0;
            long advanced = 0;
            int lastHead = 0;
            while (!closed) {
                String pcm = "";
                if (capture >= 0) {
                    int n = 0;
                    long deadline = android.os.SystemClock.elapsedRealtime() + 2000;
                    while (!closed && n < frame.length) {
                        int read = mic.read(frame, n, frame.length - n, AudioRecord.READ_NON_BLOCKING);
                        if (read < 0 || android.os.SystemClock.elapsedRealtime() >= deadline)
                            throw new IllegalStateException();
                        if (read == 0) Thread.sleep(5);
                        n += read;
                    }
                    if (closed) break;
                    pcm = Base64.encodeToString(frame, Base64.NO_WRAP);
                } else if (playback >= 0) Thread.sleep(20);
                int head = speaker.getPlaybackHeadPosition();
                int queued = Math.max(0, written - head);
                long now = android.os.SystemClock.elapsedRealtime();
                if (queued == 0 || lastHead != head) advanced = now;
                else if (now - advanced > 3000) throw new IllegalStateException();
                lastHead = head;
                JSONObject next = exchange(capture + ",'" + pcm + "'," + aec + "," + playback + "," + queued
                        + "," + speaker.getBufferSizeInFrames());
                int listen = next.getInt("capture");
                if (listen != capture) {
                    if (capture >= 0) mic.stop();
                    if (listen >= 0 && !closed) {
                        mic.startRecording();
                        if (mic.getRecordingState() != AudioRecord.RECORDSTATE_RECORDING)
                            throw new IllegalStateException();
                    }
                    capture = listen;
                }
                int play = next.getInt("play");
                if (play != playback) {
                    if (written > 0) {
                        speaker.pause();
                        speaker.flush();
                    }
                    playback = play;
                    written = 0;
                }
                String data = next.optString("audio");
                boolean pad = next.optBoolean("drain") && written > 0 && written < speaker.getBufferSizeInFrames();
                if ((!data.isEmpty() || pad) && !closed) {
                    byte[] bytes = pad ? new byte[2 * Math.min(PhoneConversation.BLOCK_BYTES / 2, speaker.getBufferSizeInFrames()-written)]
                            : Base64.decode(data, Base64.NO_WRAP);
                    if (bytes.length > PhoneConversation.BLOCK_BYTES || bytes.length % 2 != 0) throw new IllegalStateException();
                    if (written == 0) speaker.play();
                    long deadline = android.os.SystemClock.elapsedRealtime() + 1000;
                    for (int offset = 0; !closed && offset < bytes.length;) {
                        int n = speaker.write(bytes, offset, bytes.length - offset, AudioTrack.WRITE_NON_BLOCKING);
                        if (n < 0 || android.os.SystemClock.elapsedRealtime() > deadline)
                            throw new IllegalStateException();
                        if (n == 0) Thread.sleep(5);
                        offset += n;
                        written += n / 2;
                    }
                }
            }
        } catch (Exception failure) {
            main.post(() -> { if (!closed) failed.run(); });
        } finally {
            if (echo != null) echo.release();
            if (mic != null) mic.release();
            if (speaker != null) speaker.release();
        }
    }
}
