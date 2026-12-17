package app.raygent;

import android.app.Activity;
import android.content.Intent;
import android.os.Bundle;
import android.provider.Settings;
import android.view.Gravity;
import android.widget.Button;
import android.widget.LinearLayout;
import android.widget.TextView;

/** Launch-only Android assistant entry. This activity never processes assist context or starts audio. */
public final class AssistActivity extends Activity {
    @Override public void onCreate(Bundle state) {
        super.onCreate(state);
        if (!Intent.ACTION_ASSIST.equals(getIntent().getAction())) {
            finish();
            return;
        }
        LinearLayout box = new LinearLayout(this);
        box.setOrientation(LinearLayout.VERTICAL);
        box.setGravity(Gravity.CENTER);
        TextView title = new TextView(this);
        title.setText("Raygent");
        title.setTextSize(24);
        box.addView(title);
        Button open = new Button(this);
        open.setText("Open Raygent prompt");
        // Create a new explicit intent rather than forwarding any supplied data, grants or extras.
        open.setOnClickListener(view -> {
            startActivity(new Intent(this, MainActivity.class).setAction(MainActivity.ACTION_FOCUS_PROMPT));
            finish();
        });
        box.addView(open);
        Button settings = new Button(this);
        settings.setText("Default assistant settings");
        settings.setOnClickListener(view -> {
            try {
                startActivity(new Intent(Settings.ACTION_VOICE_INPUT_SETTINGS));
            } catch (android.content.ActivityNotFoundException e) {
                startActivity(new Intent(Settings.ACTION_SETTINGS));
            }
        });
        box.addView(settings);
        setContentView(box);
    }
}
