package android.os;

/** What GMS answers a registration through: the check sends to it as GMS would. */
public final class Messenger implements Parcelable {
    private final Handler target;
    public Messenger(Handler target) { this.target = target; }
    public void send(Message message) { target.dispatchMessage(message); }
}
