package app.raygent;

import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.HttpURLConnection;
import java.net.Proxy;
import java.net.URL;
import java.nio.charset.StandardCharsets;
import java.util.regex.Matcher;
import java.util.regex.Pattern;

/**
 * The assistant panel's loopback link: reads which runner Settings chose, then delegates the call
 * itself to the voice lane's PhoneLink (ticket → hold → turn → stop). Plain Java (no org.json) so
 * the host JDK can test it against the real Go handler.
 *
 * Only an explicitly chosen runner is used. Automatic, local or unset selection returns null and
 * the panel says so; the server enforces the same rule on hold.
 */
final class AssistLink implements AssistTurn.Link {
    private final String origin, cookie;
    private final PhoneLink phone;
    private volatile String runner;

    AssistLink(String origin, String cookie, String controlSecret) {
        this.origin = origin;
        this.cookie = cookie;
        this.phone = new PhoneLink(origin, cookie, controlSecret);
    }

    private HttpURLConnection connect(String path, String method) throws IOException {
        if (!origin.matches("http://127\\.0\\.0\\.1:[0-9]{1,5}")) throw new IOException("not loopback");
        HttpURLConnection c = (HttpURLConnection) new URL(origin + path).openConnection(Proxy.NO_PROXY);
        c.setInstanceFollowRedirects(false);
        c.setConnectTimeout(2500);
        c.setReadTimeout(4000);
        c.setRequestMethod(method);
        c.setRequestProperty("Origin", origin);
        c.setRequestProperty("Cookie", "raygent_ui=" + cookie);
        return c;
    }

    private static String body(HttpURLConnection c) throws IOException {
        if (c.getResponseCode() != 200) throw new IOException("HTTP " + c.getResponseCode());
        ByteArrayOutputStream out = new ByteArrayOutputStream();
        try (InputStream in = c.getInputStream()) {
            byte[] buf = new byte[4096];
            for (int n; (n = in.read(buf)) != -1;) {
                if (out.size() + n > 256 * 1024) throw new IOException("too large");
                out.write(buf, 0, n);
            }
        }
        return out.toString("UTF-8");
    }

    @Override public String explicitRunner() throws IOException {
        HttpURLConnection c = connect("/_sol/v1/actions/call", "POST");
        try {
            byte[] req = "{\"action\":\"raygent.settings\",\"args\":{}}".getBytes(StandardCharsets.UTF_8);
            c.setDoOutput(true);
            c.setRequestProperty("Content-Type", "application/json");
            c.setFixedLengthStreamingMode(req.length);
            try (OutputStream o = c.getOutputStream()) { o.write(req); }
            return explicitRunner(body(c));
        } finally { c.disconnect(); }
    }

    /** host when chosen explicitly (not automatic, not local); else null. Package-private for tests. */
    static String explicitRunner(String settingsJson) {
        if (settingsJson == null) return null;
        if (bool(settingsJson, "host_auto") || bool(settingsJson, "local_runner")) return null;
        String host = string(settingsJson, "host");
        return host != null && host.matches("[a-zA-Z0-9_.:@/-]{1,256}") ? host : null;
    }

    static String chatFromStatus(String statusJson) {
        String chat = string(statusJson, "chat");
        return chat != null && chat.matches("[A-Za-z0-9_.-]{1,128}") ? chat : null;
    }

    private static boolean bool(String json, String key) {
        return Pattern.compile("\"" + Pattern.quote(key) + "\"\\s*:\\s*true").matcher(json).find();
    }

    /** First occurrence of a plain JSON string field; escapes other than \" and \\ fail closed. */
    private static String string(String json, String key) {
        Matcher m = Pattern.compile("\"" + Pattern.quote(key) + "\"\\s*:\\s*\"((?:[^\"\\\\]|\\\\.){0,512})\"").matcher(json);
        if (!m.find()) return null;
        String raw = m.group(1);
        if (raw.matches(".*\\\\[^\"\\\\].*")) return null;
        return raw.replace("\\\"", "\"").replace("\\\\", "\\");
    }

    @Override public void open(String runner) throws IOException {
        this.runner = runner;
        phone.assistant = true;
        phone.open(runner);
        // Current runners send speech on the held response, independently of
        // the turn acknowledgement. Never retry a submitted utterance.
        Thread listener = new Thread(() -> {
            try { phone.monitor(); }
            catch (IOException ignored) { /* loss of the hold ends the turn */ }
            finally { ended = true; }
        }, "assistant-reply");
        listener.setDaemon(true);
        listener.start();
    }

    private volatile boolean ended;

    @Override public byte[] turn(byte[] wav) throws IOException {
        if (ended || phone.stalled()) throw new IOException();
        if (!phone.turn(wav)) return new byte[0];
        return next();
    }

    @Override public byte[] next() throws IOException {
        long start = System.nanoTime();
        while (!ended && !phone.stalled() && System.nanoTime() - start < 95_000_000_000L) {
            byte[] pcm = phone.speech();
            if (pcm != null) return pcm;
            try { Thread.sleep(20); }
            catch (InterruptedException e) {
                Thread.currentThread().interrupt();
                throw new IOException(e);
            }
        }
        throw new IOException();
    }

    @Override public String chat() {
        HttpURLConnection c = null;
        try {
            c = connect("/api/android/voice-control/status", "GET");
            return chatFromStatus(body(c));
        } catch (IOException e) {
            return null;
        } finally {
            if (c != null) c.disconnect();
        }
    }

    @Override public void close() { ended = true; phone.close(); }
}
