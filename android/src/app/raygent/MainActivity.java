package app.raygent;

import android.app.Activity;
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
 * served by the agent on loopback. Leaving the app keeps the agent running (RaygentService).
 */
public class MainActivity extends Activity implements Backend.Listener {
    private WebView web;
    private String origin;

    @Override
    protected void onCreate(Bundle saved) {
        super.onCreate(saved);
        Backend.addListener(this);
        starting("Starting Raygent…");
        if (Build.VERSION.SDK_INT >= 33 && checkSelfPermission("android.permission.POST_NOTIFICATIONS") != PackageManager.PERMISSION_GRANTED) {
            requestPermissions(new String[]{"android.permission.POST_NOTIFICATIONS"}, 1);
        }
        RaygentService.start(this);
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
        mark.setCompoundDrawablePadding(dp(12));
        TextView line = new TextView(this);
        line.setText(msg);
        line.setTextColor(getColor(R.color.ink2));
        line.setTextSize(TypedValue.COMPLEX_UNIT_SP, 15);
        line.setPadding(dp(32), dp(10), dp(32), 0);
        line.setGravity(Gravity.CENTER);
        box.addView(mark);
        box.addView(line);
        setContentView(box);
    }

    private int dp(int v) { return Math.round(v * getResources().getDisplayMetrics().density); }

    @Override
    public void ready(String url, String secret) {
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
        starting(code == -1 ? "Raygent could not start on this phone." : "The agent stopped. Restarting…");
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
        w.setWebViewClient(new WebViewClient() {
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
                if (!"true".equals(v)) moveTaskToBack(true); // keep the agent: tasks keep running
            }
        });
    }

    @Override
    protected void onDestroy() {
        Backend.removeListener(this);
        dropWebView();
        super.onDestroy();
    }
}
