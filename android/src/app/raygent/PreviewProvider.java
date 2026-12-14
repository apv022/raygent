package app.raygent;

import android.content.ContentProvider;
import android.content.ContentValues;
import android.database.Cursor;
import android.net.Uri;
import android.os.ParcelFileDescriptor;
import java.io.FileNotFoundException;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.util.UUID;

/** A short-lived read grant for one chosen document. No filesystem or WebView access. */
public final class PreviewProvider extends ContentProvider {
    private static Uri current;
    private static byte[] bytes;

    static synchronized Uri publish(String html) {
        Uri id = Uri.parse("content://app.raygent.preview/" + UUID.randomUUID() + "/preview.html");
        bytes = html.getBytes(StandardCharsets.UTF_8);
        current = id;
        new android.os.Handler(android.os.Looper.getMainLooper()).postDelayed(() -> {
            synchronized (PreviewProvider.class) {
                if (id.equals(current)) { current = null; bytes = null; }
            }
        }, 120000);
        return id;
    }

    @Override public ParcelFileDescriptor openFile(Uri id, String mode) throws FileNotFoundException {
        synchronized (PreviewProvider.class) {
            if (!"r".equals(mode) || !id.equals(current)) throw new FileNotFoundException();
            return openPipeHelper(id, "text/html", null, bytes, (fd, uri, type, options, data) -> {
                try (ParcelFileDescriptor.AutoCloseOutputStream out = new ParcelFileDescriptor.AutoCloseOutputStream(fd)) {
                    out.write(data);
                } catch (IOException ignored) { /* viewer closed */ }
            });
        }
    }

    @Override public boolean onCreate() { return true; }
    @Override public String getType(Uri uri) { return "text/html"; }
    @Override public Cursor query(Uri u, String[] p, String s, String[] a, String o) { return null; }
    @Override public Uri insert(Uri u, ContentValues v) { throw new UnsupportedOperationException(); }
    @Override public int delete(Uri u, String s, String[] a) { throw new UnsupportedOperationException(); }
    @Override public int update(Uri u, ContentValues v, String s, String[] a) { throw new UnsupportedOperationException(); }
}
