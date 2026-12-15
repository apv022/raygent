// Authorize only the single requested audio capability at the current app origin.
package app.raygent;

final class MicOrigin {
    private MicOrigin() {}
    static boolean allows(String current, String requested, String[] resources, String audio) {
        return current != null && current.equals(requested) && resources != null
                && resources.length == 1 && audio.equals(resources[0]);
    }
}
