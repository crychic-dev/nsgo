package android.content;

import android.app.job.JobScheduler;
import android.content.pm.PackageManager;
import android.os.Bundle;
import java.util.ArrayList;
import java.util.List;

public class Context {
    public static final int MODE_PRIVATE = 0;
    private static final SharedPreferences preferences = new SharedPreferences();
    /** The broadcasts sent, in order, and whether each shared the app's identity. */
    public static final List<Intent> sent = new ArrayList<>();
    public static final List<Boolean> identified = new ArrayList<>();
    public static final List<Intent> startedActivities = new ArrayList<>();
    public static final java.util.Set<String> failStart = new java.util.HashSet<>();
    /** The services started, in order; failServices has starting one throw. */
    public static final List<Intent> services = new ArrayList<>();
    public static boolean failServices;
    public Context getApplicationContext() { return this; }
    public int checkSelfPermission(String name) { return PackageManager.PERMISSION_GRANTED; }
    public PackageManager getPackageManager() { return new PackageManager(); }
    public String getPackageName() { return "dev.oneo.nsgo.test"; }
    public SharedPreferences getSharedPreferences(String name, int mode) { return preferences; }
    public void sendBroadcast(Intent intent) { sendBroadcast(intent, null, null); }
    public void sendBroadcast(Intent intent, String permission, Bundle options) { sent.add(intent); identified.add(options != null); }
    public ComponentName startService(Intent intent) {
        if (failServices) throw new IllegalStateException("not allowed to start service");
        services.add(intent);
        return new ComponentName(intent.getPackage(), "Service");
    }
    public void startActivity(Intent intent) {
        String key = intent.getComponent() != null ? intent.getComponent().toString() : intent.getAction();
        if (failStart.contains(key)) throw new SecurityException("denied: " + key);
        startedActivities.add(intent);
    }
    public <T> T getSystemService(Class<T> type) {
        if (type == JobScheduler.class) return type.cast(JobScheduler.app());
        if (type == android.os.PowerManager.class) return type.cast(new android.os.PowerManager());
        if (type == android.app.ActivityManager.class) return type.cast(new android.app.ActivityManager());
        if (type == android.app.usage.UsageStatsManager.class) return type.cast(new android.app.usage.UsageStatsManager());
        return null;
    }
}
