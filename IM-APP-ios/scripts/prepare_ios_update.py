#!/usr/bin/env python3
"""Read the final IPA, then create the iOS-only version manifest for upload."""
import argparse
import json
from pathlib import Path
import plistlib
import tempfile
import zipfile

from validate_ios_update_config import valid_https_url


def prepare(ipa, output, notes):
    with zipfile.ZipFile(ipa) as archive:
        candidates = [name for name in archive.namelist()
                      if name.startswith("Payload/") and name.endswith(".app/Info.plist")
                      and name.count("/") == 2]
        if len(candidates) != 1:
            raise ValueError("IPA must contain exactly one main app Info.plist")
        entry = archive.getinfo(candidates[0])
        if entry.file_size > 1024 * 1024:
            raise ValueError("App Info.plist is too large")
        info = plistlib.loads(archive.read(entry))
    bundle = info.get("CFBundleIdentifier")
    version = info.get("CFBundleShortVersionString")
    build = str(info.get("CFBundleVersion", ""))
    if (not isinstance(bundle, str) or not bundle.strip()
            or not isinstance(version, str) or not version.strip() or len(version.strip()) > 32
            or any(ord(c) < 32 for c in version)
            or not build.isascii() or not build.isdigit() or int(build) <= 0):
        raise ValueError("Final IPA has invalid bundle identifier, version or integer Build")
    if (info.get("NativeDistributionChannel") != "external"
            or not valid_https_url(info.get("NativeEnterpriseUpdateManifestURL", ""), manifest=True)
            or not valid_https_url(info.get("NativeIOSDownloadPageURL", ""))):
        raise ValueError("Final IPA is missing valid external-update configuration; rebuild with archive_external.sh")
    manifest = dict(schemaVersion=1, bundleIdentifier=bundle, build=int(build),
                    version=version.strip(), releaseNotes=notes.strip())
    output.parent.mkdir(parents=True, exist_ok=True)
    with tempfile.NamedTemporaryFile(mode="w", encoding="utf-8", dir=output.parent,
                                     prefix=".update-", suffix=".tmp", delete=False) as file:
        json.dump(manifest, file, ensure_ascii=False, indent=2)
        file.write("\n")
        temporary = Path(file.name)
    try:
        temporary.replace(output)
    finally:
        temporary.unlink(missing_ok=True)
    print(f"Version manifest: {output}")
    print(f"Upload last to: {info['NativeEnterpriseUpdateManifestURL']}")
    print(f"Download page: {info['NativeIOSDownloadPageURL']}")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("ipa", type=Path, help="Final signed IPA that will be uploaded")
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--notes", default="修复问题，优化使用体验")
    args = parser.parse_args()
    try:
        prepare(args.ipa, args.output, args.notes)
    except (OSError, ValueError, zipfile.BadZipFile, plistlib.InvalidFileException) as error:
        parser.exit(1, f"error: {error}\n")
