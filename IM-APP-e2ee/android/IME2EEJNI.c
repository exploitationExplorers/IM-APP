#include <jni.h>
#include <limits.h>
#include "IME2EECore.h"

static jbyteArray copy_buffer(JNIEnv *env, IME2EEBuffer buffer) {
    if (buffer.len > INT_MAX) return NULL;
    jbyteArray array = (*env)->NewByteArray(env, (jsize)buffer.len);
    if (array && buffer.len) {
        (*env)->SetByteArrayRegion(env, array, 0, (jsize)buffer.len, (const jbyte *)buffer.data);
    }
    return array;
}

JNIEXPORT jobjectArray JNICALL
Java_com_im_nativebootstrap_security_NativeMLSBridge_execute(
    JNIEnv *env, jclass type, jbyteArray identity, jbyteArray state, jbyteArray command
) {
    (void)type;
    if (!identity || !state || !command) return NULL;
    const jsize identity_len = (*env)->GetArrayLength(env, identity);
    const jsize state_len = (*env)->GetArrayLength(env, state);
    const jsize command_len = (*env)->GetArrayLength(env, command);
    if (identity_len <= 0 || identity_len > 128 || state_len > 2097152 || command_len > 65536) return NULL;

    jbyte *id_bytes = (*env)->GetByteArrayElements(env, identity, NULL);
    if (!id_bytes) return NULL;
    jbyte *state_bytes = NULL;
    jbyte *command_bytes = NULL;
    jobjectArray result = NULL;
    IME2EEResult output = {0};
    if (state_len) {
        state_bytes = (*env)->GetByteArrayElements(env, state, NULL);
        if (!state_bytes) goto cleanup;
    }
    if (command_len) {
        command_bytes = (*env)->GetByteArrayElements(env, command, NULL);
        if (!command_bytes) goto cleanup;
    }
    if (im_e2ee_execute((const uint8_t *)id_bytes, identity_len,
                        (const uint8_t *)state_bytes, state_len,
                        (const uint8_t *)command_bytes, command_len, &output) != 0) goto cleanup;

    jclass byte_array = (*env)->FindClass(env, "[B");
    if (!byte_array) goto cleanup;
    jbyteArray next_state = copy_buffer(env, output.state);
    if (!next_state || (*env)->ExceptionCheck(env)) goto cleanup;
    jbyteArray reply = copy_buffer(env, output.reply);
    if (!reply || (*env)->ExceptionCheck(env)) goto cleanup;
    result = (*env)->NewObjectArray(env, 2, byte_array, NULL);
    if (!result) goto cleanup;
    (*env)->SetObjectArrayElement(env, result, 0, next_state);
    if ((*env)->ExceptionCheck(env)) goto cleanup;
    (*env)->SetObjectArrayElement(env, result, 1, reply);

cleanup:
    im_e2ee_result_clear(&output);
    if (command_bytes) (*env)->ReleaseByteArrayElements(env, command, command_bytes, JNI_ABORT);
    if (state_bytes) (*env)->ReleaseByteArrayElements(env, state, state_bytes, JNI_ABORT);
    (*env)->ReleaseByteArrayElements(env, identity, id_bytes, JNI_ABORT);
    return result;
}
