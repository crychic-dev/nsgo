package dev.oneo.nsgo;

import android.app.job.JobInfo;
import android.app.job.JobParameters;
import android.app.job.JobScheduler;
import android.content.Context;
import android.content.Intent;
import android.content.pm.PackageManager;
import android.content.pm.ResolveInfo;
import android.os.Build;
import android.os.Bundle;
import android.os.Handler;
import android.os.Message;
import android.os.Messenger;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.List;
import org.json.JSONObject;

/** Runs the real Push, PushReceiver and BackgroundRefreshService against stubbed broadcasts, JobScheduler and engines: a registration's life with its distributor, and its events' way to the app. */
public final class PushCheck {
    private static final String CONNECTOR = "org.unifiedpush.android.connector.", DISTRIBUTOR = "org.unifiedpush.android.distributor.";
    private static final String C2DM = "com.google.android.c2dm.intent.";
    private static final Context context = new Context();

    public static void main(String[] args) throws Exception {
        distributors();
        registration();
        gms();
        runs();
        System.out.println("ok");
    }

    private static void distributors() throws Exception {
        PackageManager.receivers.add(new ResolveInfo("io.heckel.ntfy", "ntfy", true));
        PackageManager.receivers.add(new ResolveInfo("io.heckel.ntfy", "ntfy", true));
        PackageManager.receivers.add(new ResolveInfo("private.app", "Private", false));
        NsgoEngine owner = new NsgoEngine(context);
        command(owner, "{\"op\":\"push_distributors\",\"seq\":4}");
        JSONObject answer = new JSONObject(owner.written.get(0));
        expect(answer.optLong("seq") == 4 && answer.optString("distributors").equals("[{\"id\":\"io.heckel.ntfy\",\"name\":\"ntfy\"}]"), "distributors answered " + answer);
        command(owner, "{\"op\":\"close_notification\",\"id\":\"room:1\"}");
        expect(Notifications.closed.equals(List.of("room:1")), "closed " + Notifications.closed);
    }

    private static void registration() throws Exception {
        register("io.heckel.ntfy");
        NsgoEngine regCheck = new NsgoEngine(context);
        command(regCheck, "{\"op\":\"push_registrations\",\"seq\":10}");
        JSONObject pendingRegs = new JSONObject(regCheck.written.get(0));
        expect(pendingRegs.optLong("seq") == 10 && pendingRegs.optString("registrations").equals("[{\"instance\":\"alice\",\"distributor\":\"io.heckel.ntfy\",\"active\":false}]"), "pending registrations " + pendingRegs);
        Intent first = last(DISTRIBUTOR + "REGISTER", "io.heckel.ntfy");
        String token = first.getStringExtra("token");
        expect(token.length() == 36 && first.extras.get("pi") != null && first.getStringExtra("application").equals("dev.oneo.nsgo.test") && first.getStringExtra("message").equals("Alice"), "REGISTER carries " + first.extras);
        expect(Context.identified.get(Context.identified.size() - 1), "Android 14's REGISTER does not share the app's identity");
        Build.VERSION.SDK_INT = 33;
        register("io.heckel.ntfy");
        expect(last(DISTRIBUTOR + "REGISTER", "io.heckel.ntfy").getStringExtra("token").equals(token), "registering again changed the token");
        expect(!Context.identified.get(Context.identified.size() - 1), "Android 13 has no identity to share");
        Build.VERSION.SDK_INT = 34;

        // What does not carry the token is dropped, and never acknowledged.
        int sent = Context.sent.size();
        receive("MESSAGE", new Intent(CONNECTOR + "MESSAGE").putExtra("token", "guessed").putExtra("id", "1").putExtra("bytesMessage", new byte[1]));
        receive("MESSAGE", new Intent(CONNECTOR + "MESSAGE").putExtra("bytesMessage", new byte[1]));
        expect(Context.sent.size() == sent && events().isEmpty(), "a message without the token reached the app");

        receive("NEW_ENDPOINT", new Intent(CONNECTOR + "NEW_ENDPOINT").putExtra("token", token).putExtra("id", "7").putExtra("endpoint", "https://ntfy.sh/up1"));
        NsgoEngine activeCheck = new NsgoEngine(context);
        command(activeCheck, "{\"op\":\"push_registrations\",\"seq\":11}");
        JSONObject activeRegs = new JSONObject(activeCheck.written.get(0));
        expect(activeRegs.optLong("seq") == 11 && activeRegs.optString("registrations").equals("[{\"instance\":\"alice\",\"distributor\":\"io.heckel.ntfy\",\"active\":true}]"), "active registrations " + activeRegs);
        Intent ack = last(DISTRIBUTOR + "MESSAGE_ACK", "io.heckel.ntfy");
        expect(ack.getStringExtra("id").equals("7") && ack.getStringExtra("token").equals(token), "acknowledged with " + ack.extras);
        expect(events().size() == 1 && event(0, "kind").equals("registered") && event(0, "instance").equals("alice") && event(0, "endpoint").equals("https://ntfy.sh/up1"), "endpoint event " + events());
        JobInfo job = scheduler().getPendingJob(BackgroundRefreshService.PUSH_JOB_ID);
        expect(job.isExpedited() && job.getNetworkType() == JobInfo.NETWORK_TYPE_ANY, "a push event's job is not expedited");

        // Out of quota for expedited jobs, a regular one takes the event.
        JobScheduler.outOfQuota = true;
        receive("MESSAGE", new Intent(CONNECTOR + "MESSAGE").putExtra("token", token).putExtra("id", "8").putExtra("bytesMessage", new byte[1]));
        JobScheduler.outOfQuota = false;
        expect(events().size() == 2 && !scheduler().getPendingJob(BackgroundRefreshService.PUSH_JOB_ID).isExpedited(), "a message out of quota was dropped");
        expect(last(DISTRIBUTOR + "MESSAGE_ACK", "io.heckel.ntfy").getStringExtra("id").equals("8"), "a queued message was not acknowledged");
        // What the system does not take stays unacknowledged.
        int acknowledged = Context.sent.size();
        JobScheduler.refuseWork = true;
        receive("MESSAGE", new Intent(CONNECTOR + "MESSAGE").putExtra("token", token).putExtra("id", "9").putExtra("bytesMessage", new byte[1]));
        JobScheduler.refuseWork = false;
        expect(events().size() == 2 && Context.sent.size() == acknowledged, "a refused message was acknowledged");
        events().remove(1);

        // A failure that comes after the endpoint is an earlier request's.
        receive("REGISTRATION_FAILED", new Intent(CONNECTOR + "REGISTRATION_FAILED").putExtra("token", token).putExtra("reason", "NETWORK"));
        expect(events().size() == 1, "a late failure reached the app");

        // Another distributor takes the instance over.
        register("org.sunup");
        String second = last(DISTRIBUTOR + "REGISTER", "org.sunup").getStringExtra("token");
        Intent ended = Context.sent.get(Context.sent.size() - 2);
        expect(ended.getAction().equals(DISTRIBUTOR + "UNREGISTER") && ended.getPackage().equals("io.heckel.ntfy") && ended.getStringExtra("token").equals(token) && !second.equals(token), "the last distributor kept its registration");
        receive("REGISTRATION_FAILED", new Intent(CONNECTOR + "REGISTRATION_FAILED").putExtra("token", second).putExtra("reason", "ACTION_REQUIRED"));
        expect(event(1, "kind").equals("failed") && event(1, "reason").equals("ACTION_REQUIRED"), "failure event " + events());
        register("org.sunup");
        String third = last(DISTRIBUTOR + "REGISTER", "org.sunup").getStringExtra("token");
        expect(!third.equals(second), "a refused token was used again");
        receive("UNREGISTERED", new Intent(CONNECTOR + "UNREGISTERED").putExtra("token", third));
        expect(event(2, "kind").equals("unregistered") && Push.find(context, third) == null, "unregistered event " + events());

        command(new NsgoEngine(context), "{\"op\":\"push_unregister\",\"instance\":\"alice\"}");
        expect(!Context.sent.get(Context.sent.size() - 1).getAction().equals(DISTRIBUTOR + "UNREGISTER"), "an ended registration was ended again");
        Build.VERSION.SDK_INT = 30;
        register("io.heckel.ntfy");
        String fourth = last(DISTRIBUTOR + "REGISTER", "io.heckel.ntfy").getStringExtra("token");
        events().clear();
        receive("MESSAGE", new Intent(CONNECTOR + "MESSAGE").putExtra("token", fourth).putExtra("message", "text"));
        expect(!JobScheduler.app().getPendingJob(BackgroundRefreshService.PUSH_JOB_ID).isExpedited(), "Android 11 has no expedited jobs");
        Build.VERSION.SDK_INT = 34;
    }

    private static void gms() throws Exception {
        // Without android.fcm, GMS is no distributor.
        PackageManager.services.add(GmsPush.PACKAGE);
        PackageManager.labels.put(GmsPush.PACKAGE, "microG Services");
        expect(!distributorList().contains(GmsPush.PACKAGE), "GMS offered without android.fcm: " + distributorList());
        Bundle meta = new Bundle();
        meta.putString("dev.oneo.nsgo.push.fcm_sender", "431467647666");
        meta.putString("dev.oneo.nsgo.push.fcm_endpoint", "https://push.example/fcm/");
        PackageManager.applicationMetaData = meta;
        expect(distributorList().contains("{\"id\":\"com.google.android.gms\",\"name\":\"microG Services\"}"), "GMS not offered: " + distributorList());

        events().clear();
        int broadcasts = Context.sent.size();
        register(GmsPush.PACKAGE, "bob");
        Intent asked = Context.services.get(Context.services.size() - 1);
        expect(asked.getAction().equals(C2DM + "REGISTER") && asked.getPackage().equals(GmsPush.PACKAGE) && asked.getStringExtra("sender").equals("431467647666") && asked.extras.get("app") != null, "REGISTER carries " + asked.extras);
        expect(Context.sent.size() == broadcasts, "registering with GMS broadcast to a distributor");
        String token = Push.with(context, GmsPush.PACKAGE).get(0).token;
        answer(asked, new Intent().putExtra("registration_id", "dev:APA91b"));
        expect(events().size() == 1 && event(0, "kind").equals("registered") && event(0, "instance").equals("bob") && event(0, "endpoint").equals("https://push.example/fcm/" + token + "/dev%3AAPA91b"), "endpoint event " + events());
        Handler.drain();
        expect(events().size() == 1, "the timeout after an answer reached the app");

        // A message that carries the token reaches the app, and others are dropped.
        gmsReceive(new Intent(C2DM + "RECEIVE").putExtra("t", token).putExtra("m", "{\"n\":1}"));
        expect(events().size() == 2 && event(1, "kind").equals("message") && new String(events().get(1).getIntent().getByteArrayExtra("message"), StandardCharsets.UTF_8).equals("{\"n\":1}"), "message event " + events());
        gmsReceive(new Intent(C2DM + "RECEIVE").putExtra("t", "guessed").putExtra("m", "x"));
        gmsReceive(new Intent(C2DM + "RECEIVE").putExtra("m", "x"));
        gmsReceive(new Intent(C2DM + "RECEIVE").putExtra("t", token).putExtra("message_type", "deleted_messages"));
        String unified = Push.with(context, "io.heckel.ntfy").get(0).token;
        gmsReceive(new Intent(C2DM + "RECEIVE").putExtra("t", unified).putExtra("m", "x"));
        expect(events().size() == 2, "a message without a GMS registration's token reached the app: " + events());

        // A new FCM token gives the registration a new endpoint.
        gmsReceive(new Intent(C2DM + "REGISTRATION").putExtra("registration_id", "next"));
        expect(events().size() == 3 && event(2, "kind").equals("registered") && event(2, "endpoint").equals("https://push.example/fcm/" + token + "/next"), "refreshed event " + events());

        // Ending the registration asks nothing of GMS, which keeps the app's one token.
        int started = Context.services.size();
        broadcasts = Context.sent.size();
        command(new NsgoEngine(context), "{\"op\":\"push_unregister\",\"instance\":\"bob\"}");
        expect(Context.services.size() == started && Context.sent.size() == broadcasts && Push.with(context, GmsPush.PACKAGE).isEmpty(), "unregistering reached GMS");

        // GMS that does not answer fails the registration for want of a network, one that refuses for its reason, and the next request takes a new token.
        events().clear();
        register(GmsPush.PACKAGE, "bob");
        String silent = Push.with(context, GmsPush.PACKAGE).get(0).token;
        Handler.drain();
        expect(events().size() == 1 && event(0, "kind").equals("failed") && event(0, "reason").equals("NETWORK") && Push.find(context, silent) == null, "timeout event " + events());
        register(GmsPush.PACKAGE, "bob");
        expect(!Push.with(context, GmsPush.PACKAGE).get(0).token.equals(silent), "a refused token was used again");
        answer(Context.services.get(Context.services.size() - 1), new Intent().putExtra("error", "SERVICE_NOT_AVAILABLE"));
        register(GmsPush.PACKAGE, "bob");
        answer(Context.services.get(Context.services.size() - 1), new Intent().putExtra("error", "AUTHENTICATION_FAILED"));
        Context.failServices = true;
        register(GmsPush.PACKAGE, "bob");
        Context.failServices = false;
        Handler.drain();
        expect(events().size() == 4 && event(1, "reason").equals("NETWORK") && event(2, "reason").equals("INTERNAL_ERROR") && event(3, "reason").equals("INTERNAL_ERROR"), "failure events " + events());
        PackageManager.applicationMetaData = null;
        events().clear();
    }

    private static String distributorList() throws Exception {
        NsgoEngine owner = new NsgoEngine(context);
        command(owner, "{\"op\":\"push_distributors\",\"seq\":1}");
        return new JSONObject(owner.written.get(0)).optString("distributors");
    }

    private static void answer(Intent asked, Intent reply) {
        Message message = new Message();
        message.obj = reply;
        ((Messenger) asked.extras.get("google.messenger")).send(message);
    }

    private static void gmsReceive(Intent intent) {
        new GmsPushReceiver().onReceive(context, intent);
    }

    private static void runs() throws Exception {
        // The events that wait go to one run, in an engine started for them, and those that come during it to the next in the same engine.
        BackgroundRefreshService service = new BackgroundRefreshService();
        JobParameters job = new JobParameters(BackgroundRefreshService.PUSH_JOB_ID);
        job.waiting.add(message("one"));
        job.waiting.add(message("two"));
        expect(service.onStartJob(job), "the push job did not start");
        NsgoEngine engine = NsgoEngine.running();
        JSONObject run = new JSONObject(engine.written.get(0));
        expect(run.optString("kind").equals("push") && run.optString("events").contains("\"message\":\"b25l\"") && run.optString("events").contains("\"message\":\"dHdv\""), "the run carries " + run);
        job.waiting.add(message("three"));
        done(engine, 0, true);
        expect(engine.isAlive() && engine.written.size() == 2 && engine.written.get(1).contains("dGhyZWU="), "the event that came meanwhile: " + engine.written);
        expect(job.running.size() == 1, "the finished events were not completed");
        done(engine, 1, true);
        expect(!engine.isAlive() && job.running.isEmpty() && service.finished.isEmpty(), "the job ended by jobFinished, which loses events: " + service.finished);

        // A failed run's events stay with the job, which the system runs again, a few times.
        service = new BackgroundRefreshService();
        job = new JobParameters(BackgroundRefreshService.PUSH_JOB_ID);
        job.waiting.add(message("again"));
        for (int delivery = 1; delivery <= 5; delivery++) {
            service.onStartJob(job);
            done(NsgoEngine.running(), 0, false);
            expect(service.finished.size() == delivery && service.finished.get(delivery - 1) && job.running.size() == 1, "delivery " + delivery + " ended with " + service.finished);
            job.waiting.add(job.running.remove(0));
        }
        int started = NsgoEngine.started;
        service.onStartJob(job);
        expect(NsgoEngine.started == started && job.running.isEmpty(), "an event the app keeps failing on was delivered again");

        // The system's stop asks for the job again, and what it took back is not completed.
        service = new BackgroundRefreshService();
        job = new JobParameters(BackgroundRefreshService.PUSH_JOB_ID);
        job.waiting.add(message("stopped"));
        service.onStartJob(job);
        engine = NsgoEngine.running();
        job.stopped = true;
        expect(service.onStopJob(new JobParameters(BackgroundRefreshService.PUSH_JOB_ID)), "a stopped push job is not run again");
        done(engine, 0, true);
        expect(!engine.isAlive() && service.finished.isEmpty() && job.running.size() == 1, "a stopped job was finished");

        // A successful push run keeps the headless engine warm briefly for burst pushes without holding JobScheduler open.
        service = new BackgroundRefreshService();
        service.onNetworkChanged(new JobParameters(BackgroundRefreshService.PUSH_JOB_ID));
        job = new JobParameters(BackgroundRefreshService.PUSH_JOB_ID);
        job.waiting.add(message("burst1"));
        int beforeBurst = NsgoEngine.started;
        expect(service.onStartJob(job), "burst1 did not start");
        engine = NsgoEngine.running();
        expect(NsgoEngine.started == beforeBurst + 1, "burst1 did not start headless engine");
        long burstRun1 = new JSONObject(engine.written.get(0)).optLong("run");
        command(engine, "{\"op\":\"done\",\"run\":" + burstRun1 + ",\"ok\":true}");
        Handler.drainImmediate();
        expect(engine.isAlive() && job.running.isEmpty() && service.finished.isEmpty(), "burst1 did not complete work while staying warm");
        // Second burst push arrives during the idle window and reuses the same headless engine.
        job.waiting.add(message("burst2"));
        expect(service.onStartJob(job), "burst2 did not start");
        expect(NsgoEngine.running() == engine && NsgoEngine.started == beforeBurst + 1, "burst2 started a second engine");
        done(engine, 1, true);
        expect(!engine.isAlive() && job.running.isEmpty(), "idle timer did not shut down warm engine");

        // A view arriving during the warm idle window adopts the warm engine and cancels idle shutdown.
        service = new BackgroundRefreshService();
        job = new JobParameters(BackgroundRefreshService.PUSH_JOB_ID);
        job.waiting.add(message("adoptwarm"));
        expect(service.onStartJob(job), "adoptwarm did not start");
        engine = NsgoEngine.running();
        long adoptRun = new JSONObject(engine.written.get(0)).optLong("run");
        command(engine, "{\"op\":\"done\",\"run\":" + adoptRun + ",\"ok\":true}");
        Handler.drainImmediate();
        expect(BackgroundRefreshService.adopt() == engine, "view did not adopt warm headless engine");
        Handler.drain();
        expect(engine.isAlive(), "idle timer destroyed adopted engine");
        engine.destroy();

        // An engine that cannot take the run leaves the events for a later job.
        NsgoEngine.refuseWrites = true;
        service = new BackgroundRefreshService();
        job = new JobParameters(BackgroundRefreshService.PUSH_JOB_ID);
        job.waiting.add(message("unheard"));
        expect(service.onStartJob(job), "returning false drops the job's events");
        Handler.drain();
        NsgoEngine.refuseWrites = false;
        expect(service.finished.equals(List.of(true)) && NsgoEngine.running() == null, "an unheard run ended with " + service.finished);
    }

    private static android.app.job.JobWorkItem message(String text) {
        return new android.app.job.JobWorkItem(new Intent().putExtra("kind", "message").putExtra("instance", "alice").putExtra("message", text.getBytes(StandardCharsets.UTF_8)));
    }

    private static void register(String distributor) {
        register(distributor, "alice");
    }

    private static void register(String distributor, String instance) {
        command(new NsgoEngine(context), "{\"op\":\"push_register\",\"distributor\":\"" + distributor + "\",\"instance\":\"" + instance + "\",\"description\":\"Alice\"}");
    }

    private static void receive(String action, Intent intent) {
        expect(intent.getAction().equals(CONNECTOR + action), action);
        new PushReceiver().onReceive(context, intent);
    }

    private static Intent last(String action, String distributor) {
        Intent intent = Context.sent.get(Context.sent.size() - 1);
        expect(intent.getAction().equals(action) && intent.getPackage().equals(distributor), "sent " + intent.getAction() + " to " + intent.getPackage());
        return intent;
    }

    private static JobScheduler scheduler() { return new JobScheduler().forNamespace(BackgroundRefreshService.NAMESPACE); }

    private static List<android.app.job.JobWorkItem> events() {
        return scheduler().work.computeIfAbsent(BackgroundRefreshService.PUSH_JOB_ID, k -> new ArrayList<>());
    }

    private static String event(int i, String key) { return events().get(i).getIntent().getStringExtra(key); }

    private static void done(NsgoEngine engine, int written, boolean ok) throws Exception {
        long run = new JSONObject(engine.written.get(written)).optLong("run");
        command(engine, "{\"op\":\"done\",\"run\":" + run + ",\"ok\":" + ok + "}");
        Handler.drain();
    }

    private static void command(NsgoEngine owner, String json) {
        BackgroundRefreshService.message(context, owner, json.getBytes(StandardCharsets.UTF_8));
    }

    private static void expect(boolean ok, String what) {
        if (!ok) throw new AssertionError(what);
    }
}
