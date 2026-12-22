"""仅供本地对照：保留授权与回收流程，改用内部镜像已包含的 Firefox。"""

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
EXECUTABLE = Path("/ms-playwright/firefox-1533/firefox/firefox")


@contextmanager
def existing_firefox(**_kwargs):
    # 不修改 Playwright 默认沙箱行为，不传入容器凭证，不启用在线下载。
    with sync_playwright() as playwright:
        browser = playwright.firefox.launch(
            executable_path=str(EXECUTABLE), headless=True, timeout=30_000
        )
        try:
            yield browser
        finally:
            browser.close()


def configure_existing_browser():
    if not EXECUTABLE.is_file() or not os.access(EXECUTABLE, os.X_OK):
        raise baseline.qr_login.BrowserQrLoginUnavailable(
            "Existing Firefox browser runtime is unavailable."
        )
    baseline.qr_login._ensure_camoufox_ready = lambda: None
    # 允许离线夹具再包裹工厂；不在每次调用时覆盖夹具路由。
    return camoufox_sync.Camoufox


camoufox_sync.Camoufox = existing_firefox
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
        # 只有断网空白页预检允许本地检查原始启动错误；真实登录只返回安全码。
        if "--preflight" in sys.argv[1:]:
            print(str(exc), file=sys.stderr)
        raise SystemExit(1) from None
    finally:
        baseline.reap_children()
