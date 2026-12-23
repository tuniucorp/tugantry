#!/usr/bin/env python3
"""运行 Android 测试与 Lint，构建并签名 TuGantry Android APK 及静态安装页产物。"""

from __future__ import annotations

import argparse
from datetime import datetime, timezone
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
from string import Template
import subprocess
import sys
import tempfile

ANDROID = Path(__file__).resolve().parents[1]
ROOT = ANDROID.parent

sys.path.insert(0, str(ANDROID / "scripts"))
import importlib.util

_spec = importlib.util.spec_from_file_location("create_signing_key", ANDROID / "scripts/create-signing-key.py")
_mod = importlib.util.module_from_spec(_spec)
assert _spec and _spec.loader
_spec.loader.exec_module(_mod)
create_keystore = _mod.create_keystore


def run(command, **kwargs):
    return subprocess.run([str(value) for value in command], check=True, **kwargs)


def find_build_tools(sdk: Path) -> Path:
    preferred = sdk / "build-tools/35.0.0"
    if (preferred / "apksigner").is_file() and (preferred / "zipalign").is_file():
        return preferred
    candidates = sorted((sdk / "build-tools").glob("*"), reverse=True)
    for folder in candidates:
        if (folder / "apksigner").is_file() and (folder / "zipalign").is_file():
            return folder
    raise FileNotFoundError(f"未在 {sdk / 'build-tools'} 下找到包含 apksigner/zipalign 的 build-tools。")


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--signing-directory", type=Path, default=ROOT / ".local-secrets/android-release")
    parser.add_argument("--ad-hoc-ephemeral", action="store_true", help="使用临时一次性密钥签名（仅用于无持久化密钥的开源 CI 构建）。")
    parser.add_argument("--alias", default=os.environ.get("ANDROID_KEY_ALIAS", "tugantry"))
    parser.add_argument("--application-id", default="org.tugantry.app")
    parser.add_argument("--version-name", default="")
    parser.add_argument("--version-code", default="")
    parser.add_argument("--base-path", default="/downloads/android")
    parser.add_argument("--output", type=Path, help="输出目录（默认 android/dist/）。")
    args = parser.parse_args()

    sdk_raw = os.environ.get("ANDROID_HOME") or os.environ.get("ANDROID_SDK_ROOT")
    if not sdk_raw:
        properties = ANDROID / "local.properties"
        if properties.exists():
            sdk_raw = next((line.removeprefix("sdk.dir=").strip() for line in properties.read_text().splitlines() if line.startswith("sdk.dir=")), None)
    if not sdk_raw:
        parser.error("请设置 ANDROID_HOME 或 android/local.properties 的 sdk.dir。")
    tools = find_build_tools(Path(sdk_raw).expanduser())

    config = (ANDROID / "app/build.gradle.kts").read_text(encoding="utf-8")
    default_version_match = re.search(r'gradleProperty\("versionName"\)\.orElse\("([^"]+)"\)', config)
    default_code_match = re.search(r'gradleProperty\("versionCode"\)\.orElse\("(\d+)"\)', config)
    version = args.version_name.strip() or (default_version_match.group(1) if default_version_match else "0.1.0")
    code = int(args.version_code.strip() or (default_code_match.group(1) if default_code_match else "1"))

    gradle_args = [
        ANDROID / "gradlew",
        "--no-daemon",
        f"-PapplicationId={args.application_id}",
        f"-PversionName={version}",
        f"-PversionCode={code}",
        "testDebugUnitTest",
        "lintRelease",
        "assembleRelease",
    ]
    run(gradle_args, cwd=ANDROID)

    output = (args.output or (ANDROID / "dist")).expanduser().resolve()
    output.mkdir(parents=True, exist_ok=True)
    versioned_apk = output / f"TuGantry-Android-{version}.apk"
    stable_apk = output / "tugantry-android.apk"

    with tempfile.TemporaryDirectory(prefix="tugantry-android-") as temporary:
        temp_dir = Path(temporary)
        aligned = temp_dir / "aligned.apk"
        run([tools / "zipalign", "-p", "-f", "4", ANDROID / "app/build/outputs/apk/release/app-release-unsigned.apk", aligned])

        env_keystore = os.environ.get("ANDROID_KEYSTORE_PATH", "").strip()
        env_password = os.environ.get("ANDROID_KEYSTORE_PASSWORD", "")
        if env_keystore:
            signing_mode = "organization_keystore"
            pw_file = temp_dir / "env-pass.txt"
            fd = os.open(pw_file, os.O_CREAT | os.O_EXCL | os.O_WRONLY, 0o600)
            with os.fdopen(fd, "w", encoding="utf-8") as fh:
                fh.write(env_password + "\n")
            run(
                [
                    tools / "apksigner",
                    "sign",
                    "--ks",
                    env_keystore,
                    "--ks-key-alias",
                    args.alias,
                    "--ks-pass",
                    "file:" + str(pw_file),
                    "--out",
                    versioned_apk,
                    aligned,
                ],
                stdin=subprocess.DEVNULL,
            )
        elif args.ad_hoc_ephemeral:
            signing_mode = "ad_hoc_ci"
            adhoc_dir = temp_dir / "adhoc-key"
            key, pw = create_keystore(
                adhoc_dir,
                alias=args.alias,
                dname="CN=TuGantry OSS CI Build, OU=Community, O=TuGantry",
            )
            run(
                [
                    tools / "apksigner",
                    "sign",
                    "--ks",
                    key,
                    "--ks-key-alias",
                    args.alias,
                    "--ks-pass",
                    "file:" + str(pw),
                    "--out",
                    versioned_apk,
                    aligned,
                ],
                stdin=subprocess.DEVNULL,
            )
        else:
            signing = args.signing_directory.expanduser().resolve()
            key, pw = signing / "tugantry-release.p12", signing / "password.txt"
            if not key.is_file() or not pw.is_file():
                parser.error("缺少签名材料，请先运行 android/scripts/create-signing-key.py 或指定 --ad-hoc-ephemeral。")
            if pw.stat().st_mode & 0o077 or key.stat().st_mode & 0o077:
                parser.error("签名及密码文件必须仅当前用户可读写（chmod 600）。")
            if output == signing or signing in output.parents or output in signing.parents:
                parser.error("输出目录不能与签名材料目录重叠。")
            signing_mode = "organization_keystore"
            run(
                [
                    tools / "apksigner",
                    "sign",
                    "--ks",
                    key,
                    "--ks-key-alias",
                    args.alias,
                    "--ks-pass",
                    "file:" + str(pw),
                    "--out",
                    versioned_apk,
                    aligned,
                ],
                stdin=subprocess.DEVNULL,
            )

    verification = run([tools / "apksigner", "verify", "--verbose", "--print-certs", versioned_apk], capture_output=True, text=True).stdout
    (output / "signature.txt").write_text(verification, encoding="utf-8")
    shutil.copyfile(versioned_apk, stable_apk)

    apk_bytes = versioned_apk.read_bytes()
    checksum = hashlib.sha256(apk_bytes).hexdigest()
    (output / f"{versioned_apk.name}.sha256").write_text(f"{checksum}  {versioned_apk.name}\n", encoding="utf-8")
    (output / "SHA256SUMS.txt").write_text(f"{checksum}  {versioned_apk.name}\n", encoding="utf-8")

    try:
        source = run(["git", "rev-parse", "HEAD"], cwd=ROOT, capture_output=True, text=True).stdout.strip()
    except Exception:
        source = "unknown"

    base_path = args.base_path.rstrip("/") or "/downloads/android"
    apk_href = f"{base_path}/{versioned_apk.name}"
    signing_note = (
        "开源 CI 临时签名构建（可直接侧载安装；企业如需固定签名覆盖升级请使用自有密钥重签）"
        if signing_mode == "ad_hoc_ci"
        else "组织自有签名构建"
    )
    manifest = {
        "app": "TuGantry",
        "applicationId": args.application_id,
        "version": version,
        "versionCode": code,
        "minAndroidVersion": "10",
        "apk": versioned_apk.name,
        "androidApkUrl": apk_href,
        "sha256": checksum,
        "sizeBytes": len(apk_bytes),
        "signingMode": signing_mode,
        "sourceCommit": source,
        "builtAt": datetime.now(timezone.utc).isoformat(timespec="seconds"),
        "files": [
            {
                "name": versioned_apk.name,
                "platform": "android",
                "sizeBytes": len(apk_bytes),
                "sha256": checksum,
                "href": apk_href,
            }
        ],
    }
    (output / "manifest.json").write_text(json.dumps(manifest, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    template = Template((ANDROID / "distribution/index.html").read_text(encoding="utf-8"))
    (output / "index.html").write_text(
        template.substitute(
            version=version,
            size=f"{len(apk_bytes) / 1024 / 1024:.2f}",
            sha256=checksum,
            apk_name=versioned_apk.name,
            signing_note=signing_note,
        ),
        encoding="utf-8",
    )
    shutil.copyfile(ANDROID / "app/src/main/res/drawable-nodpi/tugantry_icon.png", output / "icon.png")
    print("TuGantry Android 构建产物已输出至：", output)
    print("APK：", versioned_apk.name)
    print("SHA-256：", checksum)


if __name__ == "__main__":
    main()
