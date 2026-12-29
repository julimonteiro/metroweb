package dev.jcmonteiro.metroweb;

import android.app.Activity;
import android.app.AlertDialog;
import android.content.Context;
import android.content.Intent;
import android.content.SharedPreferences;
import android.content.MutableContextWrapper;
import android.graphics.Bitmap;
import android.graphics.Color;
import android.net.Uri;
import android.os.Handler;
import android.os.Looper;
import android.view.View;
import android.view.ViewGroup;
import android.webkit.CookieManager;
import android.webkit.JavascriptInterface;
import android.webkit.RenderProcessGoneDetail;
import android.webkit.WebChromeClient;
import android.webkit.WebResourceError;
import android.webkit.WebResourceRequest;
import android.webkit.WebSettings;
import android.webkit.WebView;
import android.webkit.WebViewClient;

import java.util.Locale;

/**
 * The one WebView that plays the music. It outlives the Activity, so it is built on the
 * application context (the wrapper points at the Activity only while attached, for dialogs).
 * Never call onPause() or pauseTimers() on it.
 */
final class Web {
    private static volatile String host = "";

    static String origin() { return "https://" + host; }

    /** The server this app talks to, remembered across updates. Empty until the user has said. */
    static String server(Context c) {
        SharedPreferences p = c.getSharedPreferences("server", Context.MODE_PRIVATE);
        host = p.getString("host", "");
        if (host.isEmpty() && !BuildConfig.SERVER_HOST.isEmpty()) setServer(c, BuildConfig.SERVER_HOST);
        return host;
    }

    /** Accepts "music.example.com" or a pasted address; false if it is not a host name. */
    static boolean setServer(Context c, String address) {
        String h = address.trim().toLowerCase(Locale.ROOT).replaceFirst("^https?://", "").replaceFirst("[/?#].*$", "");
        if (!h.matches("[a-z0-9-]+(\\.[a-z0-9-]+)+")) return false;
        c.getSharedPreferences("server", Context.MODE_PRIVATE).edit().putString("host", h).apply();
        host = h;
        return true;
    }

    private static final Handler MAIN = new Handler(Looper.getMainLooper());
    private static WebView view;
    private static MutableContextWrapper context;
    private static Activity activity;
    private static volatile boolean trusted;

    static boolean isOurs(Uri u) {
        return !host.isEmpty() && "https".equals(u.getScheme()) && host.equals(u.getHost()) && (u.getPort() == -1 || u.getPort() == 443);
    }

    static WebView attach(Activity a) {
        activity = a;
        if (view == null) create(a.getApplicationContext());
        context.setBaseContext(a);
        if (view.getParent() != null) ((ViewGroup) view.getParent()).removeView(view);
        return view;
    }

    static void detach(Activity a) {
        if (activity != a) return; // a newer Activity already took over
        activity = null;
        if (view == null) return;
        if (view.getParent() != null) ((ViewGroup) view.getParent()).removeView(view);
        context.setBaseContext(a.getApplicationContext());
    }

    /** Calls window.metroNative.&lt;call&gt; in the page. Main thread only. */
    static void command(String call) {
        if (view != null && trusted) view.evaluateJavascript("window.metroNative&&window.metroNative." + call, null);
    }

    private static void create(Context app) {
        context = new MutableContextWrapper(app);
        view = new WebView(context);
        view.setBackgroundColor(Color.parseColor("#141218"));
        view.setOverScrollMode(View.OVER_SCROLL_NEVER);
        // keep the renderer at full priority while the view is off screen
        view.setRendererPriorityPolicy(WebView.RENDERER_PRIORITY_IMPORTANT, false);
        WebSettings s = view.getSettings();
        s.setJavaScriptEnabled(true);
        s.setDomStorageEnabled(true);
        s.setMediaPlaybackRequiresUserGesture(false);
        s.setAllowFileAccess(false);
        s.setAllowContentAccess(false);
        view.addJavascriptInterface(new Bridge(app), "MetroNative");
        view.setWebChromeClient(new WebChromeClient());
        view.setWebViewClient(new Client(app));
        view.loadUrl(origin() + "/");
    }

    /** window.MetroNative, fed by web/native.js. Ignored unless the page is ours. */
    private static final class Bridge {
        private final Context app;
        Bridge(Context app) { this.app = app; }

        @JavascriptInterface
        public String version() { return BuildConfig.VERSION_NAME; }

        @JavascriptInterface
        public void track(String id, String title, String artist, String album, String artworkUrl) {
            MAIN.post(() -> { if (trusted) PlaybackService.track(app, id, title, artist, album, artworkUrl); });
        }

        @JavascriptInterface
        public void state(String state, double positionMs, double durationMs, double rate) {
            MAIN.post(() -> { if (trusted) PlaybackService.state(app, state, (long) positionMs, (long) durationMs, (float) rate); });
        }
    }

    private static final class Client extends WebViewClient {
        private final Context app;
        Client(Context app) { this.app = app; }

        private void openOutside(Uri u) {
            String scheme = u.getScheme();
            if (!"https".equals(scheme) && !"http".equals(scheme) && !"mailto".equals(scheme) && !"obtainium".equals(scheme)) return;
            try {
                app.startActivity(new Intent(Intent.ACTION_VIEW, u).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK));
            } catch (Exception ignored) { }
        }

        @Override
        public boolean shouldOverrideUrlLoading(WebView v, WebResourceRequest req) {
            if (isOurs(req.getUrl())) return false;
            openOutside(req.getUrl());
            return true;
        }

        @Override
        public void onPageStarted(WebView v, String url, Bitmap favicon) {
            trusted = isOurs(Uri.parse(url));
            PlaybackService.state(app, "stopped", 0, 0, 1); // a new document has no audio yet
            if (!trusted) {
                v.stopLoading();
                openOutside(Uri.parse(url));
                v.loadUrl(origin() + "/");
            }
        }

        @Override
        public void onPageFinished(WebView v, String url) {
            CookieManager.getInstance().flush(); // keep the login if the process is killed
        }

        @Override
        public void onReceivedError(WebView v, WebResourceRequest req, WebResourceError error) {
            if (!req.isForMainFrame() || activity == null || activity.isFinishing()) return;
            new AlertDialog.Builder(activity)
                .setTitle("Can't reach Metroweb")
                .setMessage(error.getDescription())
                .setPositiveButton("Retry", (d, w) -> v.loadUrl(origin() + "/"))
                .setNegativeButton("Close", null)
                .show();
        }

        @Override
        public boolean onRenderProcessGone(WebView v, RenderProcessGoneDetail detail) {
            if (v != view) return true;
            trusted = false;
            if (v.getParent() != null) ((ViewGroup) v.getParent()).removeView(v);
            v.destroy();
            view = null;
            PlaybackService.state(app, "stopped", 0, 0, 1);
            if (activity != null) activity.recreate();
            return true;
        }
    }
}
