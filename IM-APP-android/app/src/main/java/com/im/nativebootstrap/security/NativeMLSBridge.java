package com.im.nativebootstrap.security;

/** Optional native MLS library for internal builds. */
public final class NativeMLSBridge {
    private static volatile boolean loaded;
    private NativeMLSBridge() {}

    public static synchronized boolean available() {
        if (loaded) return true;
        try {
            System.loadLibrary("im_e2ee_jni");
            loaded = true;
            return true;
        } catch (UnsatisfiedLinkError error) {
            return false;
        }
    }

    public static void load() {
        if (!available()) throw new UnsatisfiedLinkError("im_e2ee_jni is not linked in this build");
    }

    static native byte[][] execute(byte[] identity, byte[] state, byte[] command);
}
