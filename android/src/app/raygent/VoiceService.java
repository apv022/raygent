package app.raygent;

import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.app.Service;
import android.content.Intent;
import android.os.Build;
import android.os.IBinder;

// Only an explicitly started, visible call can transfer audio here.
public final class VoiceService extends Service {
    private static final String CHANNEL = "voice_calls";
    private static final int ID = 638;
    private static final String END = "app.raygent.END_CALL";
    interface Listener {
        void ready();
        void tick(String args, android.webkit.ValueCallback<String> callback);
        void stopped(boolean hangUp);
    }
    private static Listener owner;
    private static int generation;
    private Listener active;
    private CallPump pump;
    private android.os.PowerManager.WakeLock wake;

    private void releaseAudio() {
        if (pump != null) pump.close();
        pump = null;
        if (wake != null && wake.isHeld()) wake.release();
        wake = null;
    }

    static boolean canShowStop(android.content.Context context) {
        NotificationManager manager = context.getSystemService(NotificationManager.class);
        if (manager == null || !manager.areNotificationsEnabled()) return false;
        NotificationChannel channel = manager.getNotificationChannel(CHANNEL);
        return channel != null && channel.getImportance() != NotificationManager.IMPORTANCE_NONE;
    }

    static void begin(MainActivity activity, Listener listener) {
        if (owner != null) {
            listener.stopped(false);
            return;
        }
        NotificationManager nm = activity.getSystemService(NotificationManager.class);
        nm.createNotificationChannel(new NotificationChannel(CHANNEL, "Voice calls",
                NotificationManager.IMPORTANCE_LOW));
        if (!canShowStop(activity)) {
            listener.stopped(false);
            return;
        }
        owner = listener;
        try {
            activity.startForegroundService(new Intent(activity, VoiceService.class)
                    .putExtra("generation", ++generation));
        } catch (RuntimeException denied) {
            owner = null;
            listener.stopped(false);
        }
    }

    static void finish(MainActivity activity, Listener listener) {
        if (listener == null || listener != owner) return;
        owner = null;
        activity.stopService(new Intent(activity, VoiceService.class));
    }

    @Override public IBinder onBind(Intent intent) { return null; }

    @Override public int onStartCommand(Intent intent, int flags, int startId) {
        // Never promote a restarted/orphaned request or restart audio for a duplicate START.
        int incoming = intent == null ? -1 : intent.getIntExtra("generation", -1);
        boolean endCall = intent != null && END.equals(intent.getAction());
        switch (VoiceStart.decide(owner != null, generation, incoming, endCall, active == owner)) {
            case STOP_ORPHAN:
                stopSelf(startId);
                return START_NOT_STICKY;
            case IGNORE:
                return START_NOT_STICKY;
            case END:
                stopCall(true);
                return START_NOT_STICKY;
            case START:
                break;
        }
        int options = PendingIntent.FLAG_IMMUTABLE | PendingIntent.FLAG_UPDATE_CURRENT;
        PendingIntent open = PendingIntent.getActivity(this, 0, new Intent(this, MainActivity.class), options);
        PendingIntent end = PendingIntent.getService(this, generation,
                new Intent(this, VoiceService.class).setAction(END).putExtra("generation", generation), options);
        Notification.Builder notification = new Notification.Builder(this, CHANNEL)
                .setSmallIcon(R.drawable.ic_notify).setContentTitle("Raygent voice call")
                .setContentText("Tap to return to the call").setContentIntent(open)
                .setOngoing(true).setOnlyAlertOnce(true).setCategory(Notification.CATEGORY_CALL)
                .setDeleteIntent(end).addAction(new Notification.Action.Builder(
                        android.graphics.drawable.Icon.createWithResource(this, R.drawable.ic_notify),
                        "End call", end).build());
        if (Build.VERSION.SDK_INT >= 31)
            notification.setForegroundServiceBehavior(Notification.FOREGROUND_SERVICE_IMMEDIATE);
        try {
            startForeground(ID, notification.build());
        } catch (RuntimeException denied) {
            stopCall(false);
            return START_NOT_STICKY;
        }
        releaseAudio();
        active = owner;
        try {
            wake = getSystemService(android.os.PowerManager.class).newWakeLock(
                    android.os.PowerManager.PARTIAL_WAKE_LOCK, "raygent:call");
            wake.acquire();
            Listener session = active;
            pump = new CallPump(session, () -> {
                if (session == active && session == owner) stopCall(true);
            });
            pump.start();
        } catch (RuntimeException failed) {
            stopCall(true);
        }
        return START_NOT_STICKY;
    }

    private void stopCall(boolean hangUp) {
        releaseAudio();
        Listener listener = owner;
        owner = null;
        active = null;
        stopForeground(STOP_FOREGROUND_REMOVE);
        stopSelf();
        if (listener != null) listener.stopped(hangUp);
    }

    @Override public void onDestroy() {
        releaseAudio();
        if (active != null && active == owner) {
            owner = null;
            active.stopped(true);
        }
        active = null;
        super.onDestroy();
    }
}
