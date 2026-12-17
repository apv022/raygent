package app.raygent;

import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.app.Service;
import android.content.Intent;
import android.os.Build;
import android.os.IBinder;

// The WebView still owns capture. Only a visible, already connected call
// can request this service. All callbacks and lifecycle events run on main.
public final class VoiceService extends Service {
    private static final String CHANNEL = "voice_calls";
    private static final int ID = 638;
    private static final String END = "app.raygent.END_CALL";
    interface Listener {
        void ready();
        void stopped(boolean hangUp);
    }
    private static Listener owner;
    private static int generation;
    private Listener active;

    static void begin(MainActivity activity, Listener listener) {
        NotificationManager nm = activity.getSystemService(NotificationManager.class);
        nm.createNotificationChannel(new NotificationChannel(CHANNEL, "Voice calls",
                NotificationManager.IMPORTANCE_LOW));
        if (!nm.areNotificationsEnabled() || nm.getNotificationChannel(CHANNEL).getImportance() == 0) {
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
        if (owner == null) {
            stopSelf(startId);
            return START_NOT_STICKY;
        }
        if (intent == null || intent.getIntExtra("generation", -1) != generation)
            return START_NOT_STICKY;
        if (END.equals(intent.getAction())) {
            stopCall(true);
            return START_NOT_STICKY;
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
        active = owner;
        owner.ready();
        return START_NOT_STICKY;
    }

    private void stopCall(boolean hangUp) {
        Listener listener = owner;
        owner = null;
        active = null;
        stopForeground(STOP_FOREGROUND_REMOVE);
        stopSelf();
        if (listener != null) listener.stopped(hangUp);
    }

    @Override public void onDestroy() {
        if (active != null && active == owner) {
            owner = null;
            active.stopped(true);
        }
        active = null;
        super.onDestroy();
    }
}
