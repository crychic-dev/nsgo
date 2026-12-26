package dev.oneo.nsgo;

import android.app.PendingIntent;
import android.content.Context;
import android.content.Intent;
import android.content.pm.ApplicationInfo;
import android.content.pm.PackageManager;
import android.net.Uri;
import android.os.Bundle;
import android.os.Handler;
import android.os.Looper;
import android.os.Messenger;
import android.util.Log;
import java.util.concurrent.atomic.AtomicBoolean;
import org.json.JSONException;
import org.json.JSONObject;

/**
 * Has Google Play services or microG (GMS) take push messages as one more distributor, for apps with android.fcm in nsgo.yaml. Push registers an instance here when the app chose GMS (mobile.PushDistributorGMS), and GmsPushReceiver hears GMS.
 *
 * GMS registers the app with FCM through its C2DM interface and answers with the device's FCM token. A registration's endpoint is the app's push gateway (android.fcm.endpoint) followed by the registration's token and the FCM token, so the gateway sends each message to FCM as data with the token as "t" and the message as "m".
 */
final class GmsPush {
    static final String PACKAGE = "com.google.android.gms";
    /** How long GMS has to answer a registration before it counts as failed for want of a network. */
    static final long REGISTER_TIMEOUT_MS = 30_000;
    private static final String TAG = "nsgo";
    private static final String REGISTER = "com.google.android.c2dm.intent.REGISTER";
    private static final String META_SENDER = "dev.oneo.nsgo.push.fcm_sender", META_ENDPOINT = "dev.oneo.nsgo.push.fcm_endpoint";

    private GmsPush() {}

    /** Reports whether nsgo.yaml declared android.fcm and GMS takes registrations. */
    static boolean available(Context context) {
        if (sender(context) == null || endpoint(context) == null) return false;
        return context.getPackageManager().resolveService(new Intent(REGISTER).setPackage(PACKAGE), 0) != null;
    }

    /** GMS as a distributor, by the name the system gives it, such as microG Services. */
    static JSONObject distributor(Context context) throws JSONException {
        PackageManager packages = context.getPackageManager();
        String name = PACKAGE;
        try {
            name = String.valueOf(packages.getApplicationInfo(PACKAGE, 0).loadLabel(packages));
        } catch (PackageManager.NameNotFoundException gone) {
            // The query found it a moment ago.
        }
        return new JSONObject().put("id", PACKAGE).put("name", name);
    }

    /** Asks GMS for the device's FCM token, which gives r its endpoint, or a failure once GMS refuses or does not answer. */
    static void register(Context context, Push.Registration r) {
        String sender = sender(context), endpoint = endpoint(context);
        if (sender == null || endpoint == null) {
            fail(context, r, "INTERNAL_ERROR");
            return;
        }
        AtomicBoolean answered = new AtomicBoolean();
        Handler main = new Handler(Looper.getMainLooper());
        Runnable timeout = () -> {
            if (answered.compareAndSet(false, true)) fail(context, r, "NETWORK");
        };
        Messenger reply = new Messenger(new Handler(Looper.getMainLooper(), message -> {
            main.removeCallbacks(timeout);
            if (!answered.compareAndSet(false, true)) return true;
            Intent answer = message.obj instanceof Intent i ? i : null;
            String token = answer == null ? null : answer.getStringExtra("registration_id");
            if (token != null && !token.isEmpty()) {
                registered(context, r, endpoint, token);
            } else {
                String error = answer == null ? null : answer.getStringExtra("error");
                Log.w(TAG, "gms push: registration of " + r.instance + " failed: " + error);
                fail(context, r, "SERVICE_NOT_AVAILABLE".equals(error) ? "NETWORK" : "INTERNAL_ERROR");
            }
            return true;
        }));
        Intent intent = new Intent(REGISTER).setPackage(PACKAGE)
                .putExtra("scope", "GCM")
                .putExtra("sender", sender)
                // GMS reads who asks from this intent's creator.
                .putExtra("app", PendingIntent.getBroadcast(context, 0, new Intent().setPackage(context.getPackageName()), PendingIntent.FLAG_IMMUTABLE))
                .putExtra("google.messenger", reply);
        try {
            if (context.startService(intent) == null) throw new IllegalStateException("GMS has no registration service");
        } catch (RuntimeException e) {
            Log.w(TAG, "gms push: cannot reach GMS", e);
            answered.set(true);
            fail(context, r, "INTERNAL_ERROR");
            return;
        }
        main.postDelayed(timeout, REGISTER_TIMEOUT_MS);
    }

    /** Gives every registration with GMS the endpoint of the FCM token GMS replaced the last one with. */
    static void refreshed(Context context, String token) {
        String endpoint = endpoint(context);
        if (endpoint == null) return;
        for (Push.Registration r : Push.with(context, PACKAGE)) registered(context, r, endpoint, token);
    }

    /** Ends every registration with GMS, which no longer delivers to the app. */
    static void unregistered(Context context) {
        for (Push.Registration r : Push.with(context, PACKAGE)) {
            Push.forget(context, r);
            emit(context, r, new Intent().putExtra("kind", "unregistered"));
        }
    }

    private static void registered(Context context, Push.Registration r, String endpoint, String token) {
        // An instance another distributor took over meanwhile keeps its own endpoint.
        if (Push.find(context, r.token) == null) return;
        Push.activate(context, r);
        emit(context, r, new Intent().putExtra("kind", "registered").putExtra("endpoint", endpoint + r.token + "/" + Uri.encode(token)));
    }

    private static void fail(Context context, Push.Registration r, String reason) {
        if (Push.find(context, r.token) == null) return;
        // The next request takes a new token, as with UnifiedPush distributors.
        Push.forget(context, r);
        emit(context, r, new Intent().putExtra("kind", "failed").putExtra("reason", reason));
    }

    private static void emit(Context context, Push.Registration r, Intent event) {
        if (!BackgroundRefreshService.push(context, event.putExtra("instance", r.instance))) {
            Log.w(TAG, "gms push: failed to enqueue " + event.getStringExtra("kind") + " for " + r.instance);
        }
    }

    private static String sender(Context context) {
        Object raw = meta(context, META_SENDER);
        if (raw instanceof Number n && n.longValue() > 0) return String.valueOf(n.longValue());
        return raw instanceof String s && !s.isEmpty() ? s : null;
    }

    private static String endpoint(Context context) {
        return meta(context, META_ENDPOINT) instanceof String s && !s.isEmpty() ? s : null;
    }

    private static Object meta(Context context, String key) {
        try {
            ApplicationInfo info = context.getPackageManager().getApplicationInfo(context.getPackageName(), PackageManager.GET_META_DATA);
            Bundle meta = info == null ? null : info.metaData;
            return meta == null ? null : meta.get(key);
        } catch (PackageManager.NameNotFoundException impossible) {
            return null;
        }
    }
}
