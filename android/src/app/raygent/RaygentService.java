package app.raygent;

import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.app.Service;
import android.content.Context;
import android.content.Intent;
import android.content.pm.ServiceInfo;
import android.os.Build;
import android.os.Handler;
import android.os.IBinder;
import android.os.Looper;

/**
 * Keeps the agent running while the app is in the background, so a task you started keeps
 * working. A quiet notification says so; its Stop action ends the agent.
 */
public class RaygentService extends Service implements Backend.Listener {
    private static final String CHANNEL = "running";
    private static final int ID = 1;
    private static final String STOP = "app.raygent.STOP";
    private final Handler handler = new Handler(Looper.getMainLooper());
    private long backoff = 3000;
    private final Runnable retry = new Runnable() { public void run() { Backend.start(RaygentService.this); } };

    static void start(Context c) { c.startForegroundService(new Intent(c, RaygentService.class)); }

    @Override
    public void onCreate() {
        super.onCreate();
        NotificationManager nm = getSystemService(NotificationManager.class);
        NotificationChannel ch = new NotificationChannel(CHANNEL, "Agent running", NotificationManager.IMPORTANCE_MIN);
        ch.setShowBadge(false);
        nm.createNotificationChannel(ch);
        PendingIntent open = PendingIntent.getActivity(this, 0, new Intent(this, MainActivity.class), PendingIntent.FLAG_IMMUTABLE);
        PendingIntent stop = PendingIntent.getService(this, 1, new Intent(this, RaygentService.class).setAction(STOP), PendingIntent.FLAG_IMMUTABLE);
        Notification n = new Notification.Builder(this, CHANNEL)
                .setSmallIcon(R.drawable.ic_notify)
                .setContentTitle("Raygent is running")
                .setContentText("Tasks keep working in the background.")
                .setContentIntent(open)
                .addAction(new Notification.Action.Builder(null, "Stop", stop).build())
                .setOngoing(true)
                .build();
        if (Build.VERSION.SDK_INT >= 34) startForeground(ID, n, ServiceInfo.FOREGROUND_SERVICE_TYPE_SPECIAL_USE);
        else startForeground(ID, n);
        Backend.addListener(this);
    }

    @Override
    public int onStartCommand(Intent intent, int flags, int startId) {
        if (intent != null && STOP.equals(intent.getAction())) {
            stopSelf();
            return START_NOT_STICKY;
        }
        Backend.start(this);
        return START_STICKY;
    }

    @Override
    public void ready(String url, String secret) { backoff = 3000; }

    @Override
    public void stopped(int code) {
        if (code == Backend.EXIT_UNAUTHORIZED) {
            // Sol no longer accepts the token (removed in Sol): carry on without Sol.
            Backend.prefs(this).edit().remove("api").remove("token").apply();
            backoff = 1000;
        }
        handler.removeCallbacks(retry);
        handler.postDelayed(retry, backoff);
        backoff = Math.min(backoff * 2, 60_000);
    }

    @Override
    public void onDestroy() {
        handler.removeCallbacks(retry);
        Backend.removeListener(this);
        Backend.stop();
        super.onDestroy();
    }

    @Override
    public IBinder onBind(Intent intent) { return null; }
}
