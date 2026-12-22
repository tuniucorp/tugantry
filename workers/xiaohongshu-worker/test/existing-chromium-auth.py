"""仅供本地对照：原授权与回收流程，内部现有 Chromium，显式启用沙箱。"""

import importlib.util
import os
import sys
from contextlib import contextmanager
from pathlib import Path

import camoufox.sync_api as camoufox_sync
from playwright.sync_api import sync_playwright

spec = importlib.util.spec_from_file_location(
    "xhs_auth_baseline", "/opt/tugantry/xiaohongshu/xhs-auth-baseline.py"
)
baseline = importlib.util.module_from_spec(spec)
spec.loader.exec_module(baseline)
EXECUTABLE = Path("/ms-playwright/chromium-1232/chrome-linux/chrome")


@contextmanager
def existing_chromium(**_kwargs):
    with sync_playwright() as playwright:
        browser = playwright.chromium.launch(
            executable_path=str(EXECUTABLE),
            headless=True,
            chromium_sandbox=True,
            timeout=30_000,
        )
        try:
            yield browser
        finally:
            browser.close()


def configure_existing_browser():
    if not EXECUTABLE.is_file() or not os.access(EXECUTABLE, os.X_OK):
        raise baseline.qr_login.BrowserQrLoginUnavailable(
            "Existing Chromium browser runtime is unavailable."
        )
    baseline.qr_login._ensure_camoufox_ready = lambda: None
    return camoufox_sync.Camoufox


camoufox_sync.Camoufox = existing_chromium
baseline.configure_camoufox = configure_existing_browser


def __getattr__(name):
    return getattr(baseline, name)


if __name__ == "__main__":
    try:
        baseline.prepare_process_cleanup()
        baseline.preflight() if "--preflight" in sys.argv[1:] else baseline.main()
    except Exception as exc:
        baseline.emit(
            {
                "type": "failed",
                "error": baseline.safe_error(exc),
                "stage": baseline.AUTH_STAGE,
            }
        )
        # 原始错误只供无身份、断网空白页预检；真实登录仅返回安全错误码。
        if "--preflight" in sys.argv[1:]:
            print(str(exc), file=sys.stderr)
        raise SystemExit(1) from None
    finally:
        baseline.reap_children()
