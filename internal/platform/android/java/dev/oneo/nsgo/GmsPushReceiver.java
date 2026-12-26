package dev.oneo.nsgo;

import android.content.BroadcastReceiver;
import android.content.Context;
import android.content.Intent;
import android.util.Log;
import java.nio.charset.StandardCharsets;

/**
 * Hears Google Play services or microG (GMS) for the registrations GmsPush made, and passes what they say to the app through BackgroundRefreshService, as PushReceiver does for UnifiedPush distributors.
 *
 * Only apps with android.fcm in nsgo.yaml declare it, exported with the permission only GMS holds. A message that does not carry a GMS registration's token is dropped.
 */
public final class GmsPushReceiver extends BroadcastReceiver {
    private static final String TAG = "nsgo";

    @Override
    public void onReceive(Context context, Intent intent) {
        if (intent == null || intent.getAction() == null) return;
        switch (intent.getAction()) {
            case "com.google.android.c2dm.intent.RECEIVE":
                message(context, intent);
                break;
            case "com.google.android.c2dm.intent.REGISTRATION": {
                String token = intent.getStringExtra("registration_id");
                if (token != null && !token.isEmpty()) {
                    GmsPush.refreshed(context, token);
                } else if (intent.getStringExtra("unregistered") != null) {
                    GmsPush.unregistered(context);
                }
                break;
            }
            default:
        }
    }

    private static void message(Context context, Intent intent) {
        String type = intent.getStringExtra("message_type");
        if (type != null && !type.equals("gcm")) {
            // Such as deleted_messages, after FCM dropped messages it held too long.
            Log.w(TAG, "gms push receiver: ignoring " + type);
            return;
        }
        String token = intent.getStringExtra("t"), message = intent.getStringExtra("m");
        Push.Registration r = token == null ? null : Push.find(context, token);
        if (r == null || !r.distributor.equals(GmsPush.PACKAGE) || message == null) {
            Log.w(TAG, "gms push receiver: ignoring a message with unknown token");
            return;
        }
        Intent event = new Intent().putExtra("instance", r.instance).putExtra("kind", "message").putExtra("message", message.getBytes(StandardCharsets.UTF_8));
        if (!BackgroundRefreshService.push(context, event)) Log.w(TAG, "gms push receiver: failed to enqueue a message for " + r.instance);
    }
}
