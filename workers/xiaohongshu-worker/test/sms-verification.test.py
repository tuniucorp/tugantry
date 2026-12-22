"""本人短信通道的边界及断网浏览器回归，不使用真实验证码。"""
import importlib.util
import io
import json
import os
from pathlib import Path
import time
import threading
from types import SimpleNamespace
import unittest

path = os.environ.get("XHS_SMS_MODULE") or str(Path(__file__).parents[3] / "runtime/xiaohongshu/sms_verification.py")
spec = importlib.util.spec_from_file_location("sms", path)
sms = importlib.util.module_from_spec(spec)
spec.loader.exec_module(sms)


def state(**extra):
    return SimpleNamespace(**{"verification": {"httpStatus": 471}, "completed": False, "failure": None, "session": "", **extra})


class MailboxTest(unittest.TestCase):
    def test_only_bounded_exact_messages_are_accepted_and_close_discards_input(self):
        valid = {"type": "submit_sms", "submissionId": "00000000-0000-4000-8000-000000000001", "challengeId": "00000000-0000-4000-8000-000000000002", "code": "000123"}
        mailbox = sms.InputMailbox(io.BytesIO((json.dumps(valid) + "\n").encode()))
        for _ in range(50):
            value = mailbox.take()
            if value is not None:
                break
            time.sleep(.005)
        self.assertEqual(value, valid)
        for raw in [b"x" * 1025, b"{}\n", (json.dumps({**valid, "code": 123456}) + "\n").encode(), (json.dumps({**valid, "url": "https://invalid.example/"}) + "\n").encode(), b'{"code":"000123"}']:
            mailbox = sms.InputMailbox(io.BytesIO(raw))
            time.sleep(.01)
            self.assertIsNone(mailbox.take())
            mailbox.close()
        mailbox = sms.InputMailbox(io.BytesIO((json.dumps(valid) + "\n").encode()))
        time.sleep(.01)
        mailbox.close()
        self.assertIsNone(mailbox.take())

    def test_close_prevents_a_blocked_read_from_adding_late_input(self):
        entered, release, returned = threading.Event(), threading.Event(), threading.Event()
        class Stream:
            def readline(self, _limit):
                entered.set()
                release.wait(1)
                returned.set()
                return b'{"type":"submit_sms","submissionId":"00000000-0000-4000-8000-000000000001","challengeId":"00000000-0000-4000-8000-000000000002","code":"000123"}\n'
        mailbox = sms.InputMailbox(Stream())
        self.assertTrue(entered.wait(1))
        mailbox.close()
        release.set()
        self.assertTrue(returned.wait(1))
        time.sleep(.02)
        self.assertIsNone(mailbox.take())


class SMSCheckObserverTest(unittest.TestCase):
    challenge = "00000000-0000-4000-8000-000000000002"

    def request(self, url="https://edith.xiaohongshu.com/api/redcaptcha/v2/vc/check", method="POST"):
        class Request:
            @property
            def post_data(self):
                raise AssertionError("request body must not be read")
            def response(self):
                self.response_reads += 1
                return self.reply
        request = Request()
        request.url, request.method = url, method
        request.reply, request.response_reads = None, 0
        return request

    def response(self, request, payload=None, status=200, body=None):
        request.reply = SimpleNamespace(request=request, status=status, body=lambda: body if body is not None else json.dumps(payload).encode())
        return request

    def test_only_the_original_request_after_delivery_is_observed_once(self):
        results = []
        observer = sms.SMSCheckObserver(results.append)
        request = self.request()
        observer.on_request(request)
        observer.on_finished(self.response(request, {"code": 0}))
        self.assertEqual(results, [])
        observer.arm(self.challenge)
        observer.on_request(request)
        observer.on_finished(self.response(self.request(), {"code": 0}))
        self.assertEqual(results, [{"type": "sms_check_started", "challengeId": self.challenge}])
        self.assertEqual(request.response_reads, 0)
        self.response(request, {"code": 0, "data": {"value": "fixture-private-body"}})
        observer.on_finished(request)
        observer.on_finished(request)
        observer.close()
        self.assertEqual(results, [{"type": "sms_check_started", "challengeId": self.challenge},
                                   {"type": "sms_check", "challengeId": self.challenge, "state": "passed", "httpStatus": 200, "upstreamCode": 0}])
        self.assertEqual(request.response_reads, 1)
        self.assertNotIn("fixture-private-body", json.dumps(results))

    def test_other_hosts_paths_methods_and_unarmed_requests_are_ignored(self):
        results = []
        observer = sms.SMSCheckObserver(results.append)
        observer.arm(self.challenge)
        for url, method in [("https://edith.xiaohongshu.com/api/redcaptcha/v2/vc/send", "POST"),
                            ("https://evil.invalid/api/redcaptcha/v2/vc/check", "POST"),
                            ("http://edith.xiaohongshu.com/api/redcaptcha/v2/vc/check", "POST"),
                            ("https://edith.xiaohongshu.com/api/redcaptcha/v2/vc/check", "GET")]:
            request = self.request(url, method)
            observer.on_request(request)
            observer.on_finished(self.response(request, {"code": 0}))
        self.assertEqual(results, [])
        observer.close()
        self.assertEqual(results[-1]["state"], "no_request_observed")
        before = list(results)
        request = self.request()
        observer.on_request(request)
        observer.on_finished(self.response(request, {"code": 0}))
        observer.on_failed(request)
        observer.arm(self.challenge)
        self.assertEqual(results, before)

    def test_rejections_http_errors_and_invalid_bodies_are_fixed_categories(self):
        for payload, status, body, expected in [({"code": 12, "msg": "fixture-private-body"}, 200, None, "rejected"),
                                               ({}, 503, b"fixture-private-body", "http_error"),
                                               ({"code": True}, 200, None, "unavailable"),
                                               ({"code": "0"}, 200, None, "unavailable"),
                                               ({}, 200, b"invalid", "unavailable"),
                                               ({}, 200, b"x" * 65537, "unavailable")]:
            results = []
            observer = sms.SMSCheckObserver(results.append)
            request = self.request()
            observer.arm(self.challenge)
            observer.on_request(request)
            observer.on_finished(self.response(request, payload, status, body))
            self.assertEqual(results[-1]["state"], expected)
            self.assertNotIn("fixture-private-body", json.dumps(results))

    def test_missing_requests_unfinished_responses_and_network_failures_are_distinct(self):
        for scenario, expected in [("none", "no_request_observed"), ("pending", "response_not_observed"), ("failed", "network_error")]:
            results = []
            observer = sms.SMSCheckObserver(results.append)
            request = self.request()
            observer.arm(self.challenge)
            if scenario != "none":
                observer.on_request(request)
                observer.on_failed(self.request())
            if scenario == "failed":
                observer.on_failed(request)
            observer.close()
            observer.on_failed(request)
            observer.on_finished(self.response(request, {"code": 0}))
            self.assertEqual([event["state"] for event in results if event["type"] == "sms_check"], [expected])
            self.assertEqual(request.response_reads, 0)

    def test_new_input_finalizes_the_previous_probe_and_diagnostic_errors_do_not_escape(self):
        results = []
        observer = sms.SMSCheckObserver(results.append)
        observer.arm(self.challenge)
        observer.arm("invalid")
        self.assertEqual(results, [])
        next_challenge = "00000000-0000-4000-8000-000000000003"
        observer.arm(next_challenge)
        observer.close()
        self.assertEqual([event["challengeId"] for event in results], [self.challenge, next_challenge])
        def broken(_event):
            raise RuntimeError("fixture diagnostic sink failure")
        observer = sms.SMSCheckObserver(broken)
        observer.arm(self.challenge)
        request = self.request()
        observer.on_request(request)
        observer.on_finished(self.response(request, {"code": 0}))
        observer.close()

    def test_login_checkpoint_uses_only_fresh_owned_requests_and_boolean_session_proof(self):
        results = []
        current = state(sequence=3, session_sequence=0, qr_sequence=1, verification_sequence=3, success=False)
        observer = sms.SMSCheckObserver(results.append, current, "/api/sns/web/v1/login/qrcode/status")
        old = self.request("https://www.xiaohongshu.com/api/sns/web/v1/login/qrcode/status", "GET")
        observer.on_request(old)
        observer.arm(self.challenge)
        observer.on_finished(old)
        observer.checkpoint()
        self.assertNotIn("sequence", results[-1])
        observer.arm(self.challenge)
        current.session, current.session_sequence = "fixture-private-session", 2
        observer.close()
        self.assertEqual(results[-1], {"type": "sms_login_checkpoint", "challengeId": self.challenge,
            "completionRequestObserved": False, "completionResponseObserved": False,
            "freshSessionObserved": False, "cookiesMatched": False})
        results.clear()
        observer = sms.SMSCheckObserver(results.append, current, "/api/sns/web/v1/login/qrcode/status")
        observer.arm(self.challenge)
        pending = [self.request("https://www.xiaohongshu.com/api/sns/web/v1/login/qrcode/status", "GET") for _ in range(20)]
        for request in pending:
            observer.on_request(request)
        self.assertEqual(len(observer.login_requests), 16)
        observer.on_finished(pending[0])
        current.session_sequence, current.success = 4, True
        observer.close()
        self.assertTrue(results[-1]["completionRequestObserved"])
        self.assertTrue(results[-1]["completionResponseObserved"])
        self.assertTrue(results[-1]["freshSessionObserved"])
        self.assertTrue(results[-1]["cookiesMatched"])
        self.assertEqual(observer.login_requests, [])
        self.assertNotIn("fixture-private-session", json.dumps(results))


class SMSDispatchObserverTest(unittest.TestCase):
    request = SMSCheckObserverTest.request
    response = SMSCheckObserverTest.response
    endpoint = "https://edith.xiaohongshu.com/api/redcaptcha/v2/vc/send"

    def test_initialization_and_send_have_separate_paths_counts_and_missing_request_results(self):
        events = []
        observers = [sms.SMSDispatchObserver(events.append, phase) for phase in ("init", "send")]
        request = self.request(self.endpoint.replace('/send', '/init'))
        for observer in observers:
            observer.on_request(request)
            observer.on_finished(self.response(request, {"code": 0, "data": {"rid": "fixture-private-rid"}}))
            observer.close(True)
        self.assertEqual(events, [
            {"type": "sms_dispatch_started", "phase": "init", "requestAttempt": 1},
            {"type": "sms_dispatch", "phase": "init", "requestAttempt": 1, "state": "accepted", "httpStatus": 200, "upstreamCode": 0, "responseIdPresent": True},
            {"type": "sms_dispatch", "phase": "send", "requestAttempt": 0, "state": "no_request_observed"},
        ])
        self.assertNotIn("fixture-private-rid", json.dumps(events))
        with self.assertRaises(ValueError):
            sms.SMSDispatchObserver(events.append, "other")

    def test_original_send_is_observed_without_input_and_never_claims_phone_delivery(self):
        events = []
        observer = sms.SMSDispatchObserver(events.append)
        request = self.request(self.endpoint)
        observer.on_request(request)
        observer.on_request(request)
        observer.on_finished(self.response(self.request(self.endpoint), {"code": 0}))
        self.assertEqual(request.response_reads, 0)
        observer.on_finished(self.response(request, {"code": 0, "data": {"receiver": "fixture-private-body"}}))
        observer.on_finished(request)
        observer.close(True)
        self.assertEqual(events, [{"type": "sms_dispatch_started", "phase": "send", "requestAttempt": 1},
                                  {"type": "sms_dispatch", "phase": "send", "requestAttempt": 1, "state": "accepted", "httpStatus": 200, "upstreamCode": 0, "responseIdPresent": False}])
        self.assertNotIn("fixture-private-body", json.dumps(events))
        self.assertEqual(observer.requests, [])

    def test_send_failures_and_unavailable_results_have_only_fixed_fields(self):
        for payload, status, body, expected in [({"code": 12, "msg": "token fixture-private-body"}, 200, None, "rejected"),
                                               ({}, 503, b"fixture-private-body", "http_error"),
                                               ({"code": True}, 200, None, "unavailable"),
                                               ({"code": "0"}, 200, None, "unavailable"),
                                               ({}, 200, b"invalid", "unavailable"),
                                               ({}, 200, b"x" * 65537, "unavailable")]:
            events = []
            observer = sms.SMSDispatchObserver(events.append)
            request = self.request(self.endpoint)
            observer.on_request(request)
            observer.on_finished(self.response(request, payload, status, body))
            observer.close(True)
            self.assertEqual(events[-1]["state"], expected)
            self.assertNotIn("fixture-private-body", json.dumps(events))

    def test_missing_pending_and_failed_sends_are_distinct_and_frozen_before_cleanup(self):
        for scenario, expected in [("none", "no_request_observed"), ("pending", "response_not_observed"), ("failed", "network_error")]:
            events = []
            observer = sms.SMSDispatchObserver(events.append)
            request = self.request(self.endpoint)
            if scenario != "none":
                observer.on_request(request)
            if scenario == "failed":
                observer.on_failed(request)
            observer.close(True)
            observer.close(True)
            observer.on_failed(request)
            observer.on_finished(self.response(request, {"code": 0}))
            observer.on_request(self.request(self.endpoint))
            self.assertEqual([v["state"] for v in events if v["type"] == "sms_dispatch"], [expected])
            self.assertEqual(request.response_reads, 0)

    def test_exact_endpoint_bounded_requests_and_out_of_order_responses(self):
        events = []
        observer = sms.SMSDispatchObserver(events.append)
        for url, method in [(self.endpoint.replace("https:", "http:"), "POST"),
                            (self.endpoint.replace("edith.xiaohongshu.com", "evil.invalid"), "POST"),
                            (self.endpoint.replace("/send", "/check"), "POST"), (self.endpoint, "GET")]:
            request = self.request(url, method)
            observer.on_request(request)
            observer.on_finished(self.response(request, {"code": 0}))
        self.assertEqual(events, [])
        requests = [self.request(self.endpoint) for _ in range(65)]
        for request in requests:
            observer.on_request(request)
        self.assertEqual(len(observer.requests), 64)
        observer.on_finished(self.response(requests[1], {"code": 12}))
        observer.on_finished(self.response(requests[0], {"code": 0}))
        self.assertEqual([v["requestAttempt"] for v in events[-2:]], [2, 1])
        observer.close(True)
        self.assertEqual(len([v for v in events if v["type"] == "sms_dispatch"]), 64)
        self.assertEqual(observer.requests, [])
        def broken(_event):
            raise RuntimeError("fixture-private-body")
        observer = sms.SMSDispatchObserver(broken)
        observer.on_request(self.request(self.endpoint))
        observer.close(True)


class SMSDispatchStateTest(unittest.TestCase):
    def test_only_latest_completed_send_can_grant_input(self):
        d = sms.SMSDispatchState()
        def start(phase, attempt):
            d.observe({"type": "sms_dispatch_started", "phase": phase, "requestAttempt": attempt})
        def finish(phase, attempt, result="accepted", code=0):
            d.observe({"type": "sms_dispatch", "phase": phase, "requestAttempt": attempt, "state": result, "httpStatus": 200, "upstreamCode": code})
        self.assertFalse(d.accepted)
        start("init", 1); finish("init", 1)
        self.assertFalse(d.accepted)
        start("send", 1); start("send", 2); finish("send", 1)
        self.assertFalse(d.accepted)
        finish("send", 2)
        self.assertTrue(d.accepted)
        start("init", 2); finish("send", 2)
        self.assertFalse(d.accepted)
        for result in ["rejected", "network_error", "http_error", "unavailable", "response_not_observed"]:
            start("send", 3); finish("send", 3, result, 40012)
            self.assertFalse(d.accepted)

    def test_missing_permission_never_touches_the_browser(self):
        class Page:
            @property
            def main_frame(self):
                raise AssertionError("unaccepted send must not reach page")
        control = sms.SMSVerification()
        self.assertFalse(control.deliver(Page(), state(), "00000000-0000-4000-8000-000000000001", "000123", time.monotonic() + 5))


class SMSDispatchMessageTest(unittest.TestCase):
    request = SMSCheckObserverTest.request
    response = SMSCheckObserverTest.response

    def observe(self, payload, phase="send", status=200, body=None):
        events = []
        observer = sms.SMSDispatchObserver(events.append, phase)
        request = self.request("https://edith.xiaohongshu.com/api/redcaptcha/v2/vc/" + phase)
        observer.on_request(request)
        observer.on_finished(self.response(request, payload, status, body))
        observer.on_finished(request)
        observer.close(True)
        self.assertEqual(request.response_reads, 1)
        self.assertEqual(len(events), 2)
        return events[-1]

    def explanation(self, status, reason, raw=None, text=None, source="msg", truncated=False):
        result = {"upstreamMessageStatus": status, "upstreamMessageStage": "python", "upstreamMessageReason": reason,
                  "upstreamMessageOutputBytes": len(text.encode()) if text else 0, "upstreamMessageTruncated": truncated}
        if raw is not None:
            result.update(upstreamMessageSource=source, upstreamMessageInputBytes=len(raw.encode()))
        if text is not None:
            result["upstreamMessage"] = text
        return result

    def test_only_failed_send_records_top_level_message_without_inventing_code_meaning(self):
        result = self.observe({"code": 40012, "msg": "合成发送失败", "message": "备用说明", "data": {"msg": "fixture-private-body", "rid": "fixture-private-rid"}})
        self.assertEqual(result, {"type": "sms_dispatch", "phase": "send", "requestAttempt": 1, "state": "rejected", "httpStatus": 200,
                                  "upstreamCode": 40012, "responseIdPresent": True, **self.explanation("recorded", "complete", "合成发送失败", "合成发送失败")})
        self.assertEqual(self.observe({"code": 40012, "msg": "合成发送失败"}, "init")["upstreamMessage"], "合成发送失败")
        for phase, code in [("init", 0), ("send", 0)]:
            result = self.observe({"code": code, "msg": "合成发送失败"}, phase)
            self.assertFalse(any(key.startswith("upstreamMessage") for key in result))
        check = sms.response_result(self.response(self.request(), {"code": 40012, "msg": "合成发送失败"}), "passed")
        self.assertEqual(check, {"state": "rejected", "httpStatus": 200, "upstreamCode": 40012})

    def test_fallback_missing_and_invalid_values_never_serialize_objects_or_nested_messages(self):
        for payload, expected in [
            ({"message": "Fallback explanation"}, self.explanation("recorded", "complete", "Fallback explanation", "Fallback explanation", source="message")),
            ({"msg": "  ", "message": "备用说明"}, self.explanation("recorded", "complete", "备用说明", "备用说明", source="message")),
            ({"msg": {"body": "fixture-private-body"}, "message": "备用说明"}, self.explanation("recorded", "complete", "备用说明", "备用说明", source="message")),
            ({"data": {"msg": "fixture-private-body"}}, self.explanation("missing", "missing")),
            ({"msg": None, "message": ""}, self.explanation("missing", "missing")),
            ({"msg": ["fixture-private-body"]}, self.explanation("invalid", "invalid_type")),
            ({"msg": True, "message": 7}, self.explanation("invalid", "invalid_type")),
        ]:
            with self.subTest(payload=payload):
                result = self.observe({"code": 40012, **payload})
                self.assertEqual({key: value for key, value in result.items() if key.startswith("upstreamMessage")}, expected)
                self.assertNotIn("fixture-private-body", json.dumps(result))

    def test_readable_punctuation_survives_and_sensitive_spans_are_hidden(self):
        for raw, expected in [
            ("You've made several attempts - please try later.", "You've made several attempts - please try later."),
            ("  合成\n错误\u202e\u200b说明  ", "合成 错误说明"),
            ("请在６０秒后再试", "请在【已隐藏】秒后再试"),
            ("合成验证码 000123", "合成验证码 【已隐藏】"),
            ("合成标识 abc000123def", "合成标识 【已隐藏】"),
            ("合成错误, token=fixturesecret; 请稍后再试。", "合成错误, token【已隐藏】; 请稍后再试。"),
            ("错误to\x00ken fixturesecret; 请稍候", "错误token【已隐藏】; 请稍候"),
            ("Ｃｏｏｋｉｅ fixturesecret; 请稍候", "Cookie【已隐藏】; 请稍候"),
            ("API key fixturesecret; 请稍候", "API key【已隐藏】; 请稍候"),
            ("凭证 fixturesecret; 请稍候", "凭证【已隐藏】; 请稍候"),
            ("合成详情 https://fixture.invalid/secret, 请稍候", "合成详情 【已隐藏】, 请稍候"),
            ("邮箱 fixture@invalid.test, 请稍候", "邮箱 【已隐藏】, 请稍候"),
        ]:
            with self.subTest(raw=raw):
                result = self.observe({"code": 40012, "msg": raw})
                self.assertEqual(result["upstreamMessage"], expected)
                self.assertEqual(result["upstreamMessageStatus"], "recorded" if raw == expected else "redacted")
                self.assertEqual(result["upstreamMessageOutputBytes"], len(expected.encode()))
                self.assertNotRegex(result["upstreamMessage"], r"[0-9\u202e\u200b\n]|fixturesecret|fixture.invalid|fixture@invalid.test")
                self.assertEqual(sms.safe_message_text(expected), expected)

    def test_unreadable_invalid_and_oversized_text_has_a_specific_reason(self):
        for raw, status, reason in [("000123", "omitted", "no_readable_text"), ("١٢٣٤٥٦", "omitted", "no_readable_text"),
                                    ("identifier_fixture", "omitted", "no_readable_text"), ("abcdefghijklmnopqrstuvwxyz", "omitted", "no_readable_text"),
                                    ("\x00\u202e", "omitted", "no_readable_text"), ("\ud800", "unavailable", "invalid_encoding")]:
            with self.subTest(raw=repr(raw)):
                result = self.observe({"code": 40012, "msg": raw, "message": "不得替换已经选择的说明"})
                self.assertEqual((result["upstreamMessageStatus"], result["upstreamMessageReason"], result["upstreamMessageStage"]), (status, reason, "python"))
                self.assertNotIn("upstreamMessage", result)
                self.assertEqual(result["state"], "rejected")
        result = sms.dispatch_error_message({"msg": "错" * 22000})
        self.assertEqual((result["upstreamMessageStatus"], result["upstreamMessageReason"]), ("omitted", "input_limit"))
        for body in [b"invalid", b"x" * 65537]:
            result = self.observe({}, body=body)
            self.assertEqual(result["state"], "unavailable")
            self.assertNotIn("upstreamMessage", result)

    def test_truncation_happens_after_redaction_and_preserves_complete_utf8_placeholders(self):
        for raw in ["错" * 342, "合成说明 " * 180 + " token=fixturesecret", "错" * 339 + " 000123 后文"]:
            result = self.observe({"code": 40012, "msg": raw})
            text = result["upstreamMessage"]
            self.assertEqual((result["upstreamMessageReason"], result["upstreamMessageTruncated"]), ("truncated", True))
            self.assertLessEqual(len(text.encode()), 1024)
            self.assertEqual(len(text.encode()), result["upstreamMessageOutputBytes"])
            self.assertEqual(sms.safe_message_text(text), text)
            self.assertNotRegex(text, r"fixturesecret|000123|【(?!已隐藏】)")
        result = self.observe({"code": 40012, "msg": "错" * 81})
        self.assertEqual(result["upstreamMessage"], "错" * 81)  # 旧的 240 B 整句丢弃已取消。

    def test_extraction_exception_does_not_erase_original_failure_or_read_http_error_body(self):
        original = sms.dispatch_error_message
        try:
            def broken(_payload):
                raise RuntimeError("fixture-private-body")
            sms.dispatch_error_message = broken
            result = self.observe({"code": 40012, "msg": "合成发送失败"})
            self.assertEqual((result["state"], result["upstreamCode"], result["responseIdPresent"], result["upstreamMessageStatus"]), ("rejected", 40012, False, "unavailable"))
            self.assertEqual((result["upstreamMessageStage"], result["upstreamMessageReason"]), ("python", "extraction_error"))
            self.assertNotIn("fixture-private-body", json.dumps(result))
        finally:
            sms.dispatch_error_message = original
        result = self.observe({"code": 40012, "msg": "fixture-private-body"}, status=503)
        self.assertEqual(result, {"type": "sms_dispatch", "phase": "send", "requestAttempt": 1, "state": "http_error", "httpStatus": 503})


@unittest.skipUnless(os.environ.get("XHS_SMS_BROWSER_TEST") == "1", "显式启用断网固定浏览器短信测试")
class BrowserSMSTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        adapter = os.environ.get("XHS_AUTH_ADAPTER") or str(Path(__file__).parents[3] / "runtime/xhs-auth.py")
        spec = importlib.util.spec_from_file_location("sms_auth", adapter)
        cls.auth = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(cls.auth)
        cls.auth.prepare_process_cleanup()
        cls.context = cls.auth.configure_camoufox()()
        cls.browser = cls.context.__enter__()

    @classmethod
    def tearDownClass(cls):
        cls.context.__exit__(None, None, None)
        cls.auth.reap_children()

    def setUp(self):
        self.page = self.browser.new_page(viewport={"width": 1280, "height": 960})
        self.page.route("**/*", lambda route: route.fulfill(status=200, content_type="text/html", body="<html><body></body></html>"))
        self.page.goto("https://www.xiaohongshu.com/login")
        self.page.set_content('''<style>.captcha-modal-content{position:fixed;left:300px;top:150px;width:400px;height:400px;background:white}input{width:200px;height:30px}.btn{height:40px;width:200px}</style>
          <input id="unrelated"><div id="fe-captcha-container-123" class="fe-captcha-app"><div class="captcha-modal-content">
          <div class="captcha-modal-title">SMS Verification</div><input class="r-input-inner" maxlength="6" placeholder="Please enter verification code">
          <div class="btn" role="button">Verify</div></div></div>
          <script>document.body.dataset.deliveries='0';document.body.dataset.clicks='0';document.querySelector('.r-input-inner').addEventListener('input',e=>{if(e.target.value.length===6)document.body.dataset.deliveries=String(Number(document.body.dataset.deliveries)+1)});document.querySelector('.btn').onclick=()=>document.body.dataset.clicks=String(Number(document.body.dataset.clicks)+1);</script>''')
        # Camoufox 的默认隔离执行世界不共享页面 window；用共享 DOM 观测页面脚本收到的真实事件。
        self.assertEqual(self.page.locator('body').get_attribute('data-deliveries'), '0')
        self.control = sms.SMSVerification()

    def tearDown(self):
        self.control.clear()
        self.page.close()

    def test_one_six_digit_input_uses_the_original_sdk_event_without_clicking_verify(self):
        value = self.control.observe(self.page, state())
        self.assertTrue(value["ready"])
        self.assertTrue(self.control.deliver(self.page, state(), value["challengeId"], "000123", time.monotonic() + 5, can_submit=lambda: True))
        self.assertFalse(self.control.deliver(self.page, state(), value["challengeId"], "000123", time.monotonic() + 5, can_submit=lambda: True))
        self.assertEqual(self.page.locator('body').get_attribute('data-deliveries'), '1')
        self.assertEqual(self.page.locator('body').get_attribute('data-clicks'), '0')
        self.assertEqual(self.page.locator("#unrelated").input_value(), "")

    def test_revoked_send_permission_during_observation_never_delivers_input(self):
        first = self.control.observe(self.page, state())
        checks = []
        def permission():
            checks.append(True)
            return len(checks) == 1
        self.assertFalse(self.control.deliver(self.page, state(), first["challengeId"], "000123", time.monotonic() + 5, can_submit=permission))
        self.assertEqual(self.page.locator('body').get_attribute('data-deliveries'), '0')
        self.assertEqual(self.page.locator('body').get_attribute('data-clicks'), '0')

    def test_replaced_targets_and_old_generations_are_rejected(self):
        first = self.control.observe(self.page, state())
        self.page.evaluate("document.querySelector('.r-input-inner').replaceWith(document.querySelector('.r-input-inner').cloneNode())")
        self.assertFalse(self.control.deliver(self.page, state(), first["challengeId"], "000123", time.monotonic() + 5, can_submit=lambda: True))
        self.assertNotEqual(self.control.observe(self.page, state())["challengeId"], first["challengeId"])
        self.assertEqual(self.page.locator('body').get_attribute('data-deliveries'), '0')

    def test_wrong_page_expired_and_terminal_states_never_receive_input(self):
        first = self.control.observe(self.page, state())
        self.assertFalse(self.control.deliver(self.page, state(), first["challengeId"], "000123", time.monotonic() - 1, can_submit=lambda: True))
        for terminal in [{"completed": True}, {"failure": True}, {"session": "fixture-session"}, {"verification": None}]:
            self.assertIsNone(self.control.observe(self.page, state(**terminal)))
        self.page.evaluate("history.replaceState({},'', '/explore')")
        self.assertIsNone(self.control.observe(self.page, state()))
        self.assertEqual(self.page.locator('body').get_attribute('data-deliveries'), '0')

    def test_email_hidden_ambiguous_or_readonly_fields_do_not_enable_sms_input(self):
        self.page.locator(".captcha-modal-title").evaluate("e=>e.textContent='Email code verification'")
        self.assertIsNone(self.control.observe(self.page, state()))
        self.page.locator(".captcha-modal-title").evaluate("e=>e.textContent='SMS Verification'")
        self.page.locator(".r-input-inner").evaluate("e=>e.readOnly=true")
        self.assertFalse(self.control.observe(self.page, state())["ready"])
        self.page.locator(".r-input-inner").evaluate("e=>e.style.display='none'")
        self.assertIsNone(self.control.observe(self.page, state()))
        self.page.locator(".r-input-inner").evaluate("e=>e.style.display='block'")
        self.page.evaluate("document.body.appendChild(document.querySelector('.fe-captcha-app').cloneNode(true))")
        self.assertIsNone(self.control.observe(self.page, state()))

    def test_sdk_error_requires_a_new_generation_for_an_explicit_retry(self):
        first = self.control.observe(self.page, state())
        self.assertTrue(self.control.deliver(self.page, state(), first["challengeId"], "000123", time.monotonic() + 5, can_submit=lambda: True))
        self.page.locator('.r-input-inner').evaluate("e=>e.style.display='none'")
        self.assertIsNone(self.control.observe(self.page, state()))
        self.page.locator('.r-input-inner').evaluate("e=>e.style.display='block'")
        same = self.control.observe(self.page, state())
        self.assertEqual(same['challengeId'], first['challengeId'])
        self.assertFalse(same['ready'])
        self.page.evaluate("let e=document.createElement('div');e.className='error-box';e.textContent='Fixture rejected';document.querySelector('.captcha-modal-content').append(e)")
        next_value = self.control.observe(self.page, state(), clock=lambda: time.monotonic() + 2)
        self.assertTrue(next_value["ready"])
        self.assertNotEqual(next_value["challengeId"], first["challengeId"])

    def test_cropped_picture_masks_input_and_discards_a_replaced_component(self):
        first = self.control.observe(self.page, state())
        self.page.locator('.r-input-inner').fill('000123')
        capture = self.auth.verification_view_module().capture_login_observation
        frame = capture(self.page, state(), 1, sms=self.control)
        self.assertEqual((frame['width'], frame['height']), (400, 400))
        bounds = self.page.locator('.r-input-inner').bounding_box()
        picture = self.page.evaluate("""async p=>{const image=new Image();image.src=p.src;await image.decode();const canvas=document.createElement('canvas');canvas.width=image.width;canvas.height=image.height;const context=canvas.getContext('2d');context.drawImage(image,0,0);return {width:image.width,height:image.height,pixel:[...context.getImageData(p.x,p.y,1,1).data]}}""", {'src':frame['image'],'x':int(bounds['x']+bounds['width']/2-300),'y':int(bounds['y']+bounds['height']/2-150)})
        self.assertEqual((picture['width'], picture['height']), (400, 400))
        pixel = picture['pixel']
        self.assertGreater(pixel[0], 240)
        self.assertLess(pixel[1], 20)
        self.assertGreater(pixel[2], 240)
        # 组件暂时无法识别而退回完整只读视口时，已输入字段仍必须遮挡。
        fallback = capture(self.page, state(), 2)
        pixel = self.page.evaluate("""async p=>{const image=new Image();image.src=p.src;await image.decode();const canvas=document.createElement('canvas');canvas.width=image.width;canvas.height=image.height;const c=canvas.getContext('2d');c.drawImage(image,0,0);return [...c.getImageData(p.x,p.y,1,1).data]}""", {'src':fallback['image'],'x':int(bounds['x']+bounds['width']/2),'y':int(bounds['y']+bounds['height']/2)})
        self.assertGreater(pixel[0], 240)
        self.assertLess(pixel[1], 20)
        self.assertGreater(pixel[2], 240)
        original = self.page.screenshot
        def replaced(**options):
            image = original(**options)
            self.page.evaluate("document.querySelector('.r-input-inner').replaceWith(document.querySelector('.r-input-inner').cloneNode())")
            return image
        self.page.screenshot = replaced
        self.assertIsNone(capture(self.page, state(), 3, sms=self.control))
        self.assertNotEqual(self.control.challenge_id, first['challengeId'])

    def official_sdk_check(self, outcome, deliver=True, send_payload=None, dispatch_sink=None):
        self.page.set_content("<html><body></body></html>")
        checks, pending = [], []
        observer = sms.SMSCheckObserver(checks.append)
        self.dispatch_events = []
        self.dispatch_state = sms.SMSDispatchState()
        def dispatch(event):
            self.dispatch_state.observe(event)
            self.dispatch_events.append(event)
            if dispatch_sink is not None:
                dispatch_sink(event)
        self.dispatch_observers = [sms.SMSDispatchObserver(dispatch, phase) for phase in ("init", "send")]
        self.page.on("request", observer.on_request)
        self.page.on("requestfinished", observer.on_finished)
        self.page.on("requestfailed", observer.on_failed)
        for item in self.dispatch_observers:
            self.page.on("request", item.on_request)
            self.page.on("requestfinished", item.on_finished)
            self.page.on("requestfailed", item.on_failed)
        def respond(route):
            headers = {"access-control-allow-origin": "*", "access-control-allow-methods": "POST, OPTIONS", "access-control-allow-headers": "content-type"}
            if route.request.method == "OPTIONS":
                route.fulfill(status=204, headers=headers)
                return
            check = route.request.url.endswith("/vc/check")
            sending = route.request.url.endswith("/vc/send")
            initializing = route.request.url.endswith("/vc/init")
            if (check and outcome == "network_error") or (sending and outcome == "send_network_error") or (initializing and outcome == "init_network_error"):
                route.abort("failed")
                return
            if (check and outcome == "held") or (sending and outcome == "send_held") or (initializing and outcome == "init_held"):
                pending.append(route)
                return
            value = {"code": 40012 if sending else 12, "msg": "合成发送失败" if sending else "Fixture rejection", "data": {"value": "fixture-private-body"}} if (check and outcome == "rejected") or (sending and outcome == "send_rejected") or (initializing and outcome == "init_rejected") else {"code": 0, "data": {"receiver": "fixture only", "rid": "fixture-rid", "expireSec": 60}}
            if sending and send_payload is not None:
                value = send_payload
            route.fulfill(status=200, content_type="application/json", headers=headers, body=json.dumps(value))
        self.page.route("https://edith.xiaohongshu.com/api/redcaptcha/v2/vc/*", respond)
        self.page.add_script_tag(content=Path(os.environ["XHS_SMS_SDK_FIXTURE"]).read_text())
        self.page.add_script_tag(content="""(() => {
          document.body.dataset.fixtureChecks='0';document.body.dataset.fixtureSends='0';document.body.dataset.fixtureInits='0';document.body.dataset.fixtureSuccess='false';
          const post=async(url,data)=>{
            if(url.endsWith('/vc/check'))document.body.dataset.fixtureChecks=String(Number(document.body.dataset.fixtureChecks)+1);
            if(url.endsWith('/vc/init'))document.body.dataset.fixtureInits=String(Number(document.body.dataset.fixtureInits)+1);
            if(url.endsWith('/vc/send'))document.body.dataset.fixtureSends=String(Number(document.body.dataset.fixtureSends)+1);
            return fetch(new URL(url,'https://edith.xiaohongshu.com').href,{method:'POST',headers:{'content-type':'application/json'},body:JSON.stringify(data)}).then(response=>response.json());
          };
          window.FeCaptcha.showSmsCaptcha({lang:'en',mode:'popup',verifyType:118,
            verifyUuid:'offline-fixture',http:{post,get:post},onSuccess:()=>document.body.dataset.fixtureSuccess='true'});
        })();""")
        if not deliver:
            return None, observer, checks, pending
        self.page.locator(".captcha-modal-content input:not([readonly])").wait_for(timeout=15000)
        first = self.control.observe(self.page, state())
        self.assertIsNotNone(first)
        self.assertTrue(first["ready"])
        frame = self.auth.verification_view_module().capture_login_observation(self.page, state(), 1, sms=self.control)
        self.assertEqual(frame["region"], "sms")
        self.assertLessEqual(frame["width"], 641)
        self.assertTrue(self.control.deliver(self.page, state(), first["challengeId"], "000123", time.monotonic() + 5,
                                            before_input=lambda: observer.arm(first["challengeId"]), can_submit=lambda: self.dispatch_state.accepted))
        return first, observer, checks, pending

    def assert_official_sdk_send(self, outcome, expected):
        _first, observer, checks, pending = self.official_sdk_check(outcome, deliver=False)
        for _ in range(100):
            if (pending if outcome == "send_held" else any(v["type"] == "sms_dispatch" and v["phase"] == "send" for v in self.dispatch_events)):
                break
            self.page.wait_for_timeout(50)
        for item in self.dispatch_observers:
            item.close(True)
        observer.close()
        if pending:
            pending[0].abort("failed")
            self.page.wait_for_timeout(50)
        self.assertEqual(self.page.locator('body').get_attribute('data-fixture-inits'), '1')
        self.assertEqual(self.page.locator('body').get_attribute('data-fixture-sends'), '1')
        self.assertEqual([v["state"] for v in self.dispatch_events if v["type"] == "sms_dispatch" and v["phase"] == "send"], [expected])
        self.assertEqual(self.page.locator('body').get_attribute('data-fixture-checks'), '0')
        self.assertEqual(checks, [])
        self.assertNotIn("fixture-private-body", json.dumps(self.dispatch_events))
        if outcome == "send_rejected":
            result = next(v for v in self.dispatch_events if v["type"] == "sms_dispatch" and v["phase"] == "send")
            self.assertEqual((result["upstreamCode"], result["upstreamMessageSource"], result["upstreamMessageStatus"], result["upstreamMessage"]), (40012, "msg", "recorded", "合成发送失败"))

    @unittest.skipUnless(os.environ.get("XHS_SMS_SDK_FIXTURE"), "官方 SDK 仅由显式仓库外夹具提供")
    def test_official_sdk_initial_send_is_observed_without_any_input_or_resend(self):
        self.assert_official_sdk_send("passed", "accepted")

    @unittest.skipUnless(os.environ.get("XHS_SMS_SDK_FIXTURE"), "官方 SDK 仅由显式仓库外夹具提供")
    def test_official_sdk_send_rejection_is_observed_without_any_input_or_resend(self):
        self.assert_official_sdk_send("send_rejected", "rejected")

    @unittest.skipUnless(os.environ.get("XHS_SMS_SDK_FIXTURE"), "官方 SDK 仅由显式仓库外夹具提供")
    def test_official_sdk_send_network_failure_is_observed_without_retry(self):
        self.assert_official_sdk_send("send_network_error", "network_error")

    @unittest.skipUnless(os.environ.get("XHS_SMS_SDK_FIXTURE"), "官方 SDK 仅由显式仓库外夹具提供")
    def test_official_sdk_unfinished_send_is_frozen_before_cleanup(self):
        self.assert_official_sdk_send("send_held", "response_not_observed")

    def assert_official_sdk_init_failure(self, outcome, expected):
        _first, observer, checks, pending = self.official_sdk_check(outcome, deliver=False)
        for _ in range(100):
            if (pending if outcome == "init_held" else any(v["type"] == "sms_dispatch" and v["phase"] == "init" for v in self.dispatch_events)):
                break
            self.page.wait_for_timeout(50)
        for item in self.dispatch_observers:
            item.close(True)
        observer.close()
        if pending:
            pending[0].abort("failed")
            self.page.wait_for_timeout(50)
        self.assertEqual(self.page.locator('body').get_attribute('data-fixture-inits'), '1')
        self.assertEqual(self.page.locator('body').get_attribute('data-fixture-sends'), '0')
        self.assertEqual(self.page.locator('body').get_attribute('data-fixture-checks'), '0')
        self.assertEqual([v["state"] for v in self.dispatch_events if v["type"] == "sms_dispatch" and v["phase"] == "init"], [expected])
        self.assertEqual([v["state"] for v in self.dispatch_events if v["type"] == "sms_dispatch" and v["phase"] == "send"], ["no_request_observed"])
        self.assertEqual(checks, [])
        self.assertNotIn("fixture-private-body", json.dumps(self.dispatch_events))

    @unittest.skipUnless(os.environ.get("XHS_SMS_SDK_FIXTURE"), "官方 SDK 仅由显式仓库外夹具提供")
    def test_official_sdk_init_rejection_prevents_send_and_is_observed_separately(self):
        self.assert_official_sdk_init_failure("init_rejected", "rejected")

    @unittest.skipUnless(os.environ.get("XHS_SMS_SDK_FIXTURE"), "官方 SDK 仅由显式仓库外夹具提供")
    def test_official_sdk_init_network_failure_never_counts_as_a_send_failure(self):
        self.assert_official_sdk_init_failure("init_network_error", "network_error")

    @unittest.skipUnless(os.environ.get("XHS_SMS_SDK_FIXTURE"), "官方 SDK 仅由显式仓库外夹具提供")
    def test_official_sdk_unfinished_init_is_frozen_without_sending(self):
        self.assert_official_sdk_init_failure("init_held", "response_not_observed")

    @unittest.skipUnless(os.environ.get("XHS_SMS_SDK_FIXTURE"), "官方 SDK 仅由显式仓库外夹具提供")
    def test_official_sdk_rejection_is_observed_once_and_exposes_a_fresh_retry(self):
        first, observer, checks, _pending = self.official_sdk_check("rejected")
        self.page.locator(".captcha-modal-content .error-box").wait_for(timeout=15000)
        self.assertEqual(checks, [{"type": "sms_check_started", "challengeId": first["challengeId"]},
                                  {"type": "sms_check", "challengeId": first["challengeId"], "state": "rejected", "httpStatus": 200, "upstreamCode": 12}])
        self.assertEqual(self.page.locator("body").get_attribute("data-fixture-checks"), "1")
        next_value = self.control.observe(self.page, state(), clock=lambda: time.monotonic() + 2)
        self.assertTrue(next_value["ready"])
        self.assertTrue(next_value["retry"])
        self.assertNotEqual(first["challengeId"], next_value["challengeId"])
        self.assertNotIn("fixture-private-body", json.dumps(checks))
        observer.close()

    @unittest.skipUnless(os.environ.get("XHS_SMS_SDK_FIXTURE"), "官方 SDK 仅由显式仓库外夹具提供")
    def test_official_sdk_receives_one_input_and_submits_itself(self):
        first, observer, checks, _pending = self.official_sdk_check("passed")
        self.page.locator('body[data-fixture-success="true"]').wait_for(state='attached', timeout=15000)
        self.assertEqual(checks[-1], {"type": "sms_check", "challengeId": first["challengeId"], "state": "passed", "httpStatus": 200, "upstreamCode": 0})
        self.assertEqual(self.page.locator('body').get_attribute('data-fixture-checks'), '1')
        self.assertIsNone(self.control.observe(self.page, state()))
        observer.close()

    @unittest.skipUnless(os.environ.get("XHS_SMS_SDK_FIXTURE"), "官方 SDK 仅由显式仓库外夹具提供")
    def test_official_sdk_network_failure_is_observed_without_retry(self):
        _first, observer, checks, _pending = self.official_sdk_check("network_error")
        for _ in range(100):
            if any(event.get("state") == "network_error" for event in checks):
                break
            self.page.wait_for_timeout(50)
        self.assertEqual([event.get("state") for event in checks if event["type"] == "sms_check"], ["network_error"])
        self.assertEqual(self.page.locator('body').get_attribute('data-fixture-checks'), '1')
        observer.close()

    @unittest.skipUnless(os.environ.get("XHS_SMS_SDK_FIXTURE"), "官方 SDK 仅由显式仓库外夹具提供")
    def test_unfinished_sdk_request_never_blocks_the_probe_or_becomes_a_cleanup_network_error(self):
        _first, observer, checks, pending = self.official_sdk_check("held")
        for _ in range(100):
            if pending:
                break
            self.page.wait_for_timeout(50)
        self.assertEqual(len(pending), 1)
        self.assertEqual(len(checks), 1)
        observer.close()
        pending[0].abort("failed")
        self.page.wait_for_timeout(100)
        self.assertEqual([event.get("state") for event in checks if event["type"] == "sms_check"], ["response_not_observed"])


if __name__ == "__main__":
    unittest.main()
