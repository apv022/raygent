package app.raygent;

import java.security.SecureRandom;

/**
 * Hands a screen-text draft from the assistant panel to MainActivity inside this process only.
 *
 * MainActivity is exported, so an intent extra could come from any app. Instead the panel parks the
 * draft here under a random one-time key and puts only the key in its explicit intent. MainActivity
 * takes the draft once, within two minutes, and only with the matching key. Nothing is written to
 * disk; a new handoff or a take replaces or clears the slot.
 */
final class AssistHandoff {
    static final long TTL_NANOS = 120_000_000_000L;
    private static final SecureRandom RANDOM = new SecureRandom();

    interface Clock { long nanos(); }
    static Clock clock = System::nanoTime;

    private static String key, draft, note;
    private static long until;

    /** Parks a draft and returns the key to put in the explicit intent. */
    static synchronized String park(String text, String processingNote) {
        byte[] raw = new byte[16];
        RANDOM.nextBytes(raw);
        StringBuilder k = new StringBuilder();
        for (byte b : raw) k.append(String.format("%02x", b & 255));
        key = k.toString();
        draft = text;
        note = processingNote;
        until = clock.nanos() + TTL_NANOS;
        return key;
    }

    /** Returns {draft, note} once for the matching key before expiry; null otherwise. Always clears on a match or expiry. */
    static synchronized String[] take(String presented) {
        if (key == null) return null;
        if (clock.nanos() - until > 0) { clear(); return null; }
        if (presented == null || !java.security.MessageDigest.isEqual(presented.getBytes(), key.getBytes())) return null;
        String[] out = {draft, note};
        clear();
        return out;
    }

    static synchronized void clear() { key = draft = note = null; until = 0; }
}
