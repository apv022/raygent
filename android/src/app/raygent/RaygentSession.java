package app.raygent;

import android.app.KeyguardManager;
import android.app.assist.AssistContent;
import android.app.assist.AssistStructure;
import android.content.BroadcastReceiver;
import android.content.Context;
import android.content.Intent;
import android.content.IntentFilter;
import android.content.pm.PackageManager;
import android.content.res.Configuration;
import android.media.AudioAttributes;
import android.media.AudioFormat;
import android.media.AudioRecord;
import android.media.AudioTrack;
import android.media.MediaRecorder;
import android.os.Build;
import android.os.Bundle;
import android.os.Handler;
import android.os.Looper;
import android.os.SystemClock;
import android.service.voice.VoiceInteractionSession;
import android.text.InputType;
import android.view.View;

import java.util.ArrayList;
import java.util.List;

/**
 * The assistant panel shown when the person invokes Raygent as Android's digital assistant.
 *
 * What it does, in order of the rules in android/ASSISTANT.md:
 *  - Shows a small card at the bottom of the screen (the session's own window, which the system
 *    draws for the selected assistant; no overlay permission, no accessibility service).
 *  - Opens the microphone only after the person taps Speak, and only while the panel is visible.
 *  - Sends exactly one utterance to the runner chosen under Settings → Run tasks on, through the
 *    voice lane's loopback path (AssistTurn/AssistLink/PhoneLink), and plays the reply.
 *  - Never acts from the lock screen.
 *  - Uses screen text only if Android delivered it for this showing (the person's "Use text from
 *    screen" setting); never requests a screenshot; keeps the text in memory until the panel hides,
 *    and passes it on only as a visible Chat draft when the person taps Ask about this screen.
 */
final class RaygentSession extends VoiceInteractionSession implements AssistPanel.Actions, Backend.Listener {
    private static final String RECORD_AUDIO = "android.permission.RECORD_AUDIO";
    private static final long BACKEND_WAIT_MS = 10_000;

    private final AssistSurface surface = new AssistSurface();
    private final Handler main = new Handler(Looper.getMainLooper());
    private AssistPanel panel;
    private AssistTurn current;
    private boolean startedBackend, listeningBackend;
    private int waitingTurn;
    private String origin, cookie, control;

    private final BroadcastReceiver lock = new BroadcastReceiver() {
        @Override public void onReceive(Context c, Intent i) {
            if (Intent.ACTION_SCREEN_OFF.equals(i.getAction())) { hide(); return; }
            boolean now = locked();
            surface.lockChanged(now);
            if (now) stopTurn();
            render();
        }
    };

    RaygentSession(Context context) { super(context); }

    @Override public void onCreate() {
        super.onCreate();
        // Raygent cannot read images, so it never asks Android for a screenshot of other apps.
        setDisabledShowContext(SHOW_WITH_SCREENSHOT);
        IntentFilter f = new IntentFilter();
        f.addAction(Intent.ACTION_SCREEN_OFF);
        f.addAction(Intent.ACTION_USER_PRESENT);
        if (Build.VERSION.SDK_INT >= 33) getContext().registerReceiver(lock, f, Context.RECEIVER_NOT_EXPORTED);
        else getContext().registerReceiver(lock, f);
    }

    @Override public View onCreateContentView() {
        panel = new AssistPanel(getContext(), this);
        render();
        return panel.root;
    }

    private boolean locked() {
        KeyguardManager k = getContext().getSystemService(KeyguardManager.class);
        return k != null && k.isKeyguardLocked();
    }

    @Override public void onShow(Bundle args, int showFlags) {
        super.onShow(args, showFlags);
        surface.show(locked());
        render();
    }

    @Override public void onHide() {
        stopTurn();
        surface.hide();
        AssistHandoff.clear();
        if (panel != null) panel.stopAnimation();
        releaseBackend();
        super.onHide();
    }

    @Override public void onDestroy() {
        stopTurn();
        releaseBackend();
        try { getContext().unregisterReceiver(lock); } catch (IllegalArgumentException ignored) { }
        super.onDestroy();
    }

    @Override public void onLockscreenShown() {
        surface.lockChanged(true);
        stopTurn();
        render();
    }

    @Override public void onBackPressed() {
        boolean wasBusy = surface.busy();
        if (surface.back()) { hide(); return; }
        if (wasBusy) stopTurn();
        render();
    }

    @Override public void onConfigurationChanged(Configuration c) {
        super.onConfigurationChanged(c);
        if (panel != null) { panel.fitWidth(); render(); }
    }

    @Override public void onComputeInsets(Insets out) {
        super.onComputeInsets(out); // whole window touchable: a tap on the scrim closes the panel
        if (panel != null && panel.card.getHeight() > 0) out.contentInsets.top = panel.cardTop();
    }

    // ---- screen context, delivered by Android only ------------------------------------------

    @Override public void onHandleAssist(Bundle data, AssistStructure structure, AssistContent content) {
        if (structure == null) { surface.screenContext(ScreenContext.notShared()); render(); return; }
        List<ScreenContext.Node> nodes = new ArrayList<>();
        for (int i = 0; i < structure.getWindowNodeCount() && nodes.size() < ScreenContext.MAX_NODES; i++)
            collect(structure.getWindowNodeAt(i).getRootViewNode(), nodes, 0);
        String app = "";
        if (structure.getActivityComponent() != null) {
            String pkg = structure.getActivityComponent().getPackageName();
            app = pkg;
            try {
                PackageManager pm = getContext().getPackageManager();
                app = pm.getApplicationLabel(pm.getApplicationInfo(pkg, 0)).toString();
            } catch (PackageManager.NameNotFoundException hidden) { /* package visibility: keep the name */ }
        }
        String web = content != null && content.getWebUri() != null ? content.getWebUri().toString() : null;
        surface.screenContext(ScreenContext.of(app, nodes, web));
        render();
    }

    @Override public void onHandleScreenshot(android.graphics.Bitmap screenshot) {
        // Disabled in onCreate; if a system still sends one, it is dropped unread.
    }

    private static void collect(AssistStructure.ViewNode n, List<ScreenContext.Node> out, int depth) {
        if (n == null || depth > 64 || out.size() >= ScreenContext.MAX_NODES || n.getVisibility() != View.VISIBLE) return;
        CharSequence t = n.getText();
        if (t != null && t.length() > 0) out.add(new ScreenContext.Node(t.toString(), secret(n)));
        for (int i = 0; i < n.getChildCount(); i++) collect(n.getChildAt(i), out, depth + 1);
    }

    /** Password fields and fields an app marks as passwords or card data are never kept. */
    static boolean secret(AssistStructure.ViewNode n) {
        int type = n.getInputType();
        int cls = type & InputType.TYPE_MASK_CLASS, v = type & InputType.TYPE_MASK_VARIATION;
        if (cls == InputType.TYPE_CLASS_TEXT && (v == InputType.TYPE_TEXT_VARIATION_PASSWORD
                || v == InputType.TYPE_TEXT_VARIATION_WEB_PASSWORD || v == InputType.TYPE_TEXT_VARIATION_VISIBLE_PASSWORD)) return true;
        if (cls == InputType.TYPE_CLASS_NUMBER && v == InputType.TYPE_NUMBER_VARIATION_PASSWORD) return true;
        String[] hints = n.getAutofillHints();
        if (hints != null) for (String h : hints) {
            String x = h == null ? "" : h.toLowerCase(java.util.Locale.ROOT);
            if (x.contains("password") || x.contains("creditcard") || x.contains("otp") || x.contains("smsotp")) return true;
        }
        return false;
    }

    // ---- actions ----------------------------------------------------------------------------

    @Override public void speakOrCancel() {
        if (surface.busy()) { surface.cancel(); stopTurn(); render(); return; }
        int t = surface.speak();
        if (t == 0) return;
        render();
        if (getContext().checkSelfPermission(RECORD_AUDIO) != PackageManager.PERMISSION_GRANTED) {
            surface.fail(t, AssistSurface.Problem.NO_MIC_PERMISSION);
            render();
            return;
        }
        if (origin != null) { begin(t); return; }
        waitingTurn = t;
        if (!listeningBackend) {
            listeningBackend = true;
            startedBackend = !Backend.alive();
            Backend.addListener(this);
            Backend.start(getContext());
        }
        main.postDelayed(() -> {
            if (waitingTurn == t && origin == null) { waitingTurn = 0; surface.fail(t, AssistSurface.Problem.BACKEND); render(); }
        }, BACKEND_WAIT_MS);
    }

    @Override public void ready(String url, String secret, String controlSecret) {
        origin = url;
        cookie = secret;
        control = controlSecret;
        int t = waitingTurn;
        waitingTurn = 0;
        if (t != 0 && t == surface.turn()) begin(t);
    }

    @Override public void stopped(int code) {
        origin = cookie = control = null;
        stopTurn();
        surface.fail(surface.turn(), AssistSurface.Problem.BACKEND);
        render();
    }

    private void begin(int t) {
        if (control == null) { surface.fail(t, AssistSurface.Problem.NOT_CONNECTED); render(); return; }
        AssistTurn turn = new AssistTurn(t, new Mic(), new Speaker(), new AssistLink(origin, cookie, control), new AssistTurn.Events() {
            public void runner(int n, String name) { post(() -> surface.runner(n, name)); }
            public void listening(int n) { post(() -> surface.listening(n)); }
            public void thinking(int n) { post(() -> surface.thinking(n)); }
            public void speaking(int n) { post(() -> surface.speaking(n)); }
            public void done(int n, String chat) { post(() -> surface.done(n, chat)); }
            public void fail(int n, AssistSurface.Problem p) { post(() -> surface.fail(n, p)); }
        });
        current = turn;
        new Thread(turn, "Raygent assistant turn").start();
    }

    private void post(Runnable r) { main.post(() -> { r.run(); render(); }); }

    private void stopTurn() {
        AssistTurn t = current;
        current = null;
        waitingTurn = 0;
        if (t != null) new Thread(t::cancel, "Raygent assistant cancel").start();
    }

    private void releaseBackend() {
        if (!listeningBackend) return;
        listeningBackend = false;
        Backend.removeListener(this);
        origin = cookie = control = null;
        // Stop the binary only if the panel started it and no Raygent screen is using it.
        if (startedBackend && !Backend.usedBesides(this) && VoiceService.phone() == null) Backend.stop();
        startedBackend = false;
    }

    @Override public void askAboutScreen() {
        if (!surface.canAskAboutScreen()) return;
        String key = AssistHandoff.park(surface.screen().draft(),
                "Screen text from Android is in your message. It goes to your chosen runner only when you press Send.");
        launch(new Intent(getContext(), MainActivity.class).setAction(MainActivity.ACTION_ASSIST_SCREEN)
                .putExtra(MainActivity.EXTRA_HANDOFF, key));
    }

    @Override public void openChat() {
        if (!surface.canOpenChat()) return;
        Intent i = new Intent(getContext(), MainActivity.class);
        String chat = surface.chat();
        if (chat != null) i.putExtra("chat", chat);
        else i.setAction(MainActivity.ACTION_FOCUS_PROMPT);
        launch(i);
    }

    private void launch(Intent i) {
        // The system binds a shown session with BIND_ALLOW_BACKGROUND_ACTIVITY_STARTS.
        i.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK);
        try { getContext().startActivity(i); }
        catch (RuntimeException e) { return; }
        hide();
    }

    @Override public void close() { hide(); }

    private void render() { if (panel != null) panel.render(surface); }

    // ---- Android audio for one turn -----------------------------------------------------------

    /** VOICE_RECOGNITION: the source the audio policy lets the visible assistant capture. */
    private static final class Mic implements AssistTurn.Mic {
        private static final int RATE = 16000, PCM = AudioFormat.ENCODING_PCM_16BIT;
        private AudioRecord rec;
        private boolean stopped;

        @Override public synchronized void start() {
            if (stopped) throw new IllegalStateException("canceled");
            rec = new AudioRecord(MediaRecorder.AudioSource.VOICE_RECOGNITION, RATE, AudioFormat.CHANNEL_IN_MONO, PCM,
                    Math.max(16000, AudioRecord.getMinBufferSize(RATE, AudioFormat.CHANNEL_IN_MONO, PCM)));
            if (rec.getState() != AudioRecord.STATE_INITIALIZED) { release(); throw new IllegalStateException("no mic"); }
            rec.startRecording();
            if (rec.getRecordingState() != AudioRecord.RECORDSTATE_RECORDING) { release(); throw new IllegalStateException("busy"); }
        }

        @Override public void read(byte[] frame) throws Exception {
            long deadline = SystemClock.elapsedRealtime() + 2000;
            for (int off = 0; off < frame.length;) {
                int n;
                synchronized (this) {
                    if (stopped || rec == null) throw new InterruptedException();
                    n = rec.read(frame, off, frame.length - off, AudioRecord.READ_NON_BLOCKING);
                }
                if (n < 0) throw new IllegalStateException("read " + n);
                if (n == 0) {
                    if (SystemClock.elapsedRealtime() >= deadline) throw new IllegalStateException("stalled");
                    Thread.sleep(5);
                }
                off += n;
            }
        }

        @Override public synchronized void stop() { stopped = true; release(); }

        private void release() {
            if (rec == null) return;
            try { rec.stop(); } catch (IllegalStateException ignored) { }
            rec.release();
            rec = null;
        }
    }

    private static final class Speaker implements AssistTurn.Speaker {
        @Override public void play(byte[] pcm, AssistTurn.Live live) throws Exception {
            int out = AudioFormat.CHANNEL_OUT_MONO, enc = AudioFormat.ENCODING_PCM_16BIT, rate = 16000;
            int size = Math.max(3840, AudioTrack.getMinBufferSize(rate, out, enc));
            AudioTrack t = new AudioTrack.Builder()
                    .setAudioAttributes(new AudioAttributes.Builder().setUsage(AudioAttributes.USAGE_ASSISTANT)
                            .setContentType(AudioAttributes.CONTENT_TYPE_SPEECH).build())
                    .setAudioFormat(new AudioFormat.Builder().setEncoding(enc).setSampleRate(rate).setChannelMask(out).build())
                    .setBufferSizeInBytes(size).setTransferMode(AudioTrack.MODE_STREAM).build();
            try {
                if (pcm.length < size) pcm = java.util.Arrays.copyOf(pcm, size);
                long deadline = SystemClock.elapsedRealtime() + 3000 + pcm.length / 32;
                t.play();
                int off = 0;
                while (live.live() && t.getPlaybackHeadPosition() < pcm.length / 2) {
                    if (SystemClock.elapsedRealtime() >= deadline) throw new IllegalStateException("playback stalled");
                    if (off < pcm.length) {
                        int n = t.write(pcm, off, pcm.length - off, AudioTrack.WRITE_NON_BLOCKING);
                        if (n < 0) throw new IllegalStateException("write " + n);
                        off += n;
                    }
                    Thread.sleep(5);
                }
            } finally {
                try { t.pause(); t.flush(); } finally { t.release(); }
            }
        }
    }
}
