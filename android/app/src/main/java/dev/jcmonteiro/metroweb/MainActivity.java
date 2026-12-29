package dev.jcmonteiro.metroweb;

import android.Manifest;
import android.app.Activity;
import android.app.AlertDialog;
import android.content.pm.PackageManager;
import android.os.Build;
import android.os.Bundle;
import android.text.InputType;
import android.webkit.CookieManager;
import android.webkit.WebView;
import android.widget.EditText;

/** Shows the shared WebView (see Web); playback does not depend on this Activity. */
public class MainActivity extends Activity {
    private WebView web;

    @Override
    protected void onCreate(Bundle savedInstanceState) {
        super.onCreate(savedInstanceState);
        if (Web.server(this).isEmpty()) askServer();
        else show();
        if (Build.VERSION.SDK_INT >= 33
            && checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED) {
            requestPermissions(new String[]{Manifest.permission.POST_NOTIFICATIONS}, 1);
        }
    }

    private void show() {
        web = Web.attach(this);
        setContentView(web);
    }

    private void askServer() {
        EditText field = new EditText(this);
        field.setHint("music.example.com");
        field.setSingleLine(true);
        field.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_VARIATION_URI);
        AlertDialog dialog = new AlertDialog.Builder(this)
            .setTitle("Your Metroweb server")
            .setView(field)
            .setCancelable(false)
            .setPositiveButton("Connect", null)
            .create();
        dialog.show();
        dialog.getButton(AlertDialog.BUTTON_POSITIVE).setOnClickListener(v -> {
            if (!Web.setServer(this, field.getText().toString())) { field.setError("Enter a host name"); return; }
            dialog.dismiss();
            show();
        });
    }

    @Override
    protected void onStop() {
        CookieManager.getInstance().flush();
        super.onStop();
    }

    @Override
    protected void onDestroy() {
        Web.detach(this);
        super.onDestroy();
    }

    /** Back closes the player or a sheet, then walks history, then leaves the app running. */
    @Override
    public void onBackPressed() {
        if (web == null) { super.onBackPressed(); return; }
        web.evaluateJavascript("!!(window.metroNative&&window.metroNative.back())", handled -> {
            if ("true".equals(handled)) return;
            if (web.canGoBack()) web.goBack();
            else moveTaskToBack(true);
        });
    }
}
