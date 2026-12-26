package dev.oneo.nsgo;

import android.content.BroadcastReceiver;
import android.content.Context;
import android.content.Intent;
import java.nio.charset.StandardCharsets;

/**
 * Hears the UnifiedPush distributors the app is registered with (Push), and passes what they say to the app through BackgroundRefreshService, which starts it without a view if it does not run.
 *
 * Only apps with android.push: unifiedpush in nsgo.yaml declare it. It is exported, as distributors are other apps; what does not carry a registration's token, which only its distributor knows, is dropped.
 */
public final class PushReceiver extends BroadcastReceiver {
    @Override
    public void onReceive(Context context, Intent intent) {
        String action = intent.getAction(), token = intent.getStringExtra("token");
        Push.Registration r = token == null ? null : Push.find(context, token);
        if (action == null || r == null) return;
        Intent event = new Intent().putExtra("instance", r.instance);
        switch (action) {
            case "org.unifiedpush.android.connector.NEW_ENDPOINT": {
                String endpoint = intent.getStringExtra("endpoint");
                if (endpoint == null) return;
                Push.activate(context, r);
                event.putExtra("kind", "registered").putExtra("endpoint", endpoint);
                break;
            }
            case "org.unifiedpush.android.connector.MESSAGE": {
                byte[] message = intent.getByteArrayExtra("bytesMessage");
                if (message == null) {
                    // A distributor that follows AND_2 may send only text.
                    String text = intent.getStringExtra("message");
                    if (text == null) return;
                    message = text.getBytes(StandardCharsets.UTF_8);
                }
                event.putExtra("kind", "message").putExtra("message", message);
                break;
            }
            case "org.unifiedpush.android.connector.UNREGISTERED":
                Push.forget(context, r);
                event.putExtra("kind", "unregistered");
                break;
            case "org.unifiedpush.android.connector.REGISTRATION_FAILED":
                if (r.active) return;
                // The next request takes a new token, as the specification asks.
                Push.forget(context, r);
                event.putExtra("kind", "failed").putExtra("reason", intent.getStringExtra("reason"));
                break;
            default:
                return;
        }
        // A distributor may send again what is not acknowledged, such as a message the system did not take.
        String id = intent.getStringExtra("id");
        if (BackgroundRefreshService.push(context, event) && id != null) Push.acknowledge(context, r, id);
    }
}
