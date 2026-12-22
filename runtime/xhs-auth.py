#!/usr/bin/env python3
"""Run Xiaohongshu QR login without exposing QR payloads or cookies in logs."""

from __future__ import annotations

import base64
import binascii
import ctypes
import importlib.util
import json
import os
import re
import signal
import struct
import sys
import time
import zlib
from pathlib import Path
from contextlib import contextmanager
from urllib.parse import urlsplit

import camoufox.pkgman as camoufox_pkgman
import camoufox.sync_api as camoufox_sync
import qrcode
import xhs_cli.qr_login as qr_login
from camoufox.addons import DefaultAddons
from playwright.sync_api import TimeoutError as BrowserTimeout
from xhs_cli.exceptions import IpBlockedError, NeedVerifyError, SignatureError, XhsApiError

ALLOWED_COOKIE_NAMES = {
    "a1",
    "webId",
    "web_session",
    "web_session_sec",
    "id_token",
    "websectiga",
    "sec_poison_id",
    "xsecappid",
    "gid",
    "abRequestId",
    "webBuild",
    "loadts",
}
AUTH_STAGE = "starting"
CAMOUFOX_EXECUTABLE_ENV = "CAMOUFOX_EXECUTABLE"
LOGIN_ENDPOINTS = {
    qr_login.QR_CREATE_ENDPOINT: ("qrcode_create", "POST"),
    qr_login.QR_USERINFO_ENDPOINT: ("qrcode_userinfo", "GET"),
    qr_login.QR_STATUS_ENDPOINT: ("qrcode_status", "GET"),
}
MAX_LOGIN_RESPONSE_BYTES = 64 * 1024
LOGIN_HOSTS = {"www.xiaohongshu.com", "edith.xiaohongshu.com"}


class AuthFailure(Exception):
    def __init__(self, error: str):
        super().__init__(error)
        self.error = error


def upstream_code(value: object) -> int | None:
    if type(value) is int and abs(value) <= 999_999_999:
        return value
    if isinstance(value, str) and re.fullmatch(r"-?[0-9]{1,9}", value):
        return int(value)
    return None


class LoginResponses:
    """Retain only bounded metadata, before CLI 0.6.4 wraps the response."""

    def __init__(self):
        self.diagnostics: dict[str, object] = {}
        self.failure: AuthFailure | None = None
        self.completion_session = False

    def observe(self, response) -> None:
        if self.failure:
            return
        try:
            url = urlsplit(response.url)
        except (TypeError, ValueError):
            return
        if url.scheme != "https" or url.netloc not in {"www.xiaohongshu.com", "edith.xiaohongshu.com"}:
            return
        endpoint, method = LOGIN_ENDPOINTS.get(url.path, (None, None))
        if not endpoint or response.request.method != method:
            return
        metadata: dict[str, object] = {"endpoint": endpoint}
        status = response.status
        if type(status) is int and 100 <= status <= 599:
            metadata["httpStatus"] = status
        payload = None
        try:
            # Never retain or emit the body, headers, URL, or exception message.
            body = response.body()
            if len(body) <= MAX_LOGIN_RESPONSE_BYTES:
                payload = json.loads(body)
        except Exception:
            pass
        # Reading a body can dispatch another Playwright response recursively.
        # Preserve that response's first failure and its matching metadata.
        if self.failure:
            return
        code = upstream_code(payload.get("code")) if isinstance(payload, dict) else None
        if code is not None:
            metadata["upstreamCode"] = code
        self.diagnostics = metadata
        error = ""
        if status in (461, 471):
            error = "verification_required"
        elif code == 300015:
            error = "signature_verification_failed"
        elif code == 300012:
            error = "risk_controlled"
        elif (type(status) is int and status >= 400) or (
            isinstance(payload, dict) and (payload.get("success") is False or ("code" in payload and code != 0))
        ):
            error = "upstream_api_error"
        elif not isinstance(payload, dict):
            error = "upstream_response_invalid"
        elif "success" in payload and type(payload["success"]) is not bool:
            error = "upstream_response_invalid"
        elif endpoint == "qrcode_userinfo":
            data = payload.get("data", payload)
            value = data.get("codeStatus", -1) if isinstance(data, dict) else None
            if upstream_code(value) is None:
                error = "upstream_response_invalid"
        if error:
            self.failure = AuthFailure(error)
        elif endpoint == "qrcode_status":
            data = payload.get("data", payload)
            info = data.get("login_info", {}) if isinstance(data, dict) else {}
            self.completion_session = isinstance(info, dict) and isinstance(info.get("session"), str) and bool(info["session"])

    def check(self) -> None:
        if self.failure:
            raise self.failure


class RecoverableLoginResponses:
    """Only the site's own completion request may resume a challenged session."""

    def __init__(self):
        self.failure = None
        self.diagnostics = {}
        self.verification = None
        self.sequence = 0
        self.qr_sequence = 0
        self.verification_sequence = 0
        self.session_sequence = 0
        self.session = ""
        self.completed = False
        self.success = False
        self.scanned = False
        self.confirmed = False
        self.expires_at = time.time() + 240

    def check(self):
        if self.failure:
            raise self.failure

    def observe(self, response):
        global AUTH_STAGE
        if self.failure or self.completed:
            return
        try:
            url = urlsplit(response.url)
            endpoint, method = LOGIN_ENDPOINTS.get(url.path, (None, None))
            if url.scheme != "https" or url.netloc not in LOGIN_HOSTS or not endpoint or response.request.method != method:
                return
            self.sequence += 1
            sequence = self.sequence
            checked = LoginResponses()
            checked.observe(response)
            # body() can dispatch a newer response. A hard failure always wins.
            if self.failure or self.completed:
                return
            if checked.failure:
                # The VAT failure occurs after QR creation on this endpoint.
                # Other challenges still fail closed; no request is replayed here.
                if checked.failure.error == "verification_required" and endpoint == "qrcode_status" and self.qr_sequence:
                    self.verification_sequence = max(sequence, self.verification_sequence)
                    self.diagnostics = dict(checked.diagnostics)
                    if self.verification is None:
                        self.verification = dict(checked.diagnostics)
                        AUTH_STAGE = "awaiting_verification"
                        emit({"type": "verification", "stage": AUTH_STAGE, "diagnostics": self.metadata()})
                    return
                self.failure = checked.failure
                self.diagnostics = dict(checked.diagnostics)
                return
            body = response.body()
            if self.failure or self.completed:
                return
            if len(body) > MAX_LOGIN_RESPONSE_BYTES:
                raise ValueError()
            payload = json.loads(body)
            data = payload.get("data", payload)
            if not isinstance(data, dict):
                raise ValueError()
            if endpoint == "qrcode_create":
                if self.qr_sequence:
                    raise AuthFailure("qr_expired")
                qr_url = data.get("url")
                if not isinstance(qr_url, str) or not 1 <= len(qr_url) <= 16384:
                    raise ValueError()
                self.qr_sequence = sequence
                display_qr(qr_url)
            elif endpoint == "qrcode_userinfo":
                status = upstream_code(data.get("codeStatus", -1))
                if status == 1 and not self.scanned:
                    self.scanned = True
                    if not self.verification:
                        report_status("Scanned")
                elif status == 2 and not self.confirmed:
                    self.confirmed = True
                    if not self.verification:
                        report_status("Login confirmed")
            elif endpoint == "qrcode_status":
                info = data.get("login_info")
                session = info.get("session") if isinstance(info, dict) else None
                if not isinstance(session, str) or not 1 <= len(session) <= 8192:
                    raise ValueError()
                if sequence > self.session_sequence:
                    self.session, self.session_sequence = session, sequence
        except Exception as exc:
            if not self.failure and not self.completed:
                self.failure = exc if isinstance(exc, AuthFailure) else AuthFailure("upstream_response_invalid")

    def matching_cookies(self, raw):
        if self.failure or not self.qr_sequence or not self.session or self.session_sequence <= max(self.qr_sequence, self.verification_sequence):
            return None
        selected = {}
        for item in raw:
            domain = item.get("domain", "").lstrip(".")
            name, value = item.get("name"), item.get("value")
            if domain not in LOGIN_HOSTS | {"xiaohongshu.com"} or name not in ALLOWED_COOKIE_NAMES:
                continue
            if not isinstance(value, str) or not 1 <= len(value) <= 8192:
                continue
            if name in selected and selected[name] != value:
                return None
            selected[name] = value
        if selected.get("a1") and selected.get("webId") and selected.get("web_session") == self.session:
            return selected
        return None

    def metadata(self):
        return {**self.diagnostics, "verificationSeen": self.verification is not None,
                "recoveredAfterVerification": bool(self.verification and self.success)}


RESPONSES = LoginResponses()


def emit(payload: dict[str, object]) -> None:
    print(json.dumps(payload, ensure_ascii=False, separators=(",", ":")), flush=True)


def display_qr(data: str) -> bool:
    global AUTH_STAGE
    RESPONSES.check()
    encoded = base64.b64encode(qr_png(data)).decode("ascii")
    emit(
        {
            "type": "qr",
            "image": f"data:image/png;base64,{encoded}",
            "expiresAt": time.strftime(
                "%Y-%m-%dT%H:%M:%SZ", time.gmtime(getattr(RESPONSES, "expires_at", time.time() + 240))
            ),
        }
    )
    AUTH_STAGE = "waiting_for_scan"
    return True


def qr_png(data: str, scale: int = 6) -> bytes:
    """Encode a QR matrix as a grayscale PNG without optional Pillow."""
    qr = qrcode.QRCode(border=4)
    qr.add_data(data)
    qr.make(fit=True)
    matrix = qr.get_matrix()
    width = len(matrix) * scale
    scanlines = bytearray()
    for row in matrix:
        expanded = bytes(
            pixel for cell in row for pixel in ([0] if cell else [255]) * scale
        )
        for _ in range(scale):
            scanlines.append(0)
            scanlines.extend(expanded)

    def chunk(kind: bytes, payload: bytes) -> bytes:
        body = kind + payload
        return (
            struct.pack(">I", len(payload))
            + body
            + struct.pack(">I", binascii.crc32(body) & 0xFFFFFFFF)
        )

    header = struct.pack(">IIBBBBB", width, width, 8, 0, 0, 0, 0)
    return (
        b"\x89PNG\r\n\x1a\n"
        + chunk(b"IHDR", header)
        + chunk(b"IDAT", zlib.compress(bytes(scanlines), 9))
        + chunk(b"IEND", b"")
    )


def report_status(message: str) -> None:
    global AUTH_STAGE
    RESPONSES.check()
    if "Scanned" in message:
        AUTH_STAGE = "scanned"
        emit({"type": "scanned"})
    elif "Login confirmed" in message:
        AUTH_STAGE = "confirming_session"
        emit({"type": "confirmed"})


def configure_camoufox():
    """Use only the image-baked browser and never download one at runtime."""
    value = os.environ.get(
        CAMOUFOX_EXECUTABLE_ENV, "/opt/tugantry/xiaohongshu/camoufox/camoufox-bin"
    ).strip()
    executable = Path(value)
    if not value or not executable.is_file() or not os.access(executable, os.X_OK):
        raise qr_login.BrowserQrLoginUnavailable(
            "Camoufox browser runtime is unavailable."
        )

    install_dir = executable.parent
    required = (install_dir / "properties.json", install_dir / "fontconfig")
    if not all(item.exists() for item in required):
        raise qr_login.BrowserQrLoginUnavailable(
            "Camoufox browser assets are incomplete."
        )

    # Camoufox resolves bundled properties and fontconfig through this directory even
    # when Playwright receives an explicit executable path.
    camoufox_pkgman.INSTALL_DIR = install_dir
    qr_login._ensure_camoufox_ready = lambda: None
    original_camoufox = camoufox_sync.Camoufox

    @contextmanager
    def headless_camoufox(*args: object, **kwargs: object):
        kwargs["headless"] = True
        kwargs["executable_path"] = executable
        kwargs["exclude_addons"] = [DefaultAddons.UBO]
        with original_camoufox(*args, **kwargs) as browser:
            yield browser

    return headless_camoufox


def verification_observation(page):
    """Fixed structural metadata only; no DOM text, URLs, images or headers."""
    url = urlsplit(page.url)
    kind = "other"
    if url.scheme == "https" and url.netloc in LOGIN_HOSTS:
        kind = {"/login": "login", "/explore": "explore", "/website-login/error": "error",
                "/browseSearch/notFound": "error", "/web-login/captcha": "verification",
                "/website-login/captcha": "verification"}.get(url.path, "other")
    result = page.evaluate("""() => {
      const count = selector => Array.from(document.querySelectorAll(selector)).slice(0,64).filter(e => {
        const r=e.getBoundingClientRect(); return r.width>0 && r.height>0;
      }).length;
      return {captchaCandidates:count('[id*="captcha"],[class*="captcha"]'),visibleFrames:count('iframe'),captchaSdkReady:typeof window.initCaptcha==='function'};
    }""")
    return {"pageKind": kind, "captchaSdkReady": result.get("captchaSdkReady") is True,
            **{key: min(64, max(0, int(result.get(key, 0)))) for key in ("captchaCandidates", "visibleFrames")}}


def verification_view_module(name="verification_view"):
    path = Path(__file__).with_name(name + ".py")
    if not path.is_file():
        path = Path(__file__).with_name("xiaohongshu") / (name + ".py")
    spec = importlib.util.spec_from_file_location("xhs_" + name, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def browser_qrcode_login(*, timeout_s=240, clock=time.monotonic, observe_verification=False, allow_sms_input=False, input_channel=None):
    global AUTH_STAGE, RESPONSES
    if not 0 < timeout_s <= 240:
        raise ValueError()
    deadline = clock() + timeout_s
    RESPONSES = responses = RecoverableLoginResponses()
    responses.expires_at = time.time() + timeout_s
    next_observation = 0
    view = verification_view_module() if observe_verification else None
    sms_module = verification_view_module("sms_verification") if allow_sms_input and view is not None else None
    sms = sms_module.SMSVerification() if sms_module else None
    sms_checks = sms_module.SMSCheckObserver(emit, responses, qr_login.QR_STATUS_ENDPOINT) if sms_module else None
    dispatch_state = sms_module.SMSDispatchState() if sms_module else None
    def dispatch_event(event):
        dispatch_state.observe(event)
        emit(event)
    sms_dispatch = [sms_module.SMSDispatchObserver(dispatch_event, phase) for phase in ("init", "send")] if sms_module else []
    mailbox = (input_channel or sms_module.InputMailbox(sys.stdin)) if sms_module else None
    next_view, view_sequence = 0, 0
    try:
        camoufox = configure_camoufox()
        with camoufox() as browser:
            try:
                page = browser.new_page()
                if view is not None:
                    page.set_viewport_size({"width": view.WIDTH, "height": view.HEIGHT})
                page.on("response", responses.observe)
                if sms_checks is not None:
                    page.on("request", sms_checks.on_request)
                    page.on("requestfinished", sms_checks.on_finished)
                    page.on("requestfailed", sms_checks.on_failed)
                    for observer in sms_dispatch:
                        page.on("request", observer.on_request)
                        page.on("requestfinished", observer.on_finished)
                        page.on("requestfailed", observer.on_failed)
                page.goto(qr_login.LOGIN_URL, wait_until="domcontentloaded", timeout=max(1, min(20000, int((deadline - clock()) * 1000))))
                AUTH_STAGE = "awaiting_verification" if responses.verification else "confirming_session" if responses.confirmed else "scanned" if responses.scanned else "waiting_for_scan"
                while clock() < deadline:
                    responses.check()
                    selected = responses.matching_cookies(page.context.cookies()) if responses.session else None
                    if selected:
                        responses.success = True
                        AUTH_STAGE = "validating_cookies"
                        return selected
                    if sms is not None:
                        command = mailbox.take()
                        if command is not None:
                            code = command.pop("code", "")
                            delivered = sms.deliver(page, responses, command["challengeId"], code, deadline, clock,
                                                    before_input=lambda: sms_checks.arm(command["challengeId"]),
                                                    can_submit=lambda: dispatch_state.accepted)
                            code = ""
                            if not delivered:
                                sms_checks.finish()
                            emit({"type": "sms_result", "submissionId": command["submissionId"], "state": "delivered" if delivered else "rejected"})
                            command.clear()
                    if responses.verification and clock() >= next_observation:
                        responses.diagnostics.update(verification_observation(page))
                        next_observation = clock() + 1
                        if responses.diagnostics["pageKind"] == "error":
                            raise AuthFailure("verification_required")
                    if view is not None and responses.verification and clock() >= next_view:
                        view_sequence += 1
                        try:
                            challenge = sms.observe(page, responses, clock) if sms is not None else None
                            if sms is not None:
                                emit({"type": "sms_challenge", "challenge": {**challenge, "ready": challenge["ready"] and dispatch_state.accepted} if challenge else None})
                            frame = view.capture_login_observation(page, responses, view_sequence, sms=sms if challenge else None)
                            if frame is not None and clock() < deadline:
                                emit(frame)
                        except Exception:
                            emit({"type": "verification_view", "available": False, "reason": "view_unavailable"})
                        next_view = clock() + 1
                    page.wait_for_timeout(min(100, max(1, (deadline - clock()) * 1000)))
                raise AuthFailure("verification_required" if responses.verification else "cookie_incomplete" if responses.session else "qr_expired")
            finally:
                # Freeze before __exit__, on failures and success alike.
                responses.completed = True
                if sms_checks is not None:
                    sms_checks.close()
                    for observer in sms_dispatch:
                        observer.close(bool(responses.verification))
    finally:
        if mailbox is not None:
            mailbox.close()
        if sms is not None:
            sms.clear()
        if sms_checks is not None:
            sms_checks.close()
            for observer in sms_dispatch:
                observer.close(bool(responses.verification))
        responses.session = ""
        responses.diagnostics = responses.metadata()


def safe_error(exc: Exception) -> str:
    if RESPONSES.failure:
        return RESPONSES.failure.error
    if isinstance(exc, AuthFailure):
        return exc.error
    if isinstance(exc, qr_login.BrowserQrLoginUnavailable):
        return "browser_unavailable"
    if isinstance(exc, NeedVerifyError):
        return "verification_required"
    if isinstance(exc, SignatureError) or (isinstance(exc, XhsApiError) and upstream_code(exc.code) == 300015):
        return "signature_verification_failed"
    if isinstance(exc, IpBlockedError) or (isinstance(exc, XhsApiError) and upstream_code(exc.code) == 300012):
        return "risk_controlled"
    cause = exc
    for _ in range(8):
        if isinstance(cause, BrowserTimeout) and AUTH_STAGE in {"waiting_for_scan", "scanned", "confirming_session", "awaiting_verification"}:
            return "verification_required" if AUTH_STAGE == "awaiting_verification" else "qr_expired"
        cause = cause.__cause__
        if cause is None:
            break
    if AUTH_STAGE in {"checking_browser", "starting_browser"} and not isinstance(exc, XhsApiError):
        return "browser_launch_failed"
    if isinstance(exc, (KeyError, TypeError, ValueError)):
        return "upstream_response_invalid"
    return "upstream_api_error"


def failure_event(exc: Exception) -> dict[str, object]:
    # Use fixed class names rather than type(exc).__name__ or str(exc).
    kind = "unknown"
    for cls in (qr_login.BrowserQrLoginUnavailable, NeedVerifyError, SignatureError, IpBlockedError, XhsApiError, BrowserTimeout, AuthFailure, ValueError, TypeError, KeyError):
        if isinstance(exc, cls):
            kind = cls.__name__
            break
    return {"type": "failed", "error": safe_error(exc), "stage": AUTH_STAGE,
            "diagnostics": {**RESPONSES.diagnostics, "exceptionType": kind}}


def main() -> None:
    global AUTH_STAGE
    AUTH_STAGE = "starting_browser"
    # Own the browser lifetime: CLI 0.6.4 closes it on the first HTTP 471.
    # Only observe website requests; never replay, solve or bypass verification.
    cookies = browser_qrcode_login(observe_verification="--observe-verification" in sys.argv[1:], allow_sms_input="--allow-sms-input" in sys.argv[1:])
    RESPONSES.check()
    AUTH_STAGE = "validating_cookies"
    safe = {
        name: str(value)
        for name, value in cookies.items()
        if name in ALLOWED_COOKIE_NAMES and value
    }
    if not safe.get("a1") or not safe.get("web_session"):
        raise AuthFailure("cookie_incomplete")
    safe["saved_at"] = time.time()
    raw = json.dumps(safe, ensure_ascii=False, separators=(",", ":")).encode("utf-8")
    emit({"type": "authorized", "bundle": base64.b64encode(raw).decode("ascii"),
          "stage": AUTH_STAGE, "diagnostics": RESPONSES.diagnostics})


def preflight() -> None:
    """Launch the exact production browser without contacting Xiaohongshu."""
    global AUTH_STAGE
    AUTH_STAGE = "checking_browser"
    camoufox = configure_camoufox()
    with camoufox() as browser:
        page = browser.new_page()
        page.goto("about:blank")
    emit({"type": "ready"})


def prepare_process_cleanup() -> None:
    """Adopt and reap Playwright grandchildren without changing the sandbox."""
    if sys.platform == "linux":
        # PR_SET_CHILD_SUBREAPER keeps orphaned browser helpers below this
        # authorization process, not below the shared Worker's ordinary CLIs.
        if ctypes.CDLL(None, use_errno=True).prctl(36, 1, 0, 0, 0) != 0:
            raise RuntimeError("browser_process_cleanup_unavailable")

    def terminate(_signum: int, _frame: object) -> None:
        raise SystemExit(1)

    signal.signal(signal.SIGTERM, terminate)


def reap_children() -> None:
    if sys.platform != "linux":
        return
    # A TERM sent after the failure event must not interrupt orphan reaping.
    # The parent still has its independent, bounded KILL deadline.
    signal.signal(signal.SIGTERM, signal.SIG_IGN)
    children = Path(f"/proc/self/task/{os.getpid()}/children")
    deadline = time.monotonic() + 4
    while True:
        try:
            while os.waitpid(-1, os.WNOHANG)[0] > 0:
                pass
        except ChildProcessError:
            return
        try:
            pids = [int(pid) for pid in children.read_text().split()]
        except OSError:
            return
        for pid in pids:
            try:
                os.kill(
                    pid,
                    signal.SIGKILL if time.monotonic() >= deadline else signal.SIGTERM,
                )
            except ProcessLookupError:
                pass
        time.sleep(0.02)


if __name__ == "__main__":
    try:
        prepare_process_cleanup()
        preflight() if "--preflight" in sys.argv[1:] else main()
    except Exception as exc:
        emit(failure_event(exc))
        raise SystemExit(1) from None
    finally:
        reap_children()
