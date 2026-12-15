package app.raygent;

import android.app.Activity;
import android.content.ActivityNotFoundException;
import android.content.Intent;
import android.webkit.JavascriptInterface;
import android.content.pm.PackageManager;
import android.graphics.Typeface;
import android.net.Uri;
import android.os.Build;
import android.os.Bundle;
import android.util.TypedValue;
import android.view.Gravity;
import android.view.ViewGroup;
import android.webkit.CookieManager;
import android.webkit.RenderProcessGoneDetail;
import android.webkit.ValueCallback;
import android.webkit.WebChromeClient;
import android.webkit.WebResourceRequest;
import android.webkit.WebSettings;
import android.webkit.WebView;
import android.webkit.WebViewClient;
import android.widget.LinearLayout;
import android.widget.TextView;

/**
 * Raygent for Android: a short native "starting" screen, then the Raygent UI in a WebView,
 * served by the agent on loopback. The phone runs no agent: the UI server lives while the app does.
 */
public class MainActivity extends Activity implements Backend.Listener, VoiceService.Listener {
    private static final int CONNECT = 1;
    private static final int MIC = 2;
    /** Sol's package: only Sol may answer CONNECT. */
    static final String SOL_PACKAGE = "app.sol";

    private WebView web;
    private String pendingChat;

    private void readChat(Intent intent) {
        String id = intent.getStringExtra("chat");
        if (id != null && id.matches("[A-Za-z0-9_.-]{1,128}")) pendingChat = id;
    }

    @Override protected void onNewIntent(Intent intent) {
        super.onNewIntent(intent);
        readChat(intent);
        showChat();
    }

    private void showChat() {
        if (web == null || pendingChat == null) return;
        String id = pendingChat;
        web.evaluateJavascript("typeof raygentChat === 'function' && (raygentChat(" +
                org.json.JSONObject.quote(id) + "), true)", result -> {
            if ("true".equals(result) && id.equals(pendingChat)) pendingChat = null;
        });
    }
    private String origin;
    private final android.os.Handler handler = new android.os.Handler(android.os.Looper.getMainLooper());
    private long backoff = 3000;
    private final Runnable retry = new Runnable() { public void run() { Backend.start(MainActivity.this); } };

    @Override
    protected void onCreate(Bundle saved) {
        super.onCreate(saved);
        readChat(getIntent());
        Backend.addListener(this);
        VoiceService.addListener(this);
        starting("Starting Raygent…");
        if (Build.VERSION.SDK_INT >= 33 && checkSelfPermission("android.permission.POST_NOTIFICATIONS") != PackageManager.PERMISSION_GRANTED) {
            requestPermissions(new String[]{"android.permission.POST_NOTIFICATIONS"}, 1);
        }
        Backend.start(this); // the UI server for this app; no agent runs on the phone, so nothing needs a background service
    }

    /** The native screen shown until the UI is served: the beam mark and one line. */
    private void starting(String msg) {
        LinearLayout box = new LinearLayout(this);
        box.setOrientation(LinearLayout.VERTICAL);
        box.setGravity(Gravity.CENTER);
        box.setBackgroundColor(getColor(R.color.surface));
        TextView mark = new TextView(this);
        mark.setText("Raygent");
        mark.setTextColor(getColor(R.color.ink));
        mark.setTypeface(Typeface.create("sans-serif-medium", Typeface.NORMAL));
        mark.setTextSize(TypedValue.COMPLEX_UNIT_SP, 26);
        mark.setGravity(Gravity.CENTER);
        TextView line = new TextView(this);
        line.setText(msg);
        line.setTextColor(getColor(R.color.ink2));
        line.setTextSize(TypedValue.COMPLEX_UNIT_SP, 15);
        line.setPadding(dp(32), dp(10), dp(32), 0);
        line.setGravity(Gravity.CENTER);
        box.addView(mark, new LinearLayout.LayoutParams(LinearLayout.LayoutParams.MATCH_PARENT, LinearLayout.LayoutParams.WRAP_CONTENT));
        box.addView(line);
        setContentView(box);
    }

    private int dp(int v) { return Math.round(v * getResources().getDisplayMetrics().density); }

    @Override
    public void ready(String url, String secret) {
        backoff = 3000;
        if (isFinishing() || isDestroyed()) return;
        origin = url;
        CookieManager cm = CookieManager.getInstance();
        cm.setCookie(url, "raygent_ui=" + secret + "; Path=/; HttpOnly; SameSite=Strict");
        cm.flush();
        if (web == null) web = makeWebView();
        if (web.getParent() == null) setContentView(web);
        web.loadUrl(url + "/");
    }

    @Override
    public void stopped(int code) {
        if (isFinishing() || isDestroyed()) return;
        dropWebView();
        if (code == Backend.EXIT_UNAUTHORIZED) {
            // Sol no longer accepts the token (removed in Sol): show the connect screen again.
            Backend.prefs(this).edit().remove("api").remove("token").apply();
            backoff = 1000;
        }
        starting(code == -1 ? "Raygent could not start on this phone." : "The UI server stopped. Restarting…");
        handler.removeCallbacks(retry);
        handler.postDelayed(retry, backoff);
        backoff = Math.min(backoff * 2, 60_000);
    }

    private WebView makeWebView() {
        WebView w = new WebView(this);
        WebSettings s = w.getSettings();
        s.setJavaScriptEnabled(true);
        s.setDomStorageEnabled(true);
        s.setAllowFileAccess(false);
        s.setAllowContentAccess(false);
        s.setGeolocationEnabled(false);
        s.setSupportMultipleWindows(false);
        w.setBackgroundColor(getColor(R.color.surface));
        w.setWebChromeClient(new WebChromeClient());
        w.addJavascriptInterface(new AndroidBridge(), "RaygentAndroid");
        w.setWebViewClient(new WebViewClient() {
            @Override
            public void onPageFinished(WebView v, String url) { showChat(); }

            @Override
            public boolean shouldOverrideUrlLoading(WebView v, WebResourceRequest r) {
                Uri u = r.getUrl();
                return origin == null || !(u.getScheme() + "://" + u.getAuthority()).equals(origin);
            }

            @Override
            public boolean onRenderProcessGone(WebView v, RenderProcessGoneDetail d) {
                dropWebView();
                starting("Reloading…");
                Backend.addListener(MainActivity.this);
                return true;
            }
        });
        return w;
    }

    /** What the page may ask of Android: connecting to Sol, and whether it is. */
    final class AndroidBridge {
        @JavascriptInterface public void openInBrowser(String html) {
            runOnUiThread(() -> new android.app.AlertDialog.Builder(MainActivity.this)
                    .setTitle("Open outside Raygent?")
                    .setMessage("The chosen app will receive this HTML and may run its scripts with network access.")
                    .setNegativeButton("Cancel", null)
                    .setPositiveButton("Open", (dialog, which) -> {
                        Uri preview;
                        try { preview = PreviewProvider.publish(MainActivity.this, html); }
                        catch (java.io.IOException e) {
                            android.widget.Toast.makeText(MainActivity.this, "Could not prepare preview", 0).show();
                            return;
                        }
                        Intent view = new Intent(Intent.ACTION_VIEW)
                                .setDataAndType(preview, "text/html")
                                .addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION);
                        view.setClipData(android.content.ClipData.newRawUri("preview.html", preview));
                        try { startActivity(Intent.createChooser(view, "Open HTML")); }
                        catch (ActivityNotFoundException e) { android.widget.Toast.makeText(MainActivity.this, "No HTML viewer installed", 0).show(); }
                    }).show());
        }

        @JavascriptInterface public void openFile(String route) {
            if (!route.startsWith("#/") || route.length() > 4096) return;
            runOnUiThread(() -> {
                Intent i = new Intent().setClassName(SOL_PACKAGE, "app.sol.MainActivity")
                        .putExtra("url", "http://files.localhost:7777/" + route);
                try { startActivity(i); }
                catch (ActivityNotFoundException e) { android.widget.Toast.makeText(MainActivity.this, "Sol unavailable", 0).show(); }
            });
        }

        @JavascriptInterface public void openLink(String url) {
            Uri u = Uri.parse(url);
            if (!"https".equals(u.getScheme()) || u.getHost() == null || u.getUserInfo() != null) return;
            runOnUiThread(() -> {
                try { startActivity(new Intent(Intent.ACTION_VIEW, u).addCategory(Intent.CATEGORY_BROWSABLE)); }
                catch (ActivityNotFoundException e) { android.widget.Toast.makeText(MainActivity.this, "No browser installed", 0).show(); }
            });
        }

        @JavascriptInterface
        public boolean solConnected() { return Backend.connected(MainActivity.this); }
        @JavascriptInterface
        public boolean solNeedsReconnect() { return Backend.needsReconnect(MainActivity.this); }

        @JavascriptInterface
        public void connectSol() { runOnUiThread(new Runnable() { public void run() { connect(); } }); }

        /** Whether this phone has a speech recognizer for voice calls. */
        @JavascriptInterface
        public boolean voiceAvailable() { return VoiceService.available(MainActivity.this); }

        /** Starts a voice call, asking for the microphone first if needed. Only the page's call button calls this. */
        @JavascriptInterface
        public void voiceStart() { runOnUiThread(new Runnable() { public void run() { startCall(); } }); }

        @JavascriptInterface
        public void voiceEnd() { VoiceService.stop(MainActivity.this); }

        @JavascriptInterface
        public void voiceListen() { VoiceService.withCall(new VoiceService.Call() { public void run(VoiceService s) { s.listen(); } }); }

        @JavascriptInterface
        public void voiceMute(final boolean m) { VoiceService.withCall(new VoiceService.Call() { public void run(VoiceService s) { s.setMuted(m); } }); }

        @JavascriptInterface
        public void voiceSpeak(final String text) { VoiceService.withCall(new VoiceService.Call() { public void run(VoiceService s) { s.speak(text); } }); }

        @JavascriptInterface
        public void voiceQuiet() { VoiceService.withCall(new VoiceService.Call() { public void run(VoiceService s) { s.quiet(); } }); }

        @JavascriptInterface
        public void disconnectSol() {
            runOnUiThread(new Runnable() {
                public void run() {
                    VoiceService.stop(MainActivity.this); // a call never outlives the connection it talks through
                    Backend.prefs(MainActivity.this).edit().remove("api").remove("token").apply();
                    restartBackend();
                }
            });
        }
    }

    private void startCall() {
        if (checkSelfPermission(VoiceService.RECORD_AUDIO) != PackageManager.PERMISSION_GRANTED) {
            requestPermissions(new String[]{VoiceService.RECORD_AUDIO}, MIC);
            return;
        }
        VoiceService.start(this);
    }

    @Override
    public void onRequestPermissionsResult(int req, String[] perms, int[] res) {
        super.onRequestPermissionsResult(req, perms, res);
        if (req != MIC) return;
        if (res.length > 0 && res[0] == PackageManager.PERMISSION_GRANTED) VoiceService.start(this);
        else VoiceService.fail(VoiceFailure.permissionDenied(!shouldShowRequestPermissionRationale(VoiceService.RECORD_AUDIO)));
    }

    /** Forwards a call event to the page. The JSON comes from VoiceService, never from the page. */
    @Override
    public void voiceEvent(final String json) {
        runOnUiThread(new Runnable() {
            public void run() {
                if (web != null) web.evaluateJavascript("globalThis.raygentVoice && raygentVoice(" + org.json.JSONObject.quote(json) + ")", null);
            }
        });
    }

    /**
     * Pinned to Sol's package: any app can declare the action, and one that answered would hand
     * us a token and a loopback "api" of its own.
     */
    private void connect() {
        Intent i = new Intent("app.sol.action.CONNECT")
                .setPackage(SOL_PACKAGE)
                .putExtra("app_id", "raygent")
                .putExtra("name", "Raygent")
                .putExtra("description", "Your agent: uses your Sol apps, reads its memory and skills from SolDrive, and tells you when a task needs you.")
                .putExtra("scopes", Backend.SCOPES);
        try {
            startActivityForResult(i, CONNECT);
        } catch (ActivityNotFoundException e) {
            web.evaluateJavascript("globalThis.raygentSolResult && raygentSolResult('Sol is not installed on this phone.')", null);
        }
    }

    @Override
    protected void onActivityResult(int req, int res, Intent data) {
        super.onActivityResult(req, res, data);
        if (req != CONNECT) return;
        String token = data == null ? null : data.getStringExtra("token");
        String api = data == null ? null : data.getStringExtra("api");
        String id = data == null ? null : data.getStringExtra("app_id");
        if (res == RESULT_OK && token != null && api != null && api.startsWith("http://127.0.0.1:") && (id == null || id.equals("raygent"))) {
            Backend.prefs(this).edit().putString("api", api).putString("token", token)
                    .putString("scopes", String.join(",", Backend.SCOPES)).apply();
            restartBackend();
            return;
        }
        String err = data == null ? "canceled" : String.valueOf(data.getStringExtra("error"));
        String msg;
        switch (err) {
            case "denied": msg = "You did not allow Raygent in Sol."; break;
            case "not_set_up": msg = "Sol is not set up yet. Open Sol, set it up, then connect."; break;
            case "canceled": msg = "Connecting was canceled."; break;
            default: msg = "Sol could not connect Raygent (" + err + ").";
        }
        if (web != null) web.evaluateJavascript("globalThis.raygentSolResult && raygentSolResult(" + org.json.JSONObject.quote(msg) + ")", null);
    }

    /** Restarts the agent (on Sol or off it), showing the starting screen meanwhile. */
    private void restartBackend() {
        dropWebView();
        starting("Restarting Raygent…");
        Backend.stop();
        Backend.start(this);
    }

    private void dropWebView() {
        if (web == null) return;
        ViewGroup parent = (ViewGroup) web.getParent();
        if (parent != null) parent.removeView(web);
        web.destroy();
        web = null;
    }

    @Override
    public void onBackPressed() {
        if (web == null || web.getParent() == null) {
            super.onBackPressed();
            return;
        }
        web.evaluateJavascript("globalThis.raygentBack ? globalThis.raygentBack() : false", new ValueCallback<String>() {
            public void onReceiveValue(String v) {
                if (!"true".equals(v)) moveTaskToBack(true); // tasks run on the chosen computer, not here
            }
        });
    }

    @Override
    protected void onDestroy() {
        handler.removeCallbacks(retry);
        Backend.removeListener(this);
        VoiceService.removeListener(this);
        dropWebView();
        if (isFinishing()) Backend.stop(); // leaving the app stops its UI server; nothing runs in the background
        super.onDestroy();
    }
}
