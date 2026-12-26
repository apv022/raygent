package app.raygent;

import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.HttpURLConnection;
import java.net.Proxy;
import java.net.URL;
import java.nio.charset.StandardCharsets;

// No Activity or renderer. Only the native process knows the control header.
// The service owns the held response; its loss ends capture, never redials.
final class PhoneLink {
    private final String origin, cookie, secret;
    private volatile String id;
    private volatile boolean closed;
    private volatile HttpURLConnection hold, upload;
    private int sequence;
    private volatile long heartbeat;

    boolean stalled() {
        long last = heartbeat;
        return last != 0 && System.nanoTime() - last > 5_000_000_000L;
    }

    PhoneLink(String origin, String cookie, String secret) {
        this.origin = origin;
        this.cookie = cookie;
        this.secret = secret;
    }

    private HttpURLConnection request(String op, byte[] data, int timeout) throws IOException {
        if (!origin.matches("http://127\\.0\\.0\\.1:[0-9]{1,5}")) throw new IOException();
        HttpURLConnection c = (HttpURLConnection) new URL(origin + "/api/android/voice-control/" + op)
                .openConnection(Proxy.NO_PROXY);
        c.setInstanceFollowRedirects(false);
        c.setConnectTimeout(2500);
        c.setReadTimeout(timeout);
        c.setRequestMethod("POST");
        c.setRequestProperty("Origin", origin);
        c.setRequestProperty("Cookie", "raygent_ui=" + cookie);
        c.setRequestProperty("X-Raygent-Native-Voice", secret);
        if (op.equals("turn")) {
            c.setRequestProperty("X-Raygent-Call", id);
            c.setRequestProperty("X-Raygent-Zone", java.util.TimeZone.getDefault().getID());
            c.setRequestProperty("X-Raygent-Turn", Integer.toString(++sequence));
            c.setRequestProperty("Content-Type", "audio/wav");
            upload = c;
        } else c.setRequestProperty("Content-Type", "application/json");
        c.setDoOutput(true);
        c.setFixedLengthStreamingMode(data.length);
        try {
            if (closed && !op.equals("stop")) throw new IOException();
            try (OutputStream out = c.getOutputStream()) { out.write(data); }
            return c;
        } catch (IOException e) { c.disconnect(); throw e; }
    }

    String open(String runner) throws IOException {
        if (!runner.matches("[a-zA-Z0-9_.:@/-]{1,256}")) throw new IOException();
        HttpURLConnection c = request("ticket", new byte[0], 3000);
        String ticket;
        try {
            if (c.getResponseCode() != 200) throw new IOException();
            ticket = c.getHeaderField("X-Raygent-Ticket");
            if (ticket == null || !ticket.matches("[0-9a-f]{48}")) throw new IOException();
        } finally { c.disconnect(); }
        String args = "{\"audio\":true,\"runner\":\"" + runner + "\",\"ticket\":\"" + ticket + "\"}";
        hold = request("hold", args.getBytes(StandardCharsets.UTF_8), 20000);
        if (hold.getResponseCode() != 200) throw new IOException();
        String key = hold.getHeaderField("X-Raygent-Call");
        if (key == null || !key.matches("[0-9a-f]{32}")) throw new IOException();
        heartbeat = System.nanoTime();
        id = key;
        if (closed) { hold.disconnect(); throw new IOException(); }
        return key;
    }

    void monitor() throws IOException {
        try (InputStream in = hold.getInputStream()) {
            while (!closed && in.read() == 1) heartbeat = System.nanoTime();
        }
    }

    byte[] turn(byte[] wav) throws IOException {
        HttpURLConnection c = request("turn", wav, 95000);
        try {
            if (c.getResponseCode() == 204) return new byte[0];
            if (c.getResponseCode() != 200) throw new IOException();
            ByteArrayOutputStream pcm = new ByteArrayOutputStream();
            try (InputStream in = c.getInputStream()) {
                byte[] buf = new byte[8192];
                for (int n; (n = in.read(buf)) != -1;) {
                    if (closed || pcm.size() + n > 120 * 32000) throw new IOException();
                    pcm.write(buf, 0, n);
                }
            }
            if (closed || pcm.size() % 2 != 0) throw new IOException();
            return pcm.toByteArray();
        } finally { c.disconnect(); upload = null; }
    }

    void close() {
        closed = true;
        String key = id;
        if (key != null) {
            try {
                HttpURLConnection c = request("stop", ("{\"id\":\"" + key + "\"}").getBytes(StandardCharsets.UTF_8), 2000);
                try { c.getResponseCode(); } finally { c.disconnect(); }
            } catch (IOException ignored) { /* closing the stream also cancels it */ }
        }
        HttpURLConnection active = upload;
        if (active != null) active.disconnect();
        if (hold != null) hold.disconnect();
    }
}
