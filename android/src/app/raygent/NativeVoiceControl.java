package app.raygent;

import java.io.BufferedReader;
import java.io.IOException;
import java.io.InputStreamReader;
import java.net.HttpURLConnection;
import java.net.Proxy;
import java.net.URL;
import java.nio.charset.StandardCharsets;
import org.json.JSONObject;

/** Short, foreground-confirmed probe only. Never records, sends PCM, or calls a model. */
final class NativeVoiceControl {
    private final String origin;
    private final String cookie;
    private final String secret;

    NativeVoiceControl(String origin, String cookie, String secret) {
        this.origin = origin;
        this.cookie = cookie;
        this.secret = secret;
    }

    PhoneLink phoneLink() { return new PhoneLink(origin, cookie, secret); }

    boolean check(String runner) {
        if (!origin.matches("http://127\\.0\\.0\\.1:[0-9]{1,5}")) return false;
        HttpURLConnection open = null;
        try {
            JSONObject ticket = response(post("ticket", new JSONObject()));
            open = post("hold", new JSONObject().put("Ticket", ticket.getString("ticket")).put("Runner", runner));
            JSONObject call = firstLine(open);
            String id = call.getString("id");
            if (!id.matches("[a-f0-9]{32}")) return false;
            HttpURLConnection stop = post("stop", new JSONObject().put("ID", id));
            try {
                return stop.getResponseCode() == 204 && runner.equals(call.getString("runner"));
            } finally {
                stop.disconnect();
            }
        } catch (IOException | org.json.JSONException e) {
            return false;
        } finally {
            if (open != null) open.disconnect();
        }
    }

    private HttpURLConnection post(String route, JSONObject body) throws IOException {
        HttpURLConnection conn = (HttpURLConnection) new URL(origin + "/api/android/voice-control/" + route)
                .openConnection(Proxy.NO_PROXY);
        conn.setInstanceFollowRedirects(false);
        conn.setConnectTimeout(2000);
        conn.setReadTimeout(2500);
        conn.setRequestMethod("POST");
        conn.setRequestProperty("Origin", origin);
        conn.setRequestProperty("Cookie", "raygent_ui=" + cookie);
        conn.setRequestProperty("X-Raygent-Native-Voice", secret);
        conn.setRequestProperty("Content-Type", "application/json");
        conn.setDoOutput(true);
        byte[] payload = body.toString().getBytes(StandardCharsets.UTF_8);
        conn.setFixedLengthStreamingMode(payload.length);
        try (java.io.OutputStream out = conn.getOutputStream()) {
            out.write(payload);
        } catch (IOException e) {
            conn.disconnect();
            throw e;
        }
        return conn;
    }

    private static JSONObject response(HttpURLConnection conn) throws IOException, org.json.JSONException {
        try { return firstLine(conn); }
        finally { conn.disconnect(); }
    }

    // Bounded first line; the hold response intentionally remains open until stop.
    private static JSONObject firstLine(HttpURLConnection conn) throws IOException, org.json.JSONException {
        if (conn.getResponseCode() != 200) throw new IOException("voice control unavailable");
        BufferedReader in = new BufferedReader(new InputStreamReader(conn.getInputStream(), StandardCharsets.UTF_8));
        StringBuilder line = new StringBuilder();
        for (int i = 0; i < 2048; i++) {
            int c = in.read();
            if (c == '\n') return new JSONObject(line.toString());
            if (c < 0) break;
            line.append((char) c);
        }
        throw new IOException("invalid control response");
    }
}
