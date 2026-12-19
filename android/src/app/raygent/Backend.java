package app.raygent;

import android.content.Context;
import android.net.ConnectivityManager;
import android.net.LinkProperties;
import android.net.Network;
import android.os.Handler;
import android.os.Looper;
import android.util.Log;

import java.io.BufferedReader;
import java.io.File;
import java.io.IOException;
import java.io.InputStreamReader;
import java.net.InetAddress;
import java.nio.charset.StandardCharsets;
import java.security.SecureRandom;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;

/**
 * The Raygent binary (lib/&lt;abi&gt;/libraygent.so, the same Go program as on desktop) in its
 * Android mode: started with RAYGENT_UI_SECRET and no Sol, it keeps its agent directory in
 * files/agent, serves the UI on a free loopback port (its "RAYGENT_LISTEN" line) and calls the
 * model provider itself. The secret reaches it through the environment, never argv; the child
 * unsets it at once. Stderr carries no secrets or session content and goes to logcat.
 */
final class Backend {
    interface Listener {
        /** The UI is served at url; the WebView must send the secret as the raygent_ui cookie. */
        void ready(String url, String secret, String controlSecret);
        /** The process could not start or stopped; code is its exit status (-1: did not run). */
        void stopped(int code);
    }

    private static Backend running;
    private static final List<Listener> listeners = new ArrayList<>();
    private static final Handler main = new Handler(Looper.getMainLooper());

    private final Process proc;
    private final String secret;
    private final String controlSecret;
    private volatile String url;
    private volatile int exit = Integer.MIN_VALUE;

    private Backend(Process proc, String secret, String controlSecret) {
        this.proc = proc;
        this.secret = secret;
        this.controlSecret = controlSecret;
    }

    static synchronized boolean alive() { return running != null && running.exit == Integer.MIN_VALUE; }

    /** Exit status of the binary when Sol refused the token. */
    static final int EXIT_UNAUTHORIZED = 3;

    static android.content.SharedPreferences prefs(Context c) {
        return c.getApplicationContext().getSharedPreferences("sol", Context.MODE_PRIVATE);
    }

    /**
     * The scopes Raygent asks Sol for. "dial" opens the agent on another of the person's devices
     * (History and tasks on a computer); a registration made without it is connected again.
     */
    static final String[] SCOPES = {"actions", "inbox", "people", "dial"};

    /** Whether the saved registration predates a scope in SCOPES (connect again to fix it). */
    static boolean needsReconnect(Context c) {
        if (!connected(c)) return false;
        java.util.List<String> got = java.util.Arrays.asList(prefs(c).getString("scopes", "").split(","));
        for (String s : SCOPES) if (!got.contains(s)) return true;
        return false;
    }

    /** Whether Raygent is connected to Sol on this phone. */
    static boolean connected(Context c) {
        return prefs(c).getString("api", null) != null && prefs(c).getString("token", null) != null;
    }

    /** Starts the binary unless it is already running. */
    static synchronized void start(Context c) {
        if (alive()) return;
        Context app = c.getApplicationContext();
        String secret = randomHex(32), controlSecret = randomHex(32);
        File bin = new File(app.getApplicationInfo().nativeLibraryDir, "libraygent.so");
        File agent = new File(app.getFilesDir(), "agent");
        File config = new File(app.getFilesDir(), "config");
        ProcessBuilder pb = new ProcessBuilder(bin.getPath());
        Map<String, String> env = pb.environment();
        env.clear();
        env.put("RAYGENT_UI_SECRET", secret);
        env.put("RAYGENT_AGENT_DIR", agent.getPath());
        env.put("RAYGENT_CONFIG_DIR", config.getPath());
        env.put("RAYGENT_NODE", "phone");
        env.put("RAYGENT_DNS", dnsServers(app));
        // Connected to Sol: the same binary runs as an external Sol app (Sol tools, notices,
        // the brain and the Raypass key from SolDrive). The token goes by environment only.
        String api = prefs(app).getString("api", null), token = prefs(app).getString("token", null);
        if (api != null && token != null) {
            env.put("SOL_API", api);
            env.put("RAYGENT_NATIVE_VOICE_SECRET", controlSecret);
            env.put("SOL_APP_TOKEN", token);
        }
        env.put("ANDROID_ROOT", "/system");
        env.put("HOME", app.getFilesDir().getPath());
        env.put("TMPDIR", app.getCacheDir().getPath());
        pb.directory(app.getFilesDir());
        try {
            running = new Backend(pb.start(), secret, api != null && token != null ? controlSecret : null);
        } catch (IOException e) {
            Log.e("raygent", "cannot start the backend: " + e.getMessage());
            running = null;
            main.post(new Runnable() { public void run() { notifyStopped(null, -1); } });
            return;
        }
        running.watch();
    }

    /** The current network's DNS servers, for the Go resolver (Android has no resolv.conf). */
    private static String dnsServers(Context c) {
        StringBuilder s = new StringBuilder();
        try {
            ConnectivityManager cm = c.getSystemService(ConnectivityManager.class);
            Network n = cm == null ? null : cm.getActiveNetwork();
            LinkProperties lp = n == null ? null : cm.getLinkProperties(n);
            if (lp != null) {
                for (InetAddress a : lp.getDnsServers()) {
                    if (s.length() > 0) s.append(',');
                    s.append(a.getHostAddress());
                }
            }
        } catch (RuntimeException e) {
            Log.w("raygent", "no DNS servers from the system: " + e.getMessage());
        }
        if (s.length() > 0) s.append(',');
        s.append("1.1.1.1,8.8.8.8"); // when the network's own servers are unreachable
        return s.toString();
    }

    static synchronized void stop() {
        if (running != null) {
            Backend b = running;
            running = null;
            b.proc.destroy();
        }
    }

    static synchronized void addListener(final Listener l) {
        if (!listeners.contains(l)) listeners.add(l);
        final Backend b = running;
        if (b != null && b.url != null) {
            main.post(new Runnable() { public void run() { if (has(l) && running == b) l.ready(b.url, b.secret, b.controlSecret); } });
        }
    }

    static synchronized void removeListener(Listener l) { listeners.remove(l); }

    /** True while any screen (MainActivity) besides the assistant panel uses the binary. */
    static synchronized boolean usedBesides(Listener l) {
        for (Listener x : listeners) if (x != l) return true;
        return false;
    }

    private static synchronized boolean has(Listener l) { return listeners.contains(l); }

    private static synchronized List<Listener> snapshot() { return new ArrayList<>(listeners); }

    private static synchronized boolean current(Backend b) { return running == b; }

    private static void notifyStopped(Backend b, int code) {
        if (b != null && !current(b)) return;
        synchronized (Backend.class) { if (b != null) running = null; }
        for (Listener l : snapshot()) l.stopped(code);
    }

    private void line(String line) {
        if (line.startsWith("RAYGENT_LISTEN 127.0.0.1:") && url == null) {
            url = "http://" + line.substring("RAYGENT_LISTEN ".length()).trim();
            main.post(new Runnable() {
                public void run() {
                    if (!current(Backend.this)) return;
                    for (Listener l : snapshot()) l.ready(url, secret, controlSecret);
                }
            });
        }
    }

    private void watch() {
        Thread out = new Thread(new Runnable() {
            public void run() {
                try (BufferedReader r = new BufferedReader(new InputStreamReader(proc.getInputStream(), StandardCharsets.UTF_8))) {
                    String l;
                    while ((l = r.readLine()) != null) line(l);
                } catch (IOException ignored) {
                    // the process ended
                }
                int code;
                try { code = proc.waitFor(); } catch (InterruptedException e) { code = -1; }
                exit = code;
                url = null;
                Log.i("raygent", "backend exited with status " + code);
                final int fc = code;
                main.post(new Runnable() { public void run() { notifyStopped(Backend.this, fc); } });
            }
        }, "raygent-out");
        out.setDaemon(true);
        out.start();
        Thread err = new Thread(new Runnable() {
            public void run() {
                try (BufferedReader r = new BufferedReader(new InputStreamReader(proc.getErrorStream(), StandardCharsets.UTF_8))) {
                    String l;
                    while ((l = r.readLine()) != null) Log.i("raygent", l);
                } catch (IOException ignored) {
                    // the process ended
                }
            }
        }, "raygent-err");
        err.setDaemon(true);
        err.start();
    }

    static String randomHex(int n) {
        byte[] b = new byte[n];
        new SecureRandom().nextBytes(b);
        StringBuilder s = new StringBuilder(n * 2);
        for (byte x : b) s.append(String.format("%02x", x & 0xff));
        return s.toString();
    }
}
