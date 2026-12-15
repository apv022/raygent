package app.raygent;

public class MicOriginTest {
    private static final String AUDIO = "audio";
    private static final String LOOPBACK = "http://127.0.0.1:9876";
    private static void check(boolean pass) { if (!pass) throw new AssertionError(); }
    public static void main(String[] args) {
        check(MicOrigin.allows(LOOPBACK, LOOPBACK, new String[] { AUDIO }, AUDIO));
        check(!MicOrigin.allows(LOOPBACK, "http://127.0.0.1:5555", new String[] { AUDIO }, AUDIO));
        check(!MicOrigin.allows(LOOPBACK, "https://other.example", new String[] { AUDIO }, AUDIO));
        check(!MicOrigin.allows(LOOPBACK, LOOPBACK, new String[] { AUDIO, "video" }, AUDIO));
        check(!MicOrigin.allows(LOOPBACK, LOOPBACK, new String[] { "video" }, AUDIO));
        check(!MicOrigin.allows(null, LOOPBACK, new String[] { AUDIO }, AUDIO));
        System.out.println("6 Android microphone origin checks passed");
    }
}
