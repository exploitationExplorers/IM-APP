//! OpenMLS interop probe. Each process represents one disposable test device.
use anyhow::{Context, Result, bail, ensure};
use im_e2ee_core::{Command, Device};
use serde_json::{Value, json};
use std::fs::{self, File, OpenOptions};
use std::io::{self, BufRead, Read, Write};
use std::os::unix::fs::OpenOptionsExt as _;
use std::path::{Path, PathBuf};

const MAX_CONTROL_BYTES: usize = 64 * 1024;
const MAX_TEST_SNAPSHOT_BYTES: u64 = 2 * 1024 * 1024;

fn restore_device(path: &Path, identity: &str) -> Result<Device> {
    let mut bytes = Vec::new();
    File::open(path)?
        .take(MAX_TEST_SNAPSHOT_BYTES + 1)
        .read_to_end(&mut bytes)?;
    Device::restore(identity, &bytes)
}

// These snapshots hold disposable test keys only. App storage requires encryption.
fn save_test_snapshot(path: &Path, device: &Device) -> Result<()> {
    let bytes = device.snapshot()?;
    let temp = path.with_extension("next");
    let mut file = OpenOptions::new()
        .create_new(true)
        .write(true)
        .mode(0o600)
        .open(&temp)?;
    let result = (|| -> Result<()> {
        file.write_all(&bytes)?;
        file.sync_all()?;
        fs::rename(&temp, path)?;
        Ok(())
    })();
    if result.is_err()
        && let Err(error) = fs::remove_file(&temp)
    {
        eprintln!("failed to remove test snapshot staging file: {error}");
    }
    result
}

fn reply(output: &mut impl Write, value: Value) -> Result<()> {
    serde_json::to_writer(&mut *output, &value)?;
    output.write_all(b"\n")?;
    output.flush()?;
    Ok(())
}

fn run() -> Result<()> {
    let mut args = std::env::args().skip(1);
    let identity = args.next().context("missing test device identity")?;
    let (mut device, snapshot_path) = match args.next().as_deref() {
        None => (Device::new(&identity)?, None),
        Some("--create-test-snapshot") => {
            let path = PathBuf::from(args.next().context("missing test snapshot path")?);
            ensure!(!path.try_exists()?, "test snapshot already exists");
            (Device::new(&identity)?, Some(path))
        }
        Some("--resume-test-snapshot") => {
            let path = PathBuf::from(args.next().context("missing test snapshot path")?);
            (restore_device(&path, &identity)?, Some(path))
        }
        Some(_) => bail!("invalid test snapshot mode"),
    };
    ensure!(args.next().is_none(), "unexpected test probe argument");
    if let Some(path) = &snapshot_path {
        save_test_snapshot(path, &device)?;
    }
    let mut output = io::stdout().lock();
    reply(
        &mut output,
        json!({ "key_package": device.public_key_package() }),
    )?;
    for line in io::stdin().lock().lines() {
        let line = line?;
        ensure!(line.len() <= MAX_CONTROL_BYTES, "probe command too large");
        let value: Value = serde_json::from_str(&line).context("invalid probe command")?;
        let result = if value.get("action").and_then(Value::as_str) == Some("reload_group") {
            device = Device::restore(&identity, &device.snapshot()?)?;
            Ok(json!({}))
        } else {
            let command: Command =
                serde_json::from_value(value).context("invalid probe command")?;
            device.apply(command)
        };
        let response = match result {
            Ok(value) => {
                if let Some(path) = &snapshot_path {
                    save_test_snapshot(path, &device)?;
                }
                value
            }
            Err(error) => json!({ "error": error.to_string() }),
        };
        reply(&mut output, response)?;
    }
    Ok(())
}

fn main() {
    if let Err(error) = run() {
        eprintln!("{error}");
        std::process::exit(1);
    }
}
