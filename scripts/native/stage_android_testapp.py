"""准备原生安卓内测更新文件。不上传、不改 nginx、不覆盖线上 app.apk。

手机「检查更新」读 testapp/update.json，不走 uni-app 的 wgt 接口。
/testapp/app.apk 被 nginx 固定 302 到旧 CDN 包，把新包装成 app.apk 上传不会被下载到。
本脚本生成版本化 APK 和 update.json，downloadUrl 指向这个版本化文件。
只把这两个文件上传到 /www/wwwroot/yikeliao.com/testapp/，不要改名，不要上传 index.html。
"""

import argparse
import json
from pathlib import Path
import sys

sys.path.insert(0, str(Path(__file__).resolve().parent))
import prepare_distribution as distribution

PAGE = "https://www.xn--jprz53bj9s.com/testapp/"
CERTIFICATE = "1bd20049f8f9ce120cc7e5a84825e2b54de0592f0423d82ba9c679e117069c3e"


def stage(apk, output, aapt, apksigner, changelog_file, previous_manifest):
    artifact = distribution.inspect_apk(apk, aapt, apksigner, CERTIFICATE)
    changelog = changelog_file.read_text(encoding="utf-8").strip() if changelog_file else "修复问题并优化聊天体验。"
    previous = json.loads(previous_manifest.read_text(encoding="utf-8")) if previous_manifest else None
    manifest = distribution.prepare(apk, artifact, PAGE, output, changelog, previous=previous)
    for extra in ("index.html", "_headers"):
        generated = output / extra
        if generated.exists():
            generated.unlink()
    filename = manifest["downloadUrl"].rsplit("/", 1)[-1]
    if manifest["downloadUrl"] != PAGE + filename or filename == "app.apk":
        raise ValueError("更新清单必须指向版本化 APK，不能指向会被 nginx 302 掉的 app.apk")
    return manifest


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--apk", type=Path, required=True)
    parser.add_argument("--out", type=Path, required=True)
    parser.add_argument("--aapt", type=Path, required=True)
    parser.add_argument("--apksigner", type=Path, required=True)
    parser.add_argument("--changelog-file", type=Path)
    parser.add_argument("--previous-manifest", type=Path)
    args = parser.parse_args()
    manifest = stage(
        args.apk.resolve(strict=True), args.out, args.aapt, args.apksigner,
        args.changelog_file, args.previous_manifest,
    )
    filename = manifest["downloadUrl"].rsplit("/", 1)[-1]
    print(json.dumps({
        "status": "staged_not_uploaded",
        "apk": str((args.out / filename).resolve()),
        "manifest": str((args.out / "update.json").resolve()),
        "publicApk": manifest["downloadUrl"],
        "publicManifest": PAGE + "update.json",
        "versionCode": manifest["versionCode"],
        "versionName": manifest["versionName"],
        "sha256": manifest["sha256"],
        "sizeBytes": manifest["sizeBytes"],
    }, ensure_ascii=False))


if __name__ == "__main__":
    main()
