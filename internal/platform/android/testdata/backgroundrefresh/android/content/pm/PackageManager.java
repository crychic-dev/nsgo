package android.content.pm;

import android.content.ComponentName;
import android.content.Intent;
import android.os.Bundle;
import java.util.ArrayList;
import java.util.List;

public class PackageManager {
    public static final int PERMISSION_GRANTED = 0;
    public static final int GET_META_DATA = 128;
    public static boolean declared = true;
    public static Bundle metaData = null;
    public static final List<ResolveInfo> receivers = new ArrayList<>();
    public List<ResolveInfo> queryBroadcastReceivers(Intent intent, int flags) { return receivers; }
    public static class NameNotFoundException extends Exception {}
    public ServiceInfo getServiceInfo(ComponentName c, int flags) throws NameNotFoundException {
        if (!declared) throw new NameNotFoundException();
        ServiceInfo info = new ServiceInfo();
        info.metaData = metaData;
        return info;
    }
}
