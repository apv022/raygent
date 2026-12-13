package app.raygent;

import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.app.Person;
import android.app.Service;
import android.content.Context;
import android.content.Intent;
import android.content.pm.PackageManager;
import android.content.pm.ServiceInfo;
import android.os.Build;
import android.os.Bundle;
import android.os.Handler;
import android.os.IBinder;
import android.os.Looper;
import android.speech.RecognitionListener;
import android.speech.RecognizerIntent;
import android.speech.SpeechRecognizer;
import android.speech.tts.TextToSpeech;
import android.speech.tts.UtteranceProgressListener;

import org.json.JSONException;
import org.json.JSONObject;

import java.util.ArrayList;
import java.util.List;
import java.util.Locale;

/**
 * A voice call with Raygent. It runs only while a call the person started is on: a foreground
 * service of type microphone, so the call keeps going with the screen locked, with an ongoing
 * call notification (End and Mute) the whole time the microphone may be used. Speech goes to
 * the phone's own recognizer (on-device when Android offers it) and replies are read by the
 * phone's text-to-speech; no audio is stored or sent by Raygent. The page drives the turns:
 * listen, send the words as a normal turn, speak the reply, listen again.
 */
public class VoiceService extends Service {
    /** What the page hears about the call; MainActivity forwards these to the WebView. */
    interface Listener { void voiceEvent(String json); }

    private static final String CHANNEL = "call";
    private static final int ID = 2;
    private static final String END = "app.raygent.voice.END";
    private static final String MUTE = "app.raygent.voice.MUTE";
    static final String RECORD_AUDIO = "android.permission.RECORD_AUDIO";

    private static final List<Listener> listeners = new ArrayList<>();
    private static VoiceService current;

    private final Handler main = new Handler(Looper.getMainLooper());
    private SpeechRecognizer rec;
    private TextToSpeech tts;
    private boolean ttsReady, muted, listening;
    private String pendingSpeech;

    static void addListener(Listener l) { synchronized (listeners) { if (!listeners.contains(l)) listeners.add(l); } }
    static void removeListener(Listener l) { synchronized (listeners) { listeners.remove(l); } }

    static boolean available(Context c) { return SpeechRecognizer.isRecognitionAvailable(c); }
    static boolean running() { return current != null; }

    /** Starts a call. The caller has checked that the person granted RECORD_AUDIO. */
    static void start(Context c) { c.startForegroundService(new Intent(c, VoiceService.class)); }

    static void stop(Context c) { c.stopService(new Intent(c, VoiceService.class)); }

    /** Runs a call action on the main thread if a call is on. */
    static void withCall(final Call f) {
        new Handler(Looper.getMainLooper()).post(new Runnable() {
            public void run() { if (current != null) f.run(current); }
        });
    }
    interface Call { void run(VoiceService s); }

    private static void emit(String type, String key, String value) {
        JSONObject o = new JSONObject();
        try {
            o.put("type", type);
            if (key != null) o.put(key, value);
        } catch (JSONException e) {
            return;
        }
        String json = o.toString();
        List<Listener> ls;
        synchronized (listeners) { ls = new ArrayList<>(listeners); }
        for (Listener l : ls) l.voiceEvent(json);
    }

    @Override
    public void onCreate() {
        super.onCreate();
        NotificationManager nm = getSystemService(NotificationManager.class);
        NotificationChannel ch = new NotificationChannel(CHANNEL, "Voice calls", NotificationManager.IMPORTANCE_DEFAULT);
        ch.setSound(null, null);
        ch.setShowBadge(false);
        nm.createNotificationChannel(ch);
        Notification n = notification();
        try {
            if (Build.VERSION.SDK_INT >= 30) startForeground(ID, n, ServiceInfo.FOREGROUND_SERVICE_TYPE_MICROPHONE);
            else startForeground(ID, n);
        } catch (RuntimeException e) {
            // No microphone permission, or Android refused a microphone service from the background.
            emit("error", "text", "Android didn't allow the call to start: " + e.getMessage());
            stopSelf();
            return;
        }
        if (checkSelfPermission(RECORD_AUDIO) != PackageManager.PERMISSION_GRANTED) {
            emit("error", "text", "Raygent doesn't have the microphone permission.");
            stopSelf();
            return;
        }
        current = this;
        tts = new TextToSpeech(this, new TextToSpeech.OnInitListener() {
            public void onInit(int status) {
                ttsReady = status == TextToSpeech.SUCCESS;
                if (!ttsReady) { emit("error", "text", "This phone has no text-to-speech voice set up."); return; }
                tts.setLanguage(Locale.getDefault());
                if (pendingSpeech != null) { String t = pendingSpeech; pendingSpeech = null; speak(t); }
            }
        });
        tts.setOnUtteranceProgressListener(new UtteranceProgressListener() {
            @Override public void onStart(String id) {}
            @Override public void onDone(String id) { emit("spoken", null, null); }
            @Override public void onError(String id) { emit("spoken", null, null); }
        });
        emit("started", null, null);
    }

    private Notification notification() {
        PendingIntent open = PendingIntent.getActivity(this, 0, new Intent(this, MainActivity.class), PendingIntent.FLAG_IMMUTABLE);
        PendingIntent end = PendingIntent.getService(this, 2, new Intent(this, VoiceService.class).setAction(END), PendingIntent.FLAG_IMMUTABLE);
        PendingIntent mute = PendingIntent.getService(this, 3, new Intent(this, VoiceService.class).setAction(MUTE), PendingIntent.FLAG_IMMUTABLE);
        Notification.Builder b = new Notification.Builder(this, CHANNEL)
                .setSmallIcon(R.drawable.ic_notify)
                .setContentTitle("Voice call with Raygent")
                .setContentText(muted ? "Muted. The microphone is off." : "The microphone is on while Raygent listens.")
                .setContentIntent(open)
                .setOngoing(true)
                .setCategory(Notification.CATEGORY_CALL)
                .addAction(new Notification.Action.Builder(null, muted ? "Unmute" : "Mute", mute).build());
        if (Build.VERSION.SDK_INT >= 31) {
            Person raygent = new Person.Builder().setName("Raygent").setImportant(true).build();
            b.setStyle(Notification.CallStyle.forOngoingCall(raygent, end));
        } else {
            b.addAction(new Notification.Action.Builder(null, "End", end).build());
        }
        return b.build();
    }

    @Override
    public int onStartCommand(Intent intent, int flags, int startId) {
        String a = intent == null ? null : intent.getAction();
        if (END.equals(a)) { stopSelf(); return START_NOT_STICKY; }
        if (MUTE.equals(a)) setMuted(!muted);
        return START_NOT_STICKY; // a call never restarts by itself
    }

    void setMuted(boolean m) {
        muted = m;
        if (m) stopListening();
        getSystemService(NotificationManager.class).notify(ID, notification());
        emit("muted", "value", m ? "true" : "false");
    }

    /** Listens for one utterance; the words arrive as a "final" event. */
    void listen() {
        if (muted || listening) return;
        if (tts != null) tts.stop();
        if (rec == null) {
            if (Build.VERSION.SDK_INT >= 31 && SpeechRecognizer.isOnDeviceRecognitionAvailable(this)) {
                rec = SpeechRecognizer.createOnDeviceSpeechRecognizer(this);
                emit("engine", "value", "on-device");
            } else {
                rec = SpeechRecognizer.createSpeechRecognizer(this);
                emit("engine", "value", "system");
            }
            rec.setRecognitionListener(new Heard());
        }
        Intent i = new Intent(RecognizerIntent.ACTION_RECOGNIZE_SPEECH)
                .putExtra(RecognizerIntent.EXTRA_LANGUAGE_MODEL, RecognizerIntent.LANGUAGE_MODEL_FREE_FORM)
                .putExtra(RecognizerIntent.EXTRA_PARTIAL_RESULTS, true)
                .putExtra(RecognizerIntent.EXTRA_PREFER_OFFLINE, true)
                .putExtra(RecognizerIntent.EXTRA_CALLING_PACKAGE, getPackageName());
        listening = true;
        rec.startListening(i);
        emit("listening", null, null);
    }

    void stopListening() {
        if (rec != null && listening) rec.cancel();
        listening = false;
    }

    void speak(String text) {
        if (tts == null) return;
        if (!ttsReady) { pendingSpeech = text; return; }
        stopListening();
        Bundle p = new Bundle();
        tts.speak(text, TextToSpeech.QUEUE_FLUSH, p, "reply");
    }

    void quiet() { if (tts != null) tts.stop(); }

    private final class Heard implements RecognitionListener {
        @Override public void onReadyForSpeech(Bundle b) {}
        @Override public void onBeginningOfSpeech() {}
        @Override public void onRmsChanged(float db) {}
        @Override public void onBufferReceived(byte[] b) {}
        @Override public void onEndOfSpeech() {}
        @Override public void onEvent(int t, Bundle b) {}

        @Override
        public void onPartialResults(Bundle b) {
            String t = first(b);
            if (t != null) emit("partial", "text", t);
        }

        @Override
        public void onResults(Bundle b) {
            listening = false;
            String t = first(b);
            emit("final", "text", t == null ? "" : t);
        }

        @Override
        public void onError(int err) {
            listening = false;
            // Silence or nothing understood: the page simply listens again.
            boolean quiet = err == SpeechRecognizer.ERROR_NO_MATCH || err == SpeechRecognizer.ERROR_SPEECH_TIMEOUT;
            emit(quiet ? "silence" : "error", "text", quiet ? "" : "Speech recognition failed (" + err + ").");
        }

        private String first(Bundle b) {
            ArrayList<String> r = b == null ? null : b.getStringArrayList(SpeechRecognizer.RESULTS_RECOGNITION);
            return r == null || r.isEmpty() ? null : r.get(0);
        }
    }

    @Override
    public void onDestroy() {
        if (current == this) current = null;
        if (rec != null) { rec.cancel(); rec.destroy(); rec = null; }
        if (tts != null) { tts.stop(); tts.shutdown(); tts = null; }
        listening = false;
        emit("ended", null, null);
        super.onDestroy();
    }

    @Override
    public IBinder onBind(Intent intent) { return null; }

    @Override
    public void onTaskRemoved(Intent root) {
        stopSelf(); // swiping the app away ends the call and frees the microphone
        super.onTaskRemoved(root);
    }
}
