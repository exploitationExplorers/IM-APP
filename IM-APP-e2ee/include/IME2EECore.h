#ifndef IM_E2EE_CORE_H
#define IM_E2EE_CORE_H

#include <stddef.h>
#include <stdint.h>

#ifdef __cplusplus
extern "C" {
#endif

typedef struct {
    uint8_t *data;
    size_t len;
} IME2EEBuffer;

typedef struct {
    IME2EEBuffer state;
    IME2EEBuffer reply;
} IME2EEResult;

/* Returns zero on success. On failure, state is empty and reply may contain a
 * JSON error. State contains private keys and requires encrypted local storage.
 * The caller must persist a successful state before using the reply. */
int32_t im_e2ee_execute(const uint8_t *identity, size_t identity_len,
                        const uint8_t *state, size_t state_len,
                        const uint8_t *command, size_t command_len,
                        IME2EEResult *result);

/* Call once per result, even on failure. Clears the Rust-owned bytes. */
void im_e2ee_result_clear(IME2EEResult *result);

#ifdef __cplusplus
}
#endif

#endif
