package app.raygent;

/** A single inset owner. Insets and IME heights are measured from the same edge. */
final class SystemBars {
    static int bottom(int navigation, int keyboard) {
        return Math.max(navigation, keyboard);
    }

    // Sol's light bar threshold uses the relative luminance of the page.
    static boolean darkIcons(int color) {
        return 0.2126 * linear(color >> 16) + 0.7152 * linear(color >> 8)
                + 0.0722 * linear(color) > 0.18;
    }

    private static double linear(int channel) {
        double s = (channel & 255) / 255.0;
        return s <= 0.04045 ? s / 12.92 : Math.pow((s + 0.055) / 1.055, 2.4);
    }
}
