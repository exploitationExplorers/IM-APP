#!/usr/bin/env python3
"""Validate external iOS update URLs before producing a release artifact."""
import os
import sys
from urllib.parse import unquote, urlsplit


def valid_https_url(value, manifest=False):
    value = value.strip()
    try:
        parts = urlsplit(value)
        host = parts.hostname
        port = parts.port  # Reject malformed or out-of-range ports.
        if (parts.scheme.lower() != "https" or not host or "#" in value
                or parts.username is not None or parts.password is not None
                or any(c.isspace() or ord(c) < 32 for c in parts.netloc)):
            return False
        return not manifest or unquote(parts.path).rstrip("/").rsplit("/", 1)[-1] == "update.json"
    except ValueError:
        return False


if __name__ == "__main__":
    if not (valid_https_url(os.environ.get("NATIVE_ENTERPRISE_UPDATE_MANIFEST_URL", ""), manifest=True)
            and valid_https_url(os.environ.get("NATIVE_IOS_DOWNLOAD_PAGE_URL", ""))):
        print("error: External update requires an HTTPS update.json and download page with a host, no credentials or fragment.", file=sys.stderr)
        sys.exit(1)
