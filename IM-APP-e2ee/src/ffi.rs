use crate::{Command, Device, MAX_STATE_BYTES};
use anyhow::{Context, Result, ensure};
use serde_json::json;
use std::{panic::catch_unwind, ptr, slice};
use zeroize::Zeroize;

const MAX_COMMAND_BYTES: usize = 64 * 1024;

#[repr(C)]
struct Buffer {
    data: *mut u8,
    len: usize,
}

impl Buffer {
    const EMPTY: Self = Self {
        data: ptr::null_mut(),
        len: 0,
    };

    fn from_vec(bytes: Vec<u8>) -> Self {
        let len = bytes.len();
        Self {
            data: Box::into_raw(bytes.into_boxed_slice()).cast(),
            len,
        }
    }

    /// Only call on a buffer created by Rust that has not been released.
    unsafe fn clear(&mut self) {
        if !self.data.is_null() {
            let mut owned =
                unsafe { Box::from_raw(ptr::slice_from_raw_parts_mut(self.data, self.len)) };
            owned.zeroize();
        }
        *self = Self::EMPTY;
    }
}

#[repr(C)]
pub(crate) struct Output {
    state: Buffer,
    reply: Buffer,
}

impl Output {
    const EMPTY: Self = Self {
        state: Buffer::EMPTY,
        reply: Buffer::EMPTY,
    };
}

fn execute(identity: &[u8], state: &[u8], command: &[u8]) -> Result<(Vec<u8>, Vec<u8>)> {
    let identity = std::str::from_utf8(identity).context("invalid MLS device identity")?;
    if state.is_empty() {
        ensure!(command.is_empty(), "initialize MLS state first");
        let device = Device::new(identity)?;
        let reply = serde_json::to_vec(&json!({"key_package": device.public_key_package()}))?;
        return Ok((device.snapshot()?, reply));
    }
    let mut device = Device::restore(identity, state)?;
    let command: Command =
        serde_json::from_slice(command).map_err(|_| anyhow::anyhow!("invalid MLS command"))?;
    let reply = serde_json::to_vec(&device.apply(command)?)?;
    Ok((device.snapshot()?, reply))
}

/// Nonempty input buffers and output must point to valid, nonoverlapping memory.
#[unsafe(no_mangle)]
unsafe extern "C" fn im_e2ee_execute(
    identity: *const u8,
    identity_len: usize,
    state: *const u8,
    state_len: usize,
    command: *const u8,
    command_len: usize,
    output: *mut Output,
) -> i32 {
    if output.is_null() {
        return 1;
    }
    unsafe { output.write(Output::EMPTY) };
    if identity.is_null()
        || identity_len == 0
        || identity_len > 128
        || state_len > MAX_STATE_BYTES
        || (state.is_null() && state_len != 0)
        || command_len > MAX_COMMAND_BYTES
        || (command.is_null() && command_len != 0)
    {
        return 1;
    }
    let result = catch_unwind(|| {
        let identity = unsafe { slice::from_raw_parts(identity, identity_len) };
        let state = if state_len == 0 {
            &[]
        } else {
            unsafe { slice::from_raw_parts(state, state_len) }
        };
        let command = if command_len == 0 {
            &[]
        } else {
            unsafe { slice::from_raw_parts(command, command_len) }
        };
        execute(identity, state, command)
    });
    let out = unsafe { &mut *output };
    match result {
        Ok(Ok((state, reply))) => {
            out.state = Buffer::from_vec(state);
            out.reply = Buffer::from_vec(reply);
            0
        }
        Ok(Err(error)) => {
            if let Ok(reply) = serde_json::to_vec(&json!({ "error": error.to_string() })) {
                out.reply = Buffer::from_vec(reply);
            }
            2
        }
        Err(_) => 3,
    }
}

/// The output must be an initialized result produced by im_e2ee_execute.
#[unsafe(no_mangle)]
unsafe extern "C" fn im_e2ee_result_clear(output: *mut Output) {
    if let Some(out) = unsafe { output.as_mut() } {
        unsafe {
            out.state.clear();
            out.reply.clear();
        }
    }
}
