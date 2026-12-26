package android.content.pm;

import android.content.ComponentName;
import android.content.Intent;
import android.os.Bundle;
import java.util.ArrayList;
import java.util.List;

public class PackageManager {
    public static final int PERMISSION_GRANTED = 0;
    public static final int GET_META_DATA = 128;
    public static final int GET_PERMISSIONS = 4096;
    public static boolean declared = true;
    public static Bundle metaData = null;
    public static String[] requestedPermissions = new String[0];
    public static final java.util.Set<String> resolvable = new java.util.HashSet<>();
    public static boolean resolveAll = true;
    public static final List<ResolveInfo> receivers = new ArrayList<>();
    public List<ResolveInfo> queryBroadcastReceivers(Intent intent, int flags) { return receivers; }
    public PackageInfo getPackageInfo(String pkg, int flags) throws NameNotFoundException {
        PackageInfo info = new PackageInfo();
        info.requestedPermissions = requestedPermissions;
        return info;
    }
    public ResolveInfo resolveActivity(Intent intent, int flags) {
        if (resolveAll) return new ResolveInfo("sys", "Settings", true);
        String key = intent.getComponent() != null ? intent.getComponent().toString() : intent.getAction();
        return resolvable.contains(key) ? new ResolveInfo("sys", "Settings", true) : null;
    }
    public static class NameNotFoundException extends Exception {}
    public ServiceInfo getServiceInfo(ComponentName c, int flags) throws NameNotFoundException {
        if (!declared) throw new NameNotFoundException();
        ServiceInfo info = new ServiceInfo();
        info.metaData = metaData;
        return info;
    }
}
