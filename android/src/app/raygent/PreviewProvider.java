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
    private static final long LIFETIME = 120000;

    // Browsers may stat, seek and reopen the document. Give each grant its
    // own seekable private cache file, independent of the activity lifetime.
    static Uri publish(android.content.Context context, String html) throws IOException {
        java.io.File dir = new java.io.File(context.getCacheDir(), "html-preview");
        if (!dir.isDirectory() && !dir.mkdirs()) throw new IOException();
        java.io.File[] old = dir.listFiles();
        if (old != null) for (java.io.File f : old)
            if (System.currentTimeMillis() - f.lastModified() >= LIFETIME) f.delete();
        String token = UUID.randomUUID().toString();
        java.io.File file = new java.io.File(dir, token);
        java.nio.file.Files.write(file.toPath(), html.getBytes(StandardCharsets.UTF_8),
                java.nio.file.StandardOpenOption.CREATE_NEW);
        new android.os.Handler(android.os.Looper.getMainLooper()).postDelayed(file::delete, LIFETIME);
        return Uri.parse("content://app.raygent.preview/" + token + "/preview.html");
    }

    private java.io.File resolve(Uri uri) throws FileNotFoundException {
        String path = uri.getEncodedPath();
        if (path == null || !path.matches("/[a-f0-9-]{36}/preview[.]html")
                || uri.getQuery() != null || uri.getFragment() != null) throw new FileNotFoundException();
        java.io.File file = new java.io.File(getContext().getCacheDir(), "html-preview/" + path.substring(1,37));
        long age = System.currentTimeMillis() - file.lastModified();
        if (!file.isFile() || age < 0 || age >= LIFETIME) throw new FileNotFoundException();
        return file;
    }

    @Override public ParcelFileDescriptor openFile(Uri id, String mode) throws FileNotFoundException {
        if (!"r".equals(mode)) throw new FileNotFoundException();
        return ParcelFileDescriptor.open(resolve(id), ParcelFileDescriptor.MODE_READ_ONLY);
    }

        @Override public boolean onCreate() { return true; }
    @Override public String getType(Uri uri) { return "text/html"; }
    @Override public Cursor query(Uri u, String[] p, String s, String[] a, String o) {
        java.io.File file;
        try { file = resolve(u); } catch (FileNotFoundException e) { return null; }
        String[] columns = p == null ? new String[]{"_display_name", "_size"} : p;
        android.database.MatrixCursor cursor = new android.database.MatrixCursor(columns);
        android.database.MatrixCursor.RowBuilder row = cursor.newRow();
        for (String column : columns) {
            if ("_display_name".equals(column)) row.add("preview.html");
            else if ("_size".equals(column)) row.add(file.length());
            else row.add(null);
        }
        return cursor;
    }
    @Override public Uri insert(Uri u, ContentValues v) { throw new UnsupportedOperationException(); }
    @Override public int delete(Uri u, String s, String[] a) { throw new UnsupportedOperationException(); }
    @Override public int update(Uri u, ContentValues v, String s, String[] a) { throw new UnsupportedOperationException(); }
}
