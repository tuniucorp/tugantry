"""使用镜像内固定 CLI/Playwright 的异常与解析器验证授权适配器。"""

import importlib.util
import json
import os
from pathlib import Path
from types import SimpleNamespace
import unittest

from playwright.sync_api import TimeoutError as BrowserTimeout
from xhs_cli.exceptions import IpBlockedError, NeedVerifyError, SignatureError, XhsApiError

adapter = os.environ.get("XHS_AUTH_ADAPTER") or str(Path(__file__).parents[3] / "runtime/xhs-auth.py")
spec = importlib.util.spec_from_file_location("xhs_auth", adapter)
auth = importlib.util.module_from_spec(spec)
spec.loader.exec_module(auth)


class Response:
    def __init__(self, status=200, payload=None, endpoint=None, host="www.xiaohongshu.com", method=None):
        self.status = status
        self.url = f"https://{host}{endpoint or auth.qr_login.QR_STATUS_ENDPOINT}?secret=must-not-escape"
        self.payload = payload if payload is not None else {"code": 0, "data": {}}
        self.request = SimpleNamespace(method=method or ("POST" if endpoint == auth.qr_login.QR_CREATE_ENDPOINT else "GET"))
        self.headers = {"verifytype": "secret-type", "verifyuuid": "secret-uuid"}

    def body(self):
        return json.dumps(self.payload).encode()

    def text(self):
        return self.body().decode()

    def json(self):
        return self.payload


class AuthErrorsTest(unittest.TestCase):
    def setUp(self):
        auth.AUTH_STAGE = "confirming_session"
        auth.RESPONSES = auth.LoginResponses()

    def test_typed_errors_do_not_depend_on_messages(self):
        for error, expected in [
            (SignatureError(), "signature_verification_failed"),
            (NeedVerifyError("secret-type", "secret-uuid"), "verification_required"),
            (IpBlockedError(), "risk_controlled"),
            (XhsApiError("Signature verification failed"), "upstream_api_error"),
            (RuntimeError("captcha verification risk security 461 471"), "upstream_api_error"),
            (ValueError("secret body"), "upstream_response_invalid"),
        ]:
            with self.subTest(expected=expected, type=type(error).__name__):
                self.assertEqual(auth.safe_error(error), expected)
                self.assertNotIn("secret", json.dumps(auth.failure_event(error)))

    def test_actual_cli_http_wrapper_no_longer_loses_signature_code(self):
        response = Response(400, {"code": 300015, "message": "Signature verification failed; secret-cookie"})
        # 固定 CLI 0.6.4 把 HTTP 400 包成无 code 的通用异常。
        with self.assertRaises(XhsApiError) as raised:
            auth.qr_login._raise_for_browser_response(response)
        self.assertIsNone(raised.exception.code)
        auth.RESPONSES.observe(response)
        self.assertEqual(auth.safe_error(raised.exception), "signature_verification_failed")
        self.assertEqual(auth.failure_event(raised.exception)["diagnostics"], {
            "endpoint": "qrcode_status", "httpStatus": 400,
            "upstreamCode": 300015, "exceptionType": "XhsApiError",
        })

    def test_http_status_and_business_errors_for_all_login_endpoints(self):
        for endpoint in [auth.qr_login.QR_CREATE_ENDPOINT, auth.qr_login.QR_USERINFO_ENDPOINT, auth.qr_login.QR_STATUS_ENDPOINT]:
            for status, payload, expected in [
                (461, {}, "verification_required"),
                (471, {}, "verification_required"),
                (400, {"code": 300015}, "signature_verification_failed"),
                (200, {"code": "300015", "success": False}, "signature_verification_failed"),
                (200, {"code": 300012}, "risk_controlled"),
                (200, {"success": False, "code": 12345}, "upstream_api_error"),
                (200, {"success": False, "data": {"login_info": {"session": "must-not-persist"}}}, "upstream_api_error"),
                (500, {"message": "verification"}, "upstream_api_error"),
            ]:
                with self.subTest(endpoint=endpoint, status=status, expected=expected):
                    auth.RESPONSES = auth.LoginResponses()
                    auth.RESPONSES.observe(Response(status, payload, endpoint))
                    self.assertEqual(auth.safe_error(RuntimeError("wrapped")), expected)
                    with self.assertRaises(auth.AuthFailure):
                        auth.RESPONSES.check()

    def test_untrusted_urls_and_unrecognized_messages_cannot_trigger_verification(self):
        for host, endpoint in [("www.xiaohongshu.com.evil.invalid", None), ("evil.invalid", None), ("www.xiaohongshu.com", "/unrelated/api")]:
            auth.RESPONSES.observe(Response(461, endpoint=endpoint, host=host))
            self.assertEqual(auth.safe_error(RuntimeError("verification 461")), "upstream_api_error")
            self.assertEqual(auth.failure_event(RuntimeError())["diagnostics"], {"exceptionType": "unknown"})

    def test_invalid_or_oversized_body_and_sensitive_metadata(self):
        for payload in [[], "secret", {"code": "secret-cookie", "success": False}, {"data": "secret" * 20000}]:
            auth.RESPONSES = auth.LoginResponses()
            auth.RESPONSES.observe(Response(payload=payload))
            event = auth.failure_event(RuntimeError("secret-cookie verification"))
            self.assertNotIn("secret", json.dumps(event))
            self.assertNotIn("verifyuuid", json.dumps(event))
            self.assertNotIn("url", event["diagnostics"])
            self.assertNotIn("upstreamCode", event["diagnostics"])
        self.assertEqual(auth.safe_error(RuntimeError()), "upstream_response_invalid")

    def test_first_failure_survives_later_success_and_wrapping(self):
        auth.RESPONSES.observe(Response(471))
        auth.RESPONSES.observe(Response())
        self.assertEqual(auth.safe_error(SignatureError()), "verification_required")
        self.assertEqual(auth.failure_event(SignatureError())["diagnostics"]["httpStatus"], 471)

    def test_body_reads_cannot_overwrite_a_reentrant_failure(self):
        outer = Response()
        original_body = outer.body

        def body_with_response_dispatch():
            auth.RESPONSES.observe(Response(471, endpoint=auth.qr_login.QR_USERINFO_ENDPOINT))
            return original_body()

        outer.body = body_with_response_dispatch
        auth.RESPONSES.observe(outer)
        self.assertEqual(auth.safe_error(RuntimeError()), "verification_required")
        self.assertEqual(auth.RESPONSES.diagnostics, {"endpoint": "qrcode_userinfo", "httpStatus": 471, "upstreamCode": 0})

    def test_options_and_wrong_methods_are_not_login_responses(self):
        for endpoint in [auth.qr_login.QR_CREATE_ENDPOINT, auth.qr_login.QR_USERINFO_ENDPOINT, auth.qr_login.QR_STATUS_ENDPOINT]:
            for method in ["OPTIONS", "DELETE", "HEAD"]:
                auth.RESPONSES.observe(Response(461, endpoint=endpoint, method=method))
                self.assertIsNone(auth.RESPONSES.failure)
                self.assertEqual(auth.RESPONSES.diagnostics, {})

    def test_malformed_poll_status_and_success_flags_fail_closed(self):
        for payload in [{"codeStatus": "private-invalid"}, {"data": []}, {"codeStatus": True}, {"success": "false", "data": {"codeStatus": 2}}]:
            auth.RESPONSES = auth.LoginResponses()
            auth.RESPONSES.observe(Response(payload=payload, endpoint=auth.qr_login.QR_USERINFO_ENDPOINT))
            self.assertEqual(auth.safe_error(RuntimeError()), "upstream_response_invalid")

    def test_timeout_and_cookie_failures_are_explicit(self):
        wrapped = XhsApiError("arbitrary renamed message")
        wrapped.__cause__ = BrowserTimeout("secret request")
        self.assertEqual(auth.safe_error(wrapped), "qr_expired")
        self.assertEqual(auth.safe_error(auth.AuthFailure("cookie_incomplete")), "cookie_incomplete")
        self.assertEqual(auth.safe_error(XhsApiError("incomplete missing cookies")), "upstream_api_error")
        auth.AUTH_STAGE = "starting_browser"
        self.assertEqual(auth.safe_error(ValueError("private browser config")), "browser_launch_failed")
        self.assertEqual(auth.safe_error(auth.qr_login.BrowserQrLoginUnavailable("private path")), "browser_unavailable")


if __name__ == "__main__":
    unittest.main()
