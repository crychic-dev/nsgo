package android.content;

import android.app.PendingIntent;
import java.util.HashMap;
import java.util.Map;

public class Intent {
    public static final int FLAG_ACTIVITY_NEW_TASK = 0x10000000;
    private final String action;
    private android.net.Uri data;
    private ComponentName component;
    private int flags;
    private String target;
    public final Map<String, Object> extras = new HashMap<>();
    public Intent() { this(null); }
    public Intent(String action) { this.action = action; }
    public Intent(String action, android.net.Uri uri) { this.action = action; this.data = uri; }
    public String getAction() { return action; }
    public android.net.Uri getData() { return data; }
    public Intent setComponent(ComponentName c) { this.component = c; return this; }
    public ComponentName getComponent() { return component; }
    public Intent addFlags(int f) { this.flags |= f; return this; }
    public int getFlags() { return flags; }
    public Intent setPackage(String target) { this.target = target; return this; }
    public String getPackage() { return target; }
    public Intent putExtra(String key, String value) { extras.put(key, value); return this; }
    public Intent putExtra(String key, String[] value) { extras.put(key, value); return this; }
    public Intent putExtra(String key, byte[] value) { extras.put(key, value); return this; }
    public Intent putExtra(String key, PendingIntent value) { extras.put(key, value); return this; }
    public Intent putExtra(String key, android.os.Parcelable value) { extras.put(key, value); return this; }
    public boolean hasExtra(String key) { return extras.containsKey(key); }
    public int getIntExtra(String key, int fallback) { return extras.get(key) instanceof Integer n ? n : fallback; }
    public String getStringExtra(String key) { return extras.get(key) instanceof String s ? s : null; }
    public byte[] getByteArrayExtra(String key) { return extras.get(key) instanceof byte[] b ? b : null; }
}
