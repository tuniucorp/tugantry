#!/usr/bin/env python3
"""创建长期保管的 TuGantry Android 签名秘钥库；已有材料一律不覆盖。"""

from __future__ import annotations

import argparse
import os
from pathlib import Path
import secrets
import subprocess

ROOT = Path(__file__).resolve().parents[2]


def create_keystore(
    directory: Path,
    *,
    filename: str = "tugantry-release.p12",
    alias: str = "tugantry",
    dname: str = "CN=TuGantry Mobile, OU=Open Source, O=TuGantry",
    allow_existing: bool = False,
) -> tuple[Path, Path]:
    directory.mkdir(mode=0o700, parents=True, exist_ok=True)
    key = directory / filename
    password = directory / "password.txt"
    if key.exists() or password.exists():
        if not allow_existing:
            raise FileExistsError("目录已有签名或密码文件，请保留原材料；本脚本不会覆盖。")
        return key, password
    fd = os.open(password, os.O_CREAT | os.O_EXCL | os.O_WRONLY, 0o600)
    with os.fdopen(fd, "w", encoding="utf-8") as output:
        output.write(secrets.token_urlsafe(36) + "\n")
    subprocess.run(
        [
            "keytool",
            "-genkeypair",
            "-noprompt",
            "-storetype",
            "PKCS12",
            "-keystore",
            str(key),
            "-storepass:file",
            str(password),
            "-keypass:file",
            str(password),
            "-alias",
            alias,
            "-keyalg",
            "RSA",
            "-keysize",
            "3072",
            "-validity",
            "36500",
            "-dname",
            dname,
        ],
        check=True,
        stdout=subprocess.DEVNULL,
        stderr=subprocess.PIPE,
    )
    key.chmod(0o600)
    directory.chmod(0o700)
    return key, password


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--directory", type=Path, default=ROOT / ".local-secrets/android-release")
    parser.add_argument("--alias", default="tugantry")
    parser.add_argument("--dname", default="CN=TuGantry Mobile, OU=Open Source, O=TuGantry")
    args = parser.parse_args()
    directory = args.directory.expanduser().resolve()
    if directory == ROOT or (ROOT in directory.parents and ".local-secrets" not in directory.parts):
        parser.error("签名目录必须位于仓库外或已忽略的 .local-secrets 下。")
    try:
        create_keystore(directory, alias=args.alias, dname=args.dname)
    except FileExistsError as exc:
        parser.error(str(exc))
    print("TuGantry Android 签名秘钥已创建于：", directory)
    print("请将整个目录安全备份，后续同包名覆盖升级须继续使用同一签名；切勿提交到 Git。")


if __name__ == "__main__":
    main()
