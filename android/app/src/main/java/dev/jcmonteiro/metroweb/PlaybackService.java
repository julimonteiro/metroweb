package dev.jcmonteiro.metroweb;

import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.app.Service;
import android.content.BroadcastReceiver;
import android.content.Context;
import android.content.Intent;
import android.content.IntentFilter;
import android.content.pm.ServiceInfo;
import android.graphics.Bitmap;
import android.graphics.BitmapFactory;
import android.graphics.drawable.Icon;
import android.media.AudioManager;
import android.media.MediaMetadata;
import android.media.session.MediaSession;
import android.media.session.PlaybackState;
import android.net.Uri;
import android.net.wifi.WifiManager;
import android.os.Build;
import android.os.Handler;
import android.os.IBinder;
import android.os.Looper;
import android.os.PowerManager;
import android.os.SystemClock;
import android.webkit.CookieManager;

import java.io.InputStream;
import java.net.HttpURLConnection;
import java.net.URL;
import java.util.Objects;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;

/**
 * Foreground service that keeps the process alive while the page plays, and mirrors the page's
 * player into a MediaSession and notification. Controls are sent back to window.metroNative.
 * Everything here runs on the main thread except the artwork download.
 */
public class PlaybackService extends Service {
    private static final String CHANNEL = "playback";
    private static final int ID = 1;
    private static final String A_PREV = "metroweb.PREV", A_PLAY = "metroweb.PLAY", A_PAUSE = "metroweb.PAUSE",
        A_NEXT = "metroweb.NEXT", A_STOP = "metroweb.STOP";
    /** After this long paused the notification may be swiped away and the process reclaimed. */
    private static final long IDLE_MS = 10 * 60 * 1000;

    // last report from the page; kept here so it survives the service starting and stopping
    private static String trackId = "", title = "", artist = "", album = "", artUrl = "", state = "stopped";
    private static long position, duration, positionAt;
    private static float rate = 1;
    private static Bitmap art;
    private static PlaybackService instance;
    private static boolean starting;
    private static final Handler MAIN = new Handler(Looper.getMainLooper());
    private static final ExecutorService ART = Executors.newSingleThreadExecutor();

    private MediaSession session;
    private PowerManager.WakeLock wakeLock;
    private WifiManager.WifiLock wifiLock;
    private boolean foreground, noisyRegistered;
    private String shown;

    private final Runnable idle = () -> {
        stopForeground(STOP_FOREGROUND_DETACH);
        foreground = false;
    };

    private final BroadcastReceiver noisy = new BroadcastReceiver() {
        @Override public void onReceive(Context c, Intent i) { Web.command("pause()"); }
    };

    static void track(Context c, String id, String t, String ar, String al, String url) {
        trackId = str(id); title = str(t); artist = str(ar); album = str(al);
        if (!str(url).equals(artUrl)) {
            artUrl = str(url);
            art = null;
            loadArt(artUrl);
        }
        publish(c);
    }

    static void state(Context c, String s, long pos, long dur, float r) {
        state = str(s); position = pos; duration = dur; rate = r > 0 ? r : 1;
        positionAt = SystemClock.elapsedRealtime();
        publish(c);
    }

    private static String str(String s) { return s == null ? "" : s; }
    private static boolean active() { return state.equals("playing") || state.equals("buffering"); }

    private static void publish(Context c) {
        if (instance != null) instance.apply();
        else if (active() && !starting) {
            try {
                c.startForegroundService(new Intent(c, PlaybackService.class));
                starting = true;
            } catch (RuntimeException ignored) { /* not allowed from the background right now */ }
        }
    }

    /** Artwork needs the login cookie, and the cookie only ever goes to our own origin. */
    private static void loadArt(String url) {
        if (url.isEmpty() || !Web.isOurs(Uri.parse(url))) return;
        String cookie = CookieManager.getInstance().getCookie(url);
        ART.execute(() -> {
            HttpURLConnection c = null;
            try {
                c = (HttpURLConnection) new URL(url).openConnection();
                c.setInstanceFollowRedirects(false);
                c.setConnectTimeout(10000);
                c.setReadTimeout(10000);
                if (cookie != null) c.setRequestProperty("Cookie", cookie);
                if (c.getResponseCode() != 200) return;
                Bitmap b;
                try (InputStream in = c.getInputStream()) { b = BitmapFactory.decodeStream(in); }
                if (b == null) return;
                int max = Math.max(b.getWidth(), b.getHeight());
                if (max > 512) b = Bitmap.createScaledBitmap(b, b.getWidth() * 512 / max, b.getHeight() * 512 / max, true);
                Bitmap done = b;
                MAIN.post(() -> {
                    if (!url.equals(artUrl)) return;
                    art = done;
                    if (instance != null) instance.apply();
                });
            } catch (Exception ignored) {
            } finally {
                if (c != null) c.disconnect();
            }
        });
    }

    @Override
    public void onCreate() {
        super.onCreate();
        instance = this;
        getSystemService(NotificationManager.class)
            .createNotificationChannel(new NotificationChannel(CHANNEL, "Playback", NotificationManager.IMPORTANCE_LOW));
        session = new MediaSession(this, "Metroweb");
        // headset and Bluetooth buttons arrive here too
        session.setCallback(new MediaSession.Callback() {
            @Override public void onPlay() { Web.command("play()"); }
            @Override public void onPause() { Web.command("pause()"); }
            @Override public void onSkipToNext() { Web.command("next()"); }
            @Override public void onSkipToPrevious() { Web.command("prev()"); }
            @Override public void onSeekTo(long ms) { Web.command("seek(" + ms + ")"); }
            @Override public void onStop() { Web.command("pause()"); }
        }, MAIN);
        session.setSessionActivity(openApp());
        session.setActive(true);
        wakeLock = getSystemService(PowerManager.class).newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, "metroweb:playback");
        wakeLock.setReferenceCounted(false);
        wifiLock = getApplicationContext().getSystemService(WifiManager.class)
            .createWifiLock(WifiManager.WIFI_MODE_FULL_HIGH_PERF, "metroweb:playback");
        wifiLock.setReferenceCounted(false);
    }

    @Override
    public int onStartCommand(Intent intent, int flags, int startId) {
        instance = this; // may be a restart of a service that had just asked to stop
        String action = intent == null ? null : intent.getAction();
        if (action == null) { // startForegroundService: must go foreground before anything else
            starting = false;
            goForeground(build());
            shown = null;
            apply();
        } else if (action.equals(A_STOP)) { // notification swiped away
            if (!active()) {
                instance = null;
                stopSelf();
            }
        } else if (title.isEmpty()) {
            stopSelf(); // a button from a previous process
        } else {
            Web.command(action.equals(A_PREV) ? "prev()" : action.equals(A_NEXT) ? "next()"
                : action.equals(A_PLAY) ? "play()" : "pause()");
        }
        return START_NOT_STICKY;
    }

    private void apply() {
        if (state.equals("stopped") || title.isEmpty()) {
            release();
            stopForeground(STOP_FOREGROUND_REMOVE);
            foreground = false;
            getSystemService(NotificationManager.class).cancel(ID);
            stopSelf();
            instance = null;
            return;
        }
        boolean playing = state.equals("playing"), active = active();
        session.setPlaybackState(new PlaybackState.Builder()
            .setActions(PlaybackState.ACTION_PLAY | PlaybackState.ACTION_PAUSE | PlaybackState.ACTION_PLAY_PAUSE
                | PlaybackState.ACTION_SKIP_TO_NEXT | PlaybackState.ACTION_SKIP_TO_PREVIOUS
                | PlaybackState.ACTION_SEEK_TO | PlaybackState.ACTION_STOP)
            .setState(playing ? PlaybackState.STATE_PLAYING : active ? PlaybackState.STATE_BUFFERING : PlaybackState.STATE_PAUSED,
                position, playing ? rate : 0, positionAt)
            .build());

        // position reports are frequent; only rebuild metadata and notification when something visible changed
        String key = Objects.hash(trackId, title, artist, album, duration, active, art) + "";
        if (!key.equals(shown)) {
            shown = key;
            MediaMetadata.Builder m = new MediaMetadata.Builder()
                .putString(MediaMetadata.METADATA_KEY_TITLE, title)
                .putString(MediaMetadata.METADATA_KEY_ARTIST, artist)
                .putString(MediaMetadata.METADATA_KEY_ALBUM, album)
                .putLong(MediaMetadata.METADATA_KEY_DURATION, duration > 0 ? duration : -1);
            if (art != null) m.putBitmap(MediaMetadata.METADATA_KEY_ALBUM_ART, art);
            session.setMetadata(m.build());
            if (active) goForeground(build());
            else getSystemService(NotificationManager.class).notify(ID, build());
        }

        if (active) {
            MAIN.removeCallbacks(idle);
            if (!foreground) goForeground(build());
            if (!wakeLock.isHeld()) wakeLock.acquire();
            if (!wifiLock.isHeld()) wifiLock.acquire();
            if (!noisyRegistered) {
                registerReceiver(noisy, new IntentFilter(AudioManager.ACTION_AUDIO_BECOMING_NOISY));
                noisyRegistered = true;
            }
        } else {
            release();
            if (foreground && !MAIN.hasCallbacks(idle)) MAIN.postDelayed(idle, IDLE_MS);
        }
    }

    private void goForeground(Notification n) {
        try {
            if (Build.VERSION.SDK_INT >= 29) startForeground(ID, n, ServiceInfo.FOREGROUND_SERVICE_TYPE_MEDIA_PLAYBACK);
            else startForeground(ID, n);
            foreground = true;
        } catch (RuntimeException e) {
            getSystemService(NotificationManager.class).notify(ID, n);
        }
    }

    private void release() {
        if (wakeLock.isHeld()) wakeLock.release();
        if (wifiLock.isHeld()) wifiLock.release();
        if (noisyRegistered) {
            unregisterReceiver(noisy);
            noisyRegistered = false;
        }
    }

    private PendingIntent openApp() {
        Intent open = new Intent(this, MainActivity.class).setFlags(Intent.FLAG_ACTIVITY_NEW_TASK | Intent.FLAG_ACTIVITY_SINGLE_TOP);
        return PendingIntent.getActivity(this, 0, open, PendingIntent.FLAG_IMMUTABLE);
    }

    private PendingIntent send(String action) {
        return PendingIntent.getService(this, action.hashCode(),
            new Intent(this, PlaybackService.class).setAction(action), PendingIntent.FLAG_IMMUTABLE);
    }

    private Notification.Action button(int icon, String label, String action) {
        return new Notification.Action.Builder(Icon.createWithResource(this, icon), label, send(action)).build();
    }

    private Notification build() {
        boolean active = active();
        Notification.Builder b = new Notification.Builder(this, CHANNEL)
            .setSmallIcon(R.drawable.ic_stat)
            .setContentTitle(title.isEmpty() ? "Metroweb" : title)
            .setContentText(artist)
            .setContentIntent(openApp())
            .setDeleteIntent(send(A_STOP))
            .setVisibility(Notification.VISIBILITY_PUBLIC)
            .setOngoing(active)
            .setOnlyAlertOnce(true)
            .setShowWhen(false)
            .addAction(button(android.R.drawable.ic_media_previous, "Previous", A_PREV))
            .addAction(active ? button(android.R.drawable.ic_media_pause, "Pause", A_PAUSE)
                : button(android.R.drawable.ic_media_play, "Play", A_PLAY))
            .addAction(button(android.R.drawable.ic_media_next, "Next", A_NEXT))
            .setStyle(new Notification.MediaStyle().setMediaSession(session.getSessionToken())
                .setShowActionsInCompactView(0, 1, 2));
        if (art != null) b.setLargeIcon(art);
        return b.build();
    }

    /** Swiping the app away keeps music playing; if nothing is playing, clean up. */
    @Override
    public void onTaskRemoved(Intent rootIntent) {
        if (!active()) {
            stopForeground(STOP_FOREGROUND_REMOVE);
            stopSelf();
        }
    }

    @Override
    public void onDestroy() {
        MAIN.removeCallbacks(idle);
        release();
        session.release();
        if (instance == this) instance = null;
        super.onDestroy();
    }

    @Override public IBinder onBind(Intent intent) { return null; }
}
