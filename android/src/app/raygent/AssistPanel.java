package app.raygent;

import android.animation.ValueAnimator;
import android.content.Context;
import android.graphics.Color;
import android.graphics.Typeface;
import android.graphics.drawable.GradientDrawable;
import android.util.TypedValue;
import android.view.Gravity;
import android.view.View;
import android.view.ViewGroup;
import android.view.animation.LinearInterpolator;
import android.widget.Button;
import android.widget.FrameLayout;
import android.widget.ImageView;
import android.widget.LinearLayout;
import android.widget.TextView;

/**
 * The views of the assistant panel: a dimmed scrim and a card pinned to the bottom of the screen
 * with the animated Raygent mark, a one-line status (an accessibility live region), where speech is
 * processed, a microphone indicator, what Android shared from the screen, and the actions.
 *
 * It only renders AssistSurface; it keeps no state of its own, so a rebuild (rotation, theme)
 * loses nothing. Motion is decoration: every state also has its own text and ring colour, and
 * animation is skipped when Android's animator duration scale is off (Remove animations).
 */
final class AssistPanel {
    interface Actions {
        void speakOrCancel();
        void askAboutScreen();
        void openChat();
        void close();
    }

    private final Context context;
    final FrameLayout root;
    final LinearLayout card;
    final ImageView icon;
    final GradientDrawable ring;
    final TextView status, note, mic, chip;
    final Button primary, screen, chat, close;
    private ValueAnimator anim;
    private AssistSurface.State animated;
    private String lastStatus = "";

    AssistPanel(Context context, Actions actions) {
        this.context = context;
        root = new FrameLayout(context);
        View scrim = new View(context);
        scrim.setBackgroundColor(0x66000000);
        scrim.setImportantForAccessibility(View.IMPORTANT_FOR_ACCESSIBILITY_NO);
        scrim.setOnClickListener(v -> actions.close());
        root.addView(scrim, new FrameLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.MATCH_PARENT));

        card = new LinearLayout(context);
        card.setOrientation(LinearLayout.VERTICAL);
        card.setPadding(dp(20), dp(18), dp(20), dp(16));
        GradientDrawable bg = new GradientDrawable();
        bg.setColor(context.getColor(R.color.surface));
        float r = dp(24);
        bg.setCornerRadii(new float[]{r, r, r, r, 0, 0, 0, 0});
        card.setBackground(bg);
        card.setClickable(true); // taps on the card never reach the scrim
        card.setContentDescription("Raygent assistant");
        FrameLayout.LayoutParams cardLp = new FrameLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT,
                ViewGroup.LayoutParams.WRAP_CONTENT, Gravity.BOTTOM | Gravity.CENTER_HORIZONTAL);
        root.addView(card, cardLp);

        LinearLayout head = new LinearLayout(context);
        head.setOrientation(LinearLayout.HORIZONTAL);
        head.setGravity(Gravity.CENTER_VERTICAL);
        icon = new ImageView(context);
        icon.setImageResource(R.drawable.ic_launcher_foreground);
        ring = new GradientDrawable();
        ring.setShape(GradientDrawable.OVAL);
        ring.setColor(context.getColor(R.color.icon_bg));
        icon.setBackground(ring);
        head.addView(icon, new LinearLayout.LayoutParams(dp(56), dp(56)));
        LinearLayout text = new LinearLayout(context);
        text.setOrientation(LinearLayout.VERTICAL);
        text.setPadding(dp(14), 0, 0, 0);
        status = label(17, R.color.ink);
        status.setTypeface(Typeface.create("sans-serif-medium", Typeface.NORMAL));
        status.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE);
        note = label(13, R.color.ink2);
        text.addView(status);
        text.addView(note);
        head.addView(text, new LinearLayout.LayoutParams(0, ViewGroup.LayoutParams.WRAP_CONTENT, 1));
        card.addView(head);

        mic = label(14, R.color.ink);
        mic.setText("●  Microphone on");
        mic.setTextColor(0xFFC62828);
        mic.setPadding(0, dp(10), 0, 0);
        mic.setImportantForAccessibility(View.IMPORTANT_FOR_ACCESSIBILITY_NO); // the status says it
        card.addView(mic);

        chip = label(13, R.color.ink2);
        chip.setPadding(0, dp(10), 0, 0);
        card.addView(chip);

        LinearLayout row = new LinearLayout(context);
        row.setOrientation(LinearLayout.HORIZONTAL);
        row.setGravity(Gravity.END | Gravity.CENTER_VERTICAL);
        row.setPadding(0, dp(12), 0, 0);
        close = button("Close", v -> actions.close());
        chat = button("Open full Chat", v -> actions.openChat());
        screen = button("Ask about this screen", v -> actions.askAboutScreen());
        primary = button("Speak", v -> actions.speakOrCancel());
        primary.setTypeface(Typeface.create("sans-serif-medium", Typeface.NORMAL));
        row.addView(close);
        row.addView(chat);
        row.addView(primary);
        card.addView(screen, new LinearLayout.LayoutParams(ViewGroup.LayoutParams.WRAP_CONTENT, ViewGroup.LayoutParams.WRAP_CONTENT));
        card.addView(row, new LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT));
        // The session window spans the whole screen (VoiceInteractionSession sets MATCH_PARENT and no
        // inset fitting), so keep the card's buttons above the navigation bar and cutouts.
        root.setOnApplyWindowInsetsListener((v, insets) -> {
            card.setPadding(dp(20), dp(18), dp(20), dp(16) + insets.getSystemWindowInsetBottom());
            return insets;
        });
        fitWidth();
    }

    /** Keeps the card readable on tablets and in landscape: at most 560 dp wide, centred. */
    void fitWidth() {
        int screenW = context.getResources().getDisplayMetrics().widthPixels;
        FrameLayout.LayoutParams lp = (FrameLayout.LayoutParams) card.getLayoutParams();
        lp.width = Math.min(screenW, dp(560));
        card.setLayoutParams(lp);
    }

    private TextView label(int sp, int color) {
        TextView t = new TextView(context);
        t.setTextSize(TypedValue.COMPLEX_UNIT_SP, sp);
        t.setTextColor(context.getColor(color));
        return t;
    }

    private Button button(String text, View.OnClickListener l) {
        Button b = new Button(context, null, android.R.attr.borderlessButtonStyle);
        b.setText(text);
        b.setAllCaps(false);
        b.setTextColor(context.getColor(R.color.beam));
        b.setOnClickListener(l);
        b.setMinHeight(dp(48)); // touch target
        return b;
    }

    int dp(int v) { return Math.round(v * context.getResources().getDisplayMetrics().density); }

    /** Draws the state. Called on the main thread after every AssistSurface change. */
    void render(AssistSurface s) {
        AssistSurface.State st = s.state();
        String line = s.status();
        if (!line.equals(lastStatus)) {
            status.setAccessibilityLiveRegion(st == AssistSurface.State.ERROR
                    ? View.ACCESSIBILITY_LIVE_REGION_ASSERTIVE : View.ACCESSIBILITY_LIVE_REGION_POLITE);
            status.setText(line);
            lastStatus = line;
        }
        String n = s.processingNote();
        note.setText(n);
        note.setVisibility(n.isEmpty() ? View.GONE : View.VISIBLE);
        mic.setVisibility(s.micOn() ? View.VISIBLE : View.GONE);
        String c = s.screen().chip();
        chip.setText(c);
        chip.setVisibility(c.isEmpty() || st == AssistSurface.State.LOCKED ? View.GONE : View.VISIBLE);

        primary.setVisibility(s.busy() || s.canSpeak() ? View.VISIBLE : View.GONE);
        primary.setText(s.busy() ? "Cancel" : (st == AssistSurface.State.READY ? "Speak" : "Speak again"));
        primary.setContentDescription(s.busy() ? (s.micOn() ? "Cancel and turn off the microphone" : "Cancel")
                : "Speak to Raygent. Turns on the microphone.");
        screen.setVisibility(s.canAskAboutScreen() ? View.VISIBLE : View.GONE);
        screen.setContentDescription("Ask about this screen. Opens Chat with the screen text as a draft you can read before sending.");
        chat.setVisibility(s.canOpenChat() ? View.VISIBLE : View.GONE);
        close.setVisibility(st == AssistSurface.State.LOCKED || !s.busy() ? View.VISIBLE : View.GONE);

        icon.setContentDescription(s.iconDescription());
        ring.setStroke(dp(3), ringColor(st));
        animate(st);
    }

    private static int ringColor(AssistSurface.State st) {
        switch (st) {
            case LISTENING: return 0xFFC62828;   // red: microphone
            case THINKING: case STARTING: return 0xFFD9631A; // beam
            case SPEAKING: return 0xFF2E7D32;    // green
            case ERROR: return 0xFF8E0000;
            default: return Color.TRANSPARENT;
        }
    }

    /** True unless the person turned animations off (developer option or Remove animations). */
    static boolean motionAllowed() { return ValueAnimator.areAnimatorsEnabled(); }

    private void animate(AssistSurface.State st) {
        if (st == animated) return;
        stopAnimation();
        animated = st;
        if (!motionAllowed()) return;
        switch (st) {
            case LISTENING: anim = ValueAnimator.ofFloat(1f, 1.12f); anim.setDuration(600); break;
            case THINKING: case STARTING: anim = ValueAnimator.ofFloat(0f, 360f); anim.setDuration(1800); anim.setInterpolator(new LinearInterpolator()); break;
            case SPEAKING: anim = ValueAnimator.ofFloat(0.65f, 1f); anim.setDuration(320); break;
            default: return;
        }
        final AssistSurface.State which = st;
        anim.setRepeatCount(ValueAnimator.INFINITE);
        if (which != AssistSurface.State.THINKING && which != AssistSurface.State.STARTING) anim.setRepeatMode(ValueAnimator.REVERSE);
        anim.addUpdateListener(a -> {
            float v = (float) a.getAnimatedValue();
            if (which == AssistSurface.State.LISTENING) { icon.setScaleX(v); icon.setScaleY(v); }
            else if (which == AssistSurface.State.SPEAKING) icon.setAlpha(v);
            else icon.setRotation(v);
        });
        anim.start();
    }

    void stopAnimation() {
        if (anim != null) anim.cancel();
        anim = null;
        animated = null;
        icon.setScaleX(1f);
        icon.setScaleY(1f);
        icon.setAlpha(1f);
        icon.setRotation(0f);
    }

    /** Top of the card in window coordinates, for the session's content insets. */
    int cardTop() { return card.getTop(); }
}
