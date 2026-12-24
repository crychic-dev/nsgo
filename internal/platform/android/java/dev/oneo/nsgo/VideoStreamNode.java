package dev.oneo.nsgo;

import android.content.Context;
import android.graphics.Matrix;
import android.graphics.SurfaceTexture;
import android.media.MediaCodec;
import android.media.MediaFormat;
import android.os.Handler;
import android.os.HandlerThread;
import android.view.Surface;
import android.view.TextureView;

import java.io.ByteArrayInputStream;
import java.io.ByteArrayOutputStream;
import java.io.DataInputStream;
import java.io.DataOutputStream;
import java.io.IOException;
import java.nio.ByteBuffer;
import java.util.ArrayDeque;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;

/**
 * Decodes compressed video packets sent from Go via Protocol.EXT_VIDEO_STREAM directly into
 * a TextureView SurfaceTexture using android.media.MediaCodec on a dedicated background
 * decode thread (zero pixel copy, API 28+, no JNI). Go drives presentation timing via
 * VS_OP_PRESENT and flow control runs over epoch-tagged packet credits.
 */
final class VideoStreamNode extends TextureView implements TextureView.SurfaceTextureListener {
    static final int INITIAL_CREDITS = 16;
    private static final long PUMP_DELAY_MS = 4;
    private static final long SHUTDOWN_WAIT_MS = 500;

    interface Reporter {
        void send(byte[] payload);
    }

    /** Active views indexed by (surfaceId, viewId) so EXT_VIDEO_STREAM bypasses the UI thread. */
    private static final ConcurrentHashMap<Long, VideoStreamNode> activeViews = new ConcurrentHashMap<>();

    private static long viewKey(int surfaceId, int viewId) {
        return (((long) surfaceId) << 32) | (viewId & 0xffffffffL);
    }

    /** Routes a binary Protocol.EXT_VIDEO_STREAM payload (starting after the ext kind byte) directly to its decode thread. */
    static boolean dispatch(int surfaceId, int viewId, byte[] payload) {
        VideoStreamNode view = activeViews.get(viewKey(surfaceId, viewId));
        if (view == null) return false;
        view.enqueueWireMessage(payload);
        return true;
    }

    private static final class DecoderConfig {
        final String mime;
        final int width;
        final int height;
        final byte[][] csd;

        DecoderConfig(String mime, int width, int height, byte[][] csd) {
            this.mime = mime;
            this.width = width;
            this.height = height;
            this.csd = csd;
        }

        MediaFormat toMediaFormat() {
            MediaFormat format = MediaFormat.createVideoFormat(mime, width, height);
            if (csd != null) {
                for (int i = 0; i < csd.length; i++) {
                    if (csd[i] != null && csd[i].length > 0) {
                        format.setByteBuffer("csd-" + i, ByteBuffer.wrap(csd[i]));
                    }
                }
            }
            return format;
        }
    }

    private static final class PendingPacket {
        final int epoch;
        final long ptsUs;
        final int flags;
        final byte[] data;

        PendingPacket(int epoch, long ptsUs, int flags, byte[] data) {
            this.epoch = epoch;
            this.ptsUs = ptsUs;
            this.flags = flags;
            this.data = data;
        }
    }

    private static final class DecodedFrame {
        final int index;
        final long ptsUs;

        DecodedFrame(int index, long ptsUs) {
            this.index = index;
            this.ptsUs = ptsUs;
        }
    }

    private final Handler ui;
    private final int surfaceId;
    private final int viewId;
    private final Reporter reporter;

    private final Object threadLock = new Object();
    private HandlerThread decodeThread;
    private Handler decodeHandler;
    private volatile boolean disposed;

    // UI-thread display state.
    private int resizeMode = Protocol.RESIZE_CONTAIN;
    private int videoWidth;
    private int videoHeight;

    // Decode-thread exclusive state.
    private Surface surface;
    private MediaCodec codec;
    private boolean codecStarted;
    private DecoderConfig currentConfig;
    private int currentEpoch;
    private boolean awaitingKeyframe;
    private boolean hasMediaTime;
    private long latestMediaTimeUs;
    private boolean pumpScheduled;
    private final ArrayDeque<PendingPacket> inputQueue = new ArrayDeque<>();
    private final ArrayDeque<DecodedFrame> outputQueue = new ArrayDeque<>();
    private final MediaCodec.BufferInfo bufferInfo = new MediaCodec.BufferInfo();
    private final Runnable pumpTask = new Runnable() {
        @Override
        public void run() {
            pumpScheduled = false;
            pump();
        }
    };

    VideoStreamNode(Context context, Handler ui, int surfaceId, int viewId, Reporter reporter) {
        super(context);
        this.ui = ui;
        this.surfaceId = surfaceId;
        this.viewId = viewId;
        this.reporter = reporter;
        setSurfaceTextureListener(this);
        activeViews.put(viewKey(surfaceId, viewId), this);
    }

    private Handler ensureDecodeHandler() {
        synchronized (threadLock) {
            if (disposed) return null;
            if (decodeHandler == null) {
                decodeThread = new HandlerThread("nsgo-video-stream-" + viewId);
                decodeThread.start();
                decodeHandler = new Handler(decodeThread.getLooper());
            }
            return decodeHandler;
        }
    }

    private Handler currentDecodeHandler() {
        synchronized (threadLock) {
            return decodeHandler;
        }
    }

    void setResizeMode(int mode) {
        if (mode != this.resizeMode) {
            this.resizeMode = mode;
            fit();
        }
    }

    private void updateVideoSize(int width, int height) {
        if (width <= 0 || height <= 0) return;
        ui.post(() -> {
            if (disposed) return;
            if (videoWidth != width || videoHeight != height) {
                videoWidth = width;
                videoHeight = height;
                fit();
            }
        });
    }

    /** Scales the picture inside the view by its resize mode, matching VideoNode.fit. */
    private void fit() {
        int w = getWidth(), h = getHeight();
        if (w == 0 || h == 0 || videoWidth == 0 || videoHeight == 0) return;
        Matrix m = new Matrix();
        if (resizeMode != Protocol.RESIZE_STRETCH) {
            float sx = (float) videoWidth / w, sy = (float) videoHeight / h;
            float s = resizeMode == Protocol.RESIZE_COVER
                    ? Math.max((float) w / videoWidth, (float) h / videoHeight)
                    : Math.min((float) w / videoWidth, (float) h / videoHeight);
            m.setScale(sx * s, sy * s, w / 2f, h / 2f);
        }
        setTransform(m);
        invalidate();
    }

    @Override
    protected void onSizeChanged(int w, int h, int oldw, int oldh) {
        super.onSizeChanged(w, h, oldw, oldh);
        fit();
    }

    private void enqueueWireMessage(byte[] payload) {
        Handler h = ensureDecodeHandler();
        if (h == null) return;
        h.post(() -> handleWireMessage(payload));
    }

    private void handleWireMessage(byte[] payload) {
        if (disposed) return;
        try (DataInputStream in = new DataInputStream(new ByteArrayInputStream(payload))) {
            // Skip surfaceId and viewId already read by the router.
            in.readInt();
            in.readInt();
            int op = in.readUnsignedByte();
            switch (op) {
                case Protocol.VS_OP_CONFIGURE: {
                    int reqId = in.readInt();
                    int epoch = in.readInt();
                    int codecKind = in.readUnsignedByte();
                    int width = in.readInt();
                    int height = in.readInt();
                    int csdCount = in.readInt();
                    byte[][] csd = csdCount > 0 ? new byte[csdCount][] : null;
                    for (int i = 0; i < csdCount; i++) {
                        int len = in.readInt();
                        byte[] buf = new byte[len];
                        in.readFully(buf);
                        csd[i] = buf;
                    }
                    onConfigure(reqId, epoch, codecKind, width, height, csd);
                    break;
                }
                case Protocol.VS_OP_PACKET: {
                    int epoch = in.readInt();
                    long ptsUs = in.readLong();
                    int flags = in.readUnsignedByte();
                    int len = in.readInt();
                    byte[] data = new byte[len];
                    in.readFully(data);
                    onPacket(epoch, ptsUs, flags, data);
                    break;
                }
                case Protocol.VS_OP_PRESENT: {
                    int epoch = in.readInt();
                    long mediaTimeUs = in.readLong();
                    onPresent(epoch, mediaTimeUs);
                    break;
                }
                case Protocol.VS_OP_FLUSH: {
                    int epoch = in.readInt();
                    onFlush(epoch);
                    break;
                }
                case Protocol.VS_OP_CLOSE:
                    onClose();
                    break;
                default:
                    break;
            }
        } catch (IOException e) {
            reportError(currentEpoch, "wire decode error: " + e.getMessage());
        }
    }

    private static String mimeForCodec(int codecKind) {
        switch (codecKind) {
            case Protocol.VS_CODEC_H264:
                return MediaFormat.MIMETYPE_VIDEO_AVC;
            case Protocol.VS_CODEC_HEVC:
                return MediaFormat.MIMETYPE_VIDEO_HEVC;
            case Protocol.VS_CODEC_VP8:
                return MediaFormat.MIMETYPE_VIDEO_VP8;
            case Protocol.VS_CODEC_VP9:
                return MediaFormat.MIMETYPE_VIDEO_VP9;
            case Protocol.VS_CODEC_AV1:
                return "video/av01";
            default:
                return null;
        }
    }

    private void onConfigure(int reqId, int epoch, int codecKind, int width, int height, byte[][] csd) {
        releaseCodec();
        cancelPump();
        inputQueue.clear();
        outputQueue.clear();
        currentEpoch = epoch;
        hasMediaTime = false;
        awaitingKeyframe = false;
        currentConfig = null;

        String mime = mimeForCodec(codecKind);
        if (mime == null) {
            reportConfigured(reqId, epoch, 0, "unsupported codec " + codecKind);
            return;
        }
        if (width <= 0 || height <= 0) {
            reportConfigured(reqId, epoch, 0, "invalid video dimensions " + width + "x" + height);
            return;
        }
        DecoderConfig cfg = new DecoderConfig(mime, width, height, csd);
        updateVideoSize(width, height);

        if (surface != null && surface.isValid()) {
            String err = startCodecWithSurface(cfg, surface);
            if (err != null) {
                reportConfigured(reqId, epoch, 0, err);
                return;
            }
            currentConfig = cfg;
            reportConfigured(reqId, epoch, INITIAL_CREDITS, "");
            return;
        }

        // SurfaceTexture is not yet available: probe codec instantiation so unsupported codecs
        // fail synchronously and Go can fall back, then defer configure until surface availability.
        MediaCodec probe = null;
        try {
            probe = MediaCodec.createDecoderByType(mime);
        } catch (IOException | RuntimeException e) {
            reportConfigured(reqId, epoch, 0, describeError(e));
            return;
        } finally {
            if (probe != null) {
                try {
                    probe.release();
                } catch (RuntimeException ignored) {
                }
            }
        }
        currentConfig = cfg;
        reportConfigured(reqId, epoch, INITIAL_CREDITS, "");
    }

    private String startCodecWithSurface(DecoderConfig cfg, Surface targetSurface) {
        MediaCodec c = null;
        try {
            c = MediaCodec.createDecoderByType(cfg.mime);
            c.configure(cfg.toMediaFormat(), targetSurface, null, 0);
            c.start();
            this.codec = c;
            this.codecStarted = true;
            return null;
        } catch (IOException | RuntimeException e) {
            if (c != null) {
                try {
                    c.release();
                } catch (RuntimeException ignored) {
                }
            }
            return describeError(e);
        }
    }

    private void onPacket(int epoch, long ptsUs, int flags, byte[] data) {
        if (epoch != currentEpoch || currentConfig == null) return;
        inputQueue.addLast(new PendingPacket(epoch, ptsUs, flags, data));
        pump();
    }

    private void onPresent(int epoch, long mediaTimeUs) {
        if (epoch != currentEpoch) return;
        latestMediaTimeUs = mediaTimeUs;
        hasMediaTime = true;
        releaseDueOutputs();
        pump();
    }

    private void onFlush(int newEpoch) {
        currentEpoch = newEpoch;
        cancelPump();
        inputQueue.clear();
        outputQueue.clear();
        hasMediaTime = false;
        awaitingKeyframe = true;
        if (codec != null && codecStarted) {
            try {
                codec.flush();
            } catch (RuntimeException e) {
                releaseCodec();
                reportError(newEpoch, "flush failed: " + describeError(e));
            }
        }
    }

    private void onClose() {
        currentConfig = null;
        cancelPump();
        inputQueue.clear();
        outputQueue.clear();
        hasMediaTime = false;
        awaitingKeyframe = false;
        releaseCodec();
    }

    private void pump() {
        if (disposed || codec == null || !codecStarted) return;
        int creditsReturned = 0;
        boolean fedAny = false;
        try {
            while (!inputQueue.isEmpty()) {
                PendingPacket pkt = inputQueue.peekFirst();
                if (pkt.epoch != currentEpoch) {
                    inputQueue.pollFirst();
                    continue;
                }
                boolean isKeyframe = (pkt.flags & Protocol.VS_PACKET_KEYFRAME) != 0;
                if (awaitingKeyframe && !isKeyframe) {
                    inputQueue.pollFirst();
                    creditsReturned++;
                    continue;
                }
                int inIdx = codec.dequeueInputBuffer(0);
                if (inIdx < 0) break;
                inputQueue.pollFirst();
                ByteBuffer inBuf = codec.getInputBuffer(inIdx);
                if (inBuf == null || pkt.data.length > inBuf.capacity()) {
                    codec.queueInputBuffer(inIdx, 0, 0, pkt.ptsUs, 0);
                    creditsReturned++;
                    reportError(currentEpoch, "packet size " + pkt.data.length + " exceeds decoder input buffer");
                    releaseCodec();
                    return;
                }
                inBuf.clear();
                inBuf.put(pkt.data);
                int codecFlags = isKeyframe ? MediaCodec.BUFFER_FLAG_KEY_FRAME : 0;
                codec.queueInputBuffer(inIdx, 0, pkt.data.length, pkt.ptsUs, codecFlags);
                awaitingKeyframe = false;
                creditsReturned++;
                fedAny = true;
            }

            for (;;) {
                int outIdx = codec.dequeueOutputBuffer(bufferInfo, 0);
                if (outIdx >= 0) {
                    if ((bufferInfo.flags & MediaCodec.BUFFER_FLAG_CODEC_CONFIG) != 0) {
                        codec.releaseOutputBuffer(outIdx, false);
                    } else {
                        outputQueue.addLast(new DecodedFrame(outIdx, bufferInfo.presentationTimeUs));
                    }
                } else if (outIdx == MediaCodec.INFO_OUTPUT_FORMAT_CHANGED) {
                    applyOutputFormat(codec.getOutputFormat());
                } else {
                    break;
                }
            }

            releaseDueOutputs();
        } catch (RuntimeException e) {
            releaseCodec();
            reportError(currentEpoch, "decode failed: " + describeError(e));
        }

        if (creditsReturned > 0) {
            reportCredit(currentEpoch, creditsReturned);
        }
        if (codec != null && codecStarted && (!inputQueue.isEmpty() || (fedAny && hasMediaTime))) {
            schedulePump();
        }
    }

    private void releaseDueOutputs() {
        if (codec == null || !codecStarted || !hasMediaTime || outputQueue.isEmpty()) return;
        int due = 0;
        for (DecodedFrame f : outputQueue) {
            if (f.ptsUs <= latestMediaTimeUs) {
                due++;
            } else {
                break;
            }
        }
        if (due == 0) return;
        for (int i = 0; i < due; i++) {
            DecodedFrame f = outputQueue.pollFirst();
            boolean render = (i == due - 1);
            codec.releaseOutputBuffer(f.index, render);
        }
    }

    private void applyOutputFormat(MediaFormat fmt) {
        if (fmt == null) return;
        int w = fmt.containsKey(MediaFormat.KEY_WIDTH) ? fmt.getInteger(MediaFormat.KEY_WIDTH) : 0;
        int h = fmt.containsKey(MediaFormat.KEY_HEIGHT) ? fmt.getInteger(MediaFormat.KEY_HEIGHT) : 0;
        if (fmt.containsKey("crop-left") && fmt.containsKey("crop-right")) {
            w = fmt.getInteger("crop-right") - fmt.getInteger("crop-left") + 1;
        }
        if (fmt.containsKey("crop-top") && fmt.containsKey("crop-bottom")) {
            h = fmt.getInteger("crop-bottom") - fmt.getInteger("crop-top") + 1;
        }
        updateVideoSize(w, h);
    }

    private void schedulePump() {
        Handler h = currentDecodeHandler();
        if (h == null || pumpScheduled) return;
        pumpScheduled = true;
        h.postDelayed(pumpTask, PUMP_DELAY_MS);
    }

    private void cancelPump() {
        Handler h = currentDecodeHandler();
        if (h != null) h.removeCallbacks(pumpTask);
        pumpScheduled = false;
    }

    private void releaseCodec() {
        outputQueue.clear();
        MediaCodec c = codec;
        boolean started = codecStarted;
        codec = null;
        codecStarted = false;
        if (c != null) {
            if (started) {
                try {
                    c.stop();
                } catch (RuntimeException ignored) {
                }
            }
            try {
                c.release();
            } catch (RuntimeException ignored) {
            }
        }
    }

    private void releaseSurface() {
        if (surface != null) {
            surface.release();
            surface = null;
        }
    }

    private void runOnDecodeSync(Runnable task) {
        Handler h = currentDecodeHandler();
        if (h == null) {
            task.run();
            return;
        }
        if (Thread.currentThread() == h.getLooper().getThread()) {
            task.run();
            return;
        }
        CountDownLatch latch = new CountDownLatch(1);
        if (h.post(() -> {
            try {
                task.run();
            } finally {
                latch.countDown();
            }
        })) {
            try {
                latch.await(SHUTDOWN_WAIT_MS, TimeUnit.MILLISECONDS);
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
            }
        }
    }

    /** Stops and releases the hardware codec, surface, and decode thread promptly. */
    void destroy() {
        disposed = true;
        activeViews.remove(viewKey(surfaceId, viewId), this);
        runOnDecodeSync(() -> {
            currentConfig = null;
            cancelPump();
            inputQueue.clear();
            releaseCodec();
            releaseSurface();
        });
        HandlerThread thread;
        synchronized (threadLock) {
            thread = decodeThread;
            decodeThread = null;
            decodeHandler = null;
        }
        if (thread != null) {
            thread.quitSafely();
        }
    }

    // TextureView.SurfaceTextureListener

    @Override
    public void onSurfaceTextureAvailable(SurfaceTexture st, int width, int height) {
        if (disposed) return;
        Surface newSurface = new Surface(st);
        Handler h = ensureDecodeHandler();
        if (h == null) {
            newSurface.release();
            return;
        }
        h.post(() -> {
            if (disposed) {
                newSurface.release();
                return;
            }
            releaseSurface();
            surface = newSurface;
            if (currentConfig != null && codec == null) {
                String err = startCodecWithSurface(currentConfig, surface);
                if (err != null) {
                    reportError(currentEpoch, err);
                } else {
                    pump();
                }
            }
        });
        fit();
    }

    @Override
    public void onSurfaceTextureSizeChanged(SurfaceTexture st, int width, int height) {
        fit();
    }

    @Override
    public boolean onSurfaceTextureDestroyed(SurfaceTexture st) {
        // Stop MediaCodec synchronously before returning true so the codec never renders
        // into a released BufferQueue; keep currentConfig so recreation restarts cleanly.
        runOnDecodeSync(() -> {
            cancelPump();
            releaseCodec();
            releaseSurface();
            awaitingKeyframe = true;
        });
        return true;
    }

    @Override
    public void onSurfaceTextureUpdated(SurfaceTexture st) {
    }

    // Wire reports back to Go (Protocol.VIDEO_STREAM_REPORT).

    private void reportConfigured(int reqId, int epoch, int initialCredits, String error) {
        ByteArrayOutputStream bytes = new ByteArrayOutputStream(64);
        DataOutputStream out = new DataOutputStream(bytes);
        try {
            out.writeInt(surfaceId);
            out.writeInt(viewId);
            out.writeByte(Protocol.VS_REP_CONFIGURED);
            out.writeInt(reqId);
            out.writeInt(epoch);
            out.writeInt(initialCredits);
            Protocol.writeString(out, error == null ? "" : error);
        } catch (IOException impossible) {
            throw new AssertionError(impossible);
        }
        reporter.send(bytes.toByteArray());
    }

    private void reportCredit(int epoch, int count) {
        ByteArrayOutputStream bytes = new ByteArrayOutputStream(20);
        DataOutputStream out = new DataOutputStream(bytes);
        try {
            out.writeInt(surfaceId);
            out.writeInt(viewId);
            out.writeByte(Protocol.VS_REP_CREDIT);
            out.writeInt(epoch);
            out.writeInt(count);
        } catch (IOException impossible) {
            throw new AssertionError(impossible);
        }
        reporter.send(bytes.toByteArray());
    }

    private void reportError(int epoch, String message) {
        ByteArrayOutputStream bytes = new ByteArrayOutputStream(64);
        DataOutputStream out = new DataOutputStream(bytes);
        try {
            out.writeInt(surfaceId);
            out.writeInt(viewId);
            out.writeByte(Protocol.VS_REP_ERROR);
            out.writeInt(epoch);
            Protocol.writeString(out, message == null ? "decoder error" : message);
        } catch (IOException impossible) {
            throw new AssertionError(impossible);
        }
        reporter.send(bytes.toByteArray());
    }

    private static String describeError(Throwable e) {
        String msg = e.getMessage();
        return (msg == null || msg.isEmpty()) ? e.getClass().getSimpleName() : msg;
    }
}
