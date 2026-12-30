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
import android.view.View;
import android.view.Window;
import android.view.WindowInsets;
import android.view.WindowInsetsController;
import android.widget.FrameLayout;
import android.view.ViewGroup;
import android.webkit.CookieManager;
import android.webkit.PermissionRequest;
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
public class MainActivity extends Activity implements Backend.Listener {
    private static final int CONNECT = 1;
    private static final int MIC = 2;
    private static final int PHONE_MIC = 3;
    private static final String RECORD_AUDIO = "android.permission.RECORD_AUDIO";
    private PermissionRequest micRequest;
    private VoiceService.Listener voiceOwner;
    private boolean backgroundCall;
    private void stopBackgroundCall() {
        VoiceService.finish(this, voiceOwner);
        voiceOwner = null;
        backgroundCall = false;
    }
    /** Sol's package: only Sol may answer CONNECT. */
    static final String SOL_PACKAGE = "app.sol";

    private WebView web;
    private static final int PICTURE = 4;
    private android.webkit.ValueCallback<Uri[]> pictureCallback;
    private WebView pickerView;
    private String pendingChat;
    static final String ACTION_FOCUS_PROMPT = "app.raygent.action.FOCUS_PROMPT";
    /** From the assistant panel: open the assistant composer with a screen-text draft (AssistHandoff). */
    static final String ACTION_ASSIST_SCREEN = "app.raygent.action.ASSIST_SCREEN";
    static final String EXTRA_HANDOFF = "handoff";
    private long promptFocusRequest;
    /** {draft, note} taken once from AssistHandoff; never read from intent extras. */
    private String[] pendingDraft;

    private void readLaunch(Intent intent) {
        if (intent != null && ACTION_FOCUS_PROMPT.equals(intent.getAction())) {
            pendingChat = null;
            pendingDraft = null;
            promptFocusRequest++;
            return;
        }
        if (intent != null && ACTION_ASSIST_SCREEN.equals(intent.getAction())) {
            // Only the in-process key is read; any other extra (from another app) is ignored.
            pendingChat = null;
            pendingDraft = AssistHandoff.take(intent.getStringExtra(EXTRA_HANDOFF));
            promptFocusRequest++;
            return;
        }
        if (intent != null) readChat(intent);
    }

    // Open a separate composer on the authenticated app page only.
    private long focusedPromptRequest;
    private void focusPrompt() {
        WebView view = web;
        if (view == null || origin == null || promptFocusRequest == focusedPromptRequest) return;
        if (!trustedVoicePage(view)) return;
        long request = promptFocusRequest;
        String[] draft = pendingDraft;
        String args = draft == null ? "" : org.json.JSONObject.quote(draft[0]) + "," + org.json.JSONObject.quote(draft[1]);
        view.evaluateJavascript("typeof raygentFocusPrompt === 'function' && raygentFocusPrompt(" + args + ")", result -> {
            if ("true".equals(result) && view == web && request == promptFocusRequest) {
                focusedPromptRequest = request;
                if (pendingDraft == draft) pendingDraft = null;
            }
        });
    }

    private void readChat(Intent intent) {
        String id = intent.getStringExtra("chat");
        if (id != null && id.matches("[A-Za-z0-9_.-]{1,128}")) pendingChat = id;
    }

    @Override protected void onNewIntent(Intent intent) {
        super.onNewIntent(intent);
        readLaunch(intent);
        showChat();
        focusPrompt();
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
    private NativeVoiceControl voiceControl;
    private boolean checkingVoiceControl;
    private final android.os.Handler handler = new android.os.Handler(android.os.Looper.getMainLooper());
    private long backoff = 3000;
    private final Runnable retry = new Runnable() { public void run() { Backend.start(MainActivity.this); } };

    @Override
    protected void onCreate(Bundle saved) {
        super.onCreate(saved);
        readLaunch(getIntent());
        Backend.addListener(this);
        starting("Starting Raygent…");
        if (Build.VERSION.SDK_INT >= 33 && checkSelfPermission("android.permission.POST_NOTIFICATIONS") != PackageManager.PERMISSION_GRANTED) {
            requestPermissions(new String[]{"android.permission.POST_NOTIFICATIONS"}, 1);
        }
        Backend.start(this);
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
        installContent(box);
    }

    private int dp(int v) { return Math.round(v * getResources().getDisplayMetrics().density); }

    @Override
    public void ready(String url, String secret, String controlSecret) {
        backoff = 3000;
        if (isFinishing() || isDestroyed()) return;
        origin = url;
        voiceControl = controlSecret == null ? null : new NativeVoiceControl(url, secret, controlSecret);
        CookieManager cm = CookieManager.getInstance();
        cm.setCookie(url, "raygent_ui=" + secret + "; Path=/; HttpOnly; SameSite=Strict");
        cm.flush();
        if (web == null) web = makeWebView();
        if (web.getParent() == null) installContent(web);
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

    // Paint the same surface behind transparent bars. Keep controls inside
    // native bounds and consume insets so WebView cannot apply them twice.
    private FrameLayout surface;

    private void installContent(View child) {
        Window window = getWindow();
        surface = new FrameLayout(this);
        if (Build.VERSION.SDK_INT >= 29) {
            window.setNavigationBarContrastEnforced(false);
            window.setStatusBarContrastEnforced(false);
        }
        if (Build.VERSION.SDK_INT >= 30) {
            window.setDecorFitsSystemWindows(false);
            surface.setOnApplyWindowInsetsListener((v, insets) -> {
                android.graphics.Insets bars = insets.getInsets(
                        WindowInsets.Type.systemBars() | WindowInsets.Type.displayCutout());
                int keyboard = insets.getInsets(WindowInsets.Type.ime()).bottom;
                v.setPadding(bars.left, bars.top, bars.right, SystemBars.bottom(bars.bottom, keyboard));
                return WindowInsets.CONSUMED;
            });
        }
        surface.addView(child);
        setContentView(surface);
        paintBars(getColor(R.color.surface));
        surface.requestApplyInsets();
    }

    private void paintBars(int color) {
        surface.setBackgroundColor(color);
        Window window = getWindow();
        boolean modern = Build.VERSION.SDK_INT >= 30;
        window.setStatusBarColor(modern ? android.graphics.Color.TRANSPARENT : color);
        window.setNavigationBarColor(modern ? android.graphics.Color.TRANSPARENT : color);
        boolean darkIcons = SystemBars.darkIcons(color);
        if (modern) {
            WindowInsetsController controller = window.getInsetsController();
            int mask = WindowInsetsController.APPEARANCE_LIGHT_STATUS_BARS
                    | WindowInsetsController.APPEARANCE_LIGHT_NAVIGATION_BARS;
            if (controller != null) controller.setSystemBarsAppearance(darkIcons ? mask : 0, mask);
        } else {
            // API 26–29 keep the existing fitted viewport and adjustResize.
            View decor = window.getDecorView();
            int mask = View.SYSTEM_UI_FLAG_LIGHT_STATUS_BAR | View.SYSTEM_UI_FLAG_LIGHT_NAVIGATION_BAR;
            int old = decor.getSystemUiVisibility();
            decor.setSystemUiVisibility(darkIcons ? old | mask : old & ~mask);
        }
    }

    private void refreshBars(WebView page) {
        if (!trustedVoicePage(page)) return;
        // Read only the top document. Frames cannot supply a color or script.
        page.evaluateJavascript("(()=>{const c=getComputedStyle(document.body).backgroundColor.match(/[0-9]+/g);"
                + "return c&&c.length===3?(+c[0]<<16|+c[1]<<8|+c[2]):null})()", value -> {
            if (page != web || !trustedVoicePage(page) || value == null || !value.matches("[0-9]{1,8}")) return;
            paintBars(0xff000000 | Integer.parseInt(value));
        });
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
        w.setWebChromeClient(new WebChromeClient() {
            // One owner-selected document, with a temporary content grant only.
            @Override public boolean onShowFileChooser(WebView v, android.webkit.ValueCallback<Uri[]> callback,
                                                        WebChromeClient.FileChooserParams params) {
                if (!trustedVoicePage(v) || pictureCallback != null || params.isCaptureEnabled()) return false;
                pictureCallback = callback;
                pickerView = v;
                Intent pick = new Intent(Intent.ACTION_OPEN_DOCUMENT).addCategory(Intent.CATEGORY_OPENABLE)
                        .setType("image/*").putExtra(Intent.EXTRA_MIME_TYPES,
                                new String[]{"image/jpeg", "image/png", "image/webp"});
                try { startActivityForResult(pick, PICTURE); }
                catch (android.content.ActivityNotFoundException e) { finishPicture(null); }
                return true;
            }

            @Override public void onPermissionRequest(PermissionRequest request) {
                if (!validMicRequest(w, request)) { request.deny(); return; }
                if (checkSelfPermission(RECORD_AUDIO) == PackageManager.PERMISSION_GRANTED) {
                    request.grant(new String[] { PermissionRequest.RESOURCE_AUDIO_CAPTURE });
                } else if (micRequest != null) {
                    request.deny();
                } else {
                    micRequest = request;
                    requestPermissions(new String[] { RECORD_AUDIO }, MIC);
                }
            }

            @Override public void onPermissionRequestCanceled(PermissionRequest request) {
                if (request == micRequest) micRequest = null;
            }
        });
        w.addJavascriptInterface(new AndroidBridge(), "RaygentAndroid");
        w.setWebViewClient(new WebViewClient() {
            @Override
            public void onPageStarted(WebView v, String url, android.graphics.Bitmap icon) { stopBackgroundCall(); }
            @Override
            public void onPageFinished(WebView v, String url) { refreshBars(v); showChat(); focusPrompt(); }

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

    // Same-document chat navigation changes the fragment only.
    private boolean trustedVoicePage(WebView current) {
        if (current == null || current != web || isDestroyed() || isFinishing() || origin == null
                || current.getUrl() == null
                || !(origin + "/").equals(current.getUrl().split("#", 2)[0])) return false;
        String cookies = CookieManager.getInstance().getCookie(origin);
        if (cookies == null) return false;
        for (String c : cookies.split(";"))
            if (c.trim().startsWith("raygent_ui=")) return true;
        return false;
    }

    private void confirmPhoneCall(WebView current, String runner) {
        NativeVoiceControl control = voiceControl;
        if (control == null || !trustedVoicePage(current) || !current.hasWindowFocus()
                || voiceOwner != null || VoiceService.phone() != null) return;
        new android.app.AlertDialog.Builder(this)
            .setTitle("Start a hands-free call?")
            .setMessage("A new chat on " + runner + " will receive your speech. Allow microphone use after Home or lock for up to 30 minutes. Speak in short turns and wait for each reply. Use End call in the notification to stop. Tasks already sent can continue.")
            .setNegativeButton("Cancel", null)
            .setPositiveButton("Start call", (dialog, which) -> {
                if (!trustedVoicePage(current) || control != voiceControl || !current.isShown()
                        || !resumed) return;
                if (checkSelfPermission(RECORD_AUDIO) != PackageManager.PERMISSION_GRANTED) {
                    requestPermissions(new String[]{RECORD_AUDIO}, PHONE_MIC);
                    return;
                }
                VoiceService.begin(this, new PhoneWorker(control.phoneLink(), runner));
            }).show();
    }

    private boolean resumed;
    @Override protected void onResume() { super.onResume(); resumed = true; }
    @Override protected void onPause() { resumed = false; super.onPause(); }

    final class AndroidBridge {
        @JavascriptInterface public void refreshSystemBars() {
            runOnUiThread(() -> refreshBars(web));
        }

        @JavascriptInterface public void startPhoneCall(String runner) {
            if (runner == null || !runner.matches("[a-zA-Z0-9_.:@/-]{1,256}")) return;
            runOnUiThread(() -> {
                WebView current = web;
                if (!trustedVoicePage(current) || !current.hasWindowFocus()) return;
                current.evaluateJavascript("globalThis.raygentPhoneIntent?.(" + org.json.JSONObject.quote(runner) + ")", result -> {
                    if ("true".equals(result)) confirmPhoneCall(current, runner);
                });
            });
        }

        @JavascriptInterface public String phonePhase(String id) {
            PhoneWorker worker = VoiceService.phone();
            return worker != null && id != null && id.equals(worker.id) ? worker.call.phase() : "";
        }

        @JavascriptInterface public void stopPhoneCall(String id) {
            if (id == null || !id.matches("[0-9a-f]{32}")) return;
            runOnUiThread(() -> {
                WebView current = web;
                if (!trustedVoicePage(current)) return;
                current.evaluateJavascript("globalThis.raygentPhoneStop?.('" + id + "')", result -> {
                    if ("true".equals(result) && trustedVoicePage(current)) VoiceService.stopPhone(id);
                });
            });
        }

        @JavascriptInterface public void checkVoiceControl(String runner) {
            if (runner == null || runner.isEmpty() || runner.length() > 256) return;
            runOnUiThread(() -> {
                WebView current = web;
                NativeVoiceControl control = voiceControl;
                if (control == null || !trustedVoicePage(current) || !current.hasWindowFocus() || checkingVoiceControl) return;
                checkingVoiceControl = true;
                new android.app.AlertDialog.Builder(MainActivity.this)
                    .setTitle("Check phone voice control?")
                    .setMessage("This checks the selected runner binding. It does not verify runner reachability, turn on the microphone, or start a call.")
                    .setNegativeButton("Cancel", null)
                    .setPositiveButton("Check", (dialog, which) -> {
                        if (!trustedVoicePage(current) || voiceControl != control || !current.isShown()) return;
                        new Thread(() -> {
                            boolean ok = control.check(runner);
                            runOnUiThread(() -> {
                                if (current == web && voiceControl == control && current.isShown() && !isFinishing() && !isDestroyed())
                                    android.widget.Toast.makeText(MainActivity.this, ok ? "Phone voice control ready"
                                            : "Could not verify phone voice control. Check your selected runner.", android.widget.Toast.LENGTH_LONG).show();
                            });
                        }, "RaygentVoiceCheck").start();
                    }).setOnDismissListener(dialog -> checkingVoiceControl = false).show();
            });
        }

        @JavascriptInterface public boolean nativeAudio() { return true; }
        @JavascriptInterface public void backgroundVoice(boolean enable) {
            runOnUiThread(() -> {
                if (!enable) { stopBackgroundCall(); return; }
                WebView current = web;
                if (current == null || !current.isShown()) return;
                // JavascriptInterface is visible to frames too. Confirm the
                // request with the trusted top document before starting.
                current.evaluateJavascript("globalThis.raygentWantsBackground?.() === true", result -> {
                    if (web != current || !"true".equals(result) || voiceOwner != null) return;
                    if (!trustedVoicePage(current) || !current.hasWindowFocus() || checkSelfPermission(RECORD_AUDIO) != PackageManager.PERMISSION_GRANTED) {
                        current.evaluateJavascript("globalThis.raygentBackgroundReady?.(false)", null);
                        return;
                    }
                    voiceOwner = new VoiceService.Listener() {
                        public void ready() {
                            if (voiceOwner != this || web != current) return;
                            backgroundCall = true;
                            current.evaluateJavascript("globalThis.raygentBackgroundReady?.(true)", null);
                        }
                        public void tick(String args, android.webkit.ValueCallback<String> callback) {
                            if (voiceOwner != this || current != web || isDestroyed() || isFinishing()
                                    || checkSelfPermission(RECORD_AUDIO) != PackageManager.PERMISSION_GRANTED
                                    || !VoiceService.canShowStop(MainActivity.this)) {
                                callback.onReceiveValue(null);
                                return;
                            }
                            current.evaluateJavascript("location.origin===" + org.json.JSONObject.quote(origin)
                                    + " && location.pathname==='/' && globalThis.raygentNativeTick?.(" + args + ")", callback);
                        }
                        public void stopped(boolean hangUp) {
                            if (voiceOwner != this) return;
                            voiceOwner = null;
                            backgroundCall = false;
                            if (web == current) current.evaluateJavascript(hangUp
                                    ? "globalThis.raygentEndVoice?.()"
                                    : "globalThis.raygentBackgroundReady?.(false)", null);
                        }
                    };
                    VoiceService.begin(MainActivity.this, voiceOwner);
                });
            });
        }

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
            if (!("https".equals(u.getScheme()) || "http".equals(u.getScheme()))) return;
            String host = u.getHost();
            if (host == null || u.getUserInfo() != null || url.indexOf('\\') >= 0 ||
                    !host.matches("(?:[a-z0-9-]+\\.)+[a-z][a-z0-9-]*\\.?") ||
                    host.matches(".*\\.(?:localhost|local|internal|lan|home|arpa|onion)\\.?")) return;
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

        @JavascriptInterface
        public void disconnectSol() {
            runOnUiThread(new Runnable() {
                public void run() {
                    Backend.prefs(MainActivity.this).edit().remove("api").remove("token").apply();
                    restartBackend();
                }
            });
        }
    }

    // Never grant capture to artifacts, other origins, or video/screen requests. The
    // live WebView is the only surface for the authenticated Raygent loopback origin.
    private boolean validMicRequest(WebView w, PermissionRequest request) {
        if (w == null || w != web || isDestroyed() || isFinishing()) return false;
        Uri u = request.getOrigin();
        String from = u.getScheme() + "://" + u.getAuthority();
        return MicOrigin.allows(origin, from, request.getResources(), PermissionRequest.RESOURCE_AUDIO_CAPTURE);
    }

    @Override public void onRequestPermissionsResult(int req, String[] perms, int[] res) {
        super.onRequestPermissionsResult(req, perms, res);
        if (req == PHONE_MIC) {
            android.widget.Toast.makeText(this, checkSelfPermission(RECORD_AUDIO) == PackageManager.PERMISSION_GRANTED
                ? "Tap Call again to start." : "Microphone permission is required.", android.widget.Toast.LENGTH_LONG).show();
            return;
        }
        if (req != MIC || micRequest == null) return;
        PermissionRequest request = micRequest;
        micRequest = null;
        if (res.length > 0 && res[0] == PackageManager.PERMISSION_GRANTED && validMicRequest(web, request)) {
            request.grant(new String[] { PermissionRequest.RESOURCE_AUDIO_CAPTURE });
        } else {
            request.deny();
        }
    }

    @Override protected void onStop() {
        if (!backgroundCall && web != null) web.evaluateJavascript("globalThis.raygentEndVoice?.()", null);
        super.onStop();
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
        if (req == PICTURE) {
            Uri selected = res == RESULT_OK && data != null ? data.getData() : null;
            finishPicture(selected);
            return;
        }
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

    private void finishPicture(Uri uri) {
        android.webkit.ValueCallback<Uri[]> cb = pictureCallback;
        WebView view = pickerView;
        pictureCallback = null;
        pickerView = null;
        if (cb != null) cb.onReceiveValue(uri != null && "content".equals(uri.getScheme())
                && trustedVoicePage(view) ? new Uri[]{uri} : null);
    }

    private void dropWebView() {
        finishPicture(null);
        voiceControl = null;
        stopBackgroundCall();
        if (micRequest != null) { micRequest.deny(); micRequest = null; }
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
        dropWebView();
        if (isFinishing() && VoiceService.phone() == null) Backend.stop();
        super.onDestroy();
    }
}
