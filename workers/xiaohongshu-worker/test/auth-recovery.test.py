"""原会话续接回归；真实浏览器只访问断网合成夹具，不自动完成真实验证。"""

import importlib.util
import json
import os
from pathlib import Path
from contextlib import contextmanager
import time
from types import SimpleNamespace
import unittest
from unittest.mock import patch
from urllib.parse import urlsplit

adapter = os.environ.get("XHS_AUTH_ADAPTER") or str(Path(__file__).parents[3] / "runtime/xhs-auth.py")
spec = importlib.util.spec_from_file_location("xhs_recovery", adapter)
auth = importlib.util.module_from_spec(spec)
spec.loader.exec_module(auth)


class Response:
    def __init__(self, status=200, data=None, endpoint=None, code=0):
        self.url = "https://www.xiaohongshu.com" + (endpoint or auth.qr_login.QR_STATUS_ENDPOINT)
        self.request = SimpleNamespace(method="POST" if endpoint == auth.qr_login.QR_CREATE_ENDPOINT else "GET")
        self.status = status
        self.data = {"code": code, "data": data or {}}

    def body(self):
        return json.dumps(self.data).encode()


def cookies(session="fixture-session", domain=".xiaohongshu.com"):
    return [{"name": name, "value": value, "domain": domain, "path": "/"}
            for name, value in [("a1", "fixture-a1"), ("webId", "fixture-webid"), ("web_session", session)]]


class RecoveryTest(unittest.TestCase):
    def setUp(self):
        self.events = []
        self.emitter = patch.object(auth, "emit", self.events.append)
        self.emitter.start()
        auth.RESPONSES = self.responses = auth.RecoverableLoginResponses()

    def tearDown(self):
        self.emitter.stop()

    def start(self):
        self.responses.observe(Response(data={"url": "https://offline.invalid/fixture"}, endpoint=auth.qr_login.QR_CREATE_ENDPOINT))

    def complete(self):
        self.responses.observe(Response(data={"login_info": {"session": "fixture-session"}}))

    def test_only_completion_challenges_after_a_new_qr_can_wait(self):
        self.responses.observe(Response(471))
        self.assertEqual(self.responses.failure.error, "verification_required")
        self.assertIsNone(self.responses.verification)
        auth.RESPONSES = self.responses = auth.RecoverableLoginResponses()
        self.start()
        for status in [471, 471, 461]:
            self.responses.observe(Response(status))
        self.assertIsNone(self.responses.failure)
        self.assertFalse(self.responses.metadata()["recoveredAfterVerification"])
        self.assertEqual(len([e for e in self.events if e["type"] == "verification"]), 1)
        self.assertIsNone(self.responses.matching_cookies(cookies()))

    def test_cookie_proof_is_fresh_domain_bound_and_complete(self):
        self.start()
        self.responses.observe(Response(471))
        self.complete()
        self.assertIsNotNone(self.responses.matching_cookies(cookies()))
        for raw in [cookies("old-session"), cookies(domain="xiaohongshu.com.evil.invalid"), cookies()[:2],
                    cookies() + [{"name": "web_session", "value": "other", "domain": "www.xiaohongshu.com"}]]:
            self.assertIsNone(self.responses.matching_cookies(raw))

    def test_stale_completion_and_reentrant_verification_cannot_pass(self):
        self.start()
        old = Response(data={"login_info": {"session": "fixture-session"}})
        original = old.body
        old.body = lambda: (self.responses.observe(Response(471)), original())[1]
        self.responses.observe(old)
        self.assertIsNone(self.responses.matching_cookies(cookies()))
        self.complete()
        self.assertIsNotNone(self.responses.matching_cookies(cookies()))
        self.responses.observe(Response(471))
        self.assertIsNone(self.responses.matching_cookies(cookies()))

    def test_hard_failure_cannot_be_cleared_by_late_success(self):
        self.start()
        self.responses.observe(Response(471))
        self.responses.observe(Response(code=300015))
        self.complete()
        self.assertEqual(self.responses.failure.error, "signature_verification_failed")
        self.assertIsNone(self.responses.matching_cookies(cookies()))

    def test_reentrant_hard_failure_retains_the_matching_metadata(self):
        self.start()
        outer = Response(data={"login_info": {"session": "fixture-session"}})
        original = outer.body
        outer.body = lambda: (self.responses.observe(Response(500)), original())[1]
        self.responses.observe(outer)
        self.assertEqual(self.responses.failure.error, "upstream_api_error")
        self.assertEqual(self.responses.diagnostics["httpStatus"], 500)

    def test_a_second_qr_ends_the_original_attempt(self):
        self.start()
        self.start()
        self.complete()
        self.assertEqual(self.responses.failure.error, "qr_expired")
        self.assertIsNone(self.responses.matching_cookies(cookies()))

    def test_untrusted_endpoints_and_other_challenges_are_not_recovered(self):
        self.start()
        unrelated = Response(471)
        unrelated.url = "https://www.xiaohongshu.com.evil.invalid" + auth.qr_login.QR_STATUS_ENDPOINT
        self.responses.observe(unrelated)
        self.assertIsNone(self.responses.verification)
        self.responses.observe(Response(471, endpoint=auth.qr_login.QR_USERINFO_ENDPOINT))
        self.assertEqual(self.responses.failure.error, "verification_required")

    def test_terminal_freeze_ignores_browser_close_responses(self):
        self.start()
        self.responses.completed = True
        count = len(self.events)
        self.responses.observe(Response(471))
        self.complete()
        self.assertEqual(len(self.events), count)
        self.assertEqual(self.responses.session, "")
        self.assertFalse(self.responses.metadata()["recoveredAfterVerification"])


@unittest.skipUnless(os.environ.get("XHS_RECOVERY_BROWSER_TEST") == "1", "显式启用真实固定浏览器断网回归")
class BrowserRecoveryTest(unittest.TestCase):
    def run_fixture(self, scenario, observe=False, sms_diagnostics=False):
        events, calls, held_routes = [], [], []
        offset = [0]
        commands = []
        channel = SimpleNamespace(take=lambda: commands.pop(0) if commands else None, close=commands.clear)
        original = auth.camoufox_sync.Camoufox
        html = """<!doctype html><html><meta charset="utf-8"><body><script>
        async function run(){
          await fetch('/api/sns/web/v1/login/qrcode/create',{method:'POST'});
          await new Promise(r=>setTimeout(r,150));
          await fetch('/api/qrcode/userinfo');
          if(SCENARIO==='observation'){
            const box=document.createElement('div');box.className='captcha-root';
            const input=document.createElement('input');input.setAttribute('autocomplete','one-time-code');input.placeholder='短信验证码';
            box.append(input);document.body.append(box);
          }
          let r=await fetch('/api/sns/web/v1/login/qrcode/status');
          if(SCENARIO==='sms_pending'){
            await fetch('https://edith.xiaohongshu.com/api/redcaptcha/v2/vc/init',{method:'POST'});
            await fetch('https://edith.xiaohongshu.com/api/redcaptcha/v2/vc/send',{method:'POST'});
            const root=document.createElement('div');root.id='fe-captcha-container-fixture';root.className='fe-captcha-app';
            root.innerHTML='<div class="captcha-modal-content" style="position:fixed;left:300px;top:150px;width:400px;height:400px;background:white"><div class="captcha-modal-title">SMS Verification</div><input class="r-input-inner" maxlength="6" placeholder="Please enter verification code" style="width:200px;height:30px"><div class="btn" role="button" style="height:40px;width:200px">Verify</div></div>';
            document.body.append(root);
            root.querySelector('input').addEventListener('input',()=>fetch('https://edith.xiaohongshu.com/api/redcaptcha/v2/vc/check',{method:'POST'}));
          }
          if(r.status===471 && ['recover','signature'].includes(SCENARIO)){
            await new Promise(r=>setTimeout(r,150));
            await fetch('/api/sns/web/v1/login/qrcode/status');
          }
          if(SCENARIO==='errorpage') history.replaceState({},'', '/website-login/error');
        }run();</script></body></html>""".replace("SCENARIO", json.dumps(scenario))

        def respond(route):
            path = urlsplit(route.request.url).path
            if path == "/api/redcaptcha/v2/vc/check":
                held_routes.append(route)
                return  # 响应保持未结束，驱动仍必须按原预算退出。
            if path == "/login":
                route.fulfill(status=200, content_type="text/html", body=html)
                return
            data, status, code, headers = ({"rid": "offline-rid"} if path.startswith("/api/redcaptcha/v2/vc/") else {}), 200, 0, {}
            if path == auth.qr_login.QR_CREATE_ENDPOINT:
                data = {"url": "https://offline.invalid/not-a-real-login"}
            elif path == auth.qr_login.QR_USERINFO_ENDPOINT:
                data = {"codeStatus": 2}
            elif path == auth.qr_login.QR_STATUS_ENDPOINT:
                calls.append(path)
                if scenario in {"recover", "signature", "unresolved", "errorpage", "observation", "sms_pending"} and len(calls) == 1:
                    status = 471
                elif scenario == "signature":
                    code = 300015
                else:
                    data = {"login_info": {"session": "fixture-session"}}
                    headers["Set-Cookie"] = "web_session=" + ("wrong" if scenario == "wrongcookie" else "fixture-session") + ";Path=/;Secure;SameSite=Lax"
            route.fulfill(status=status, content_type="application/json", headers=headers, body=json.dumps({"code": code, "data": data}))

        class Browser:
            def __init__(self, browser):
                self.browser = browser

            def new_page(self):
                page = self.browser.new_page()
                page.route("**/*", respond)
                page.context.add_cookies(cookies()[:2])
                return page

        @contextmanager
        def fixture(**kwargs):
            with original(**kwargs) as browser:
                try:
                    yield Browser(browser)
                finally:
                    # 驱动已冻结诊断，再结束本地夹具的挂起路由。
                    for route in held_routes:
                        route.abort("failed")

        def emit(event):
            events.append(event)
            if event["type"] == "sms_challenge" and (event.get("challenge") or {}).get("ready") and scenario == "sms_pending":
                commands.append({"challengeId": event["challenge"]["challengeId"], "submissionId": "00000000-0000-4000-8000-000000000001", "code": "000123"})
            if event["type"] == "sms_check_started" and scenario == "sms_pending":
                offset[0] = 60
            if event["type"] == "verification" and scenario == "unresolved":
                offset[0] = 60
            if event["type"] == "verification_view" and event.get("available") and scenario == "observation":
                offset[0] = 60

        # Wrong-cookie timeout uses the same fixed deadline, with a virtual clock
        # advance after the browser has received that cookie.
        original_match = auth.RecoverableLoginResponses.matching_cookies

        def matching(responses, raw):
            result = original_match(responses, raw)
            if scenario == "wrongcookie" and any(c.get("name") == "web_session" for c in raw):
                offset[0] = 60
            return result

        result, error = None, None
        with patch.object(auth.camoufox_sync, "Camoufox", fixture), patch.object(auth, "emit", emit), patch.object(auth.RecoverableLoginResponses, "matching_cookies", matching):
            try:
                result = auth.browser_qrcode_login(timeout_s=40, clock=lambda: time.monotonic() + offset[0], observe_verification=observe or sms_diagnostics, allow_sms_input=sms_diagnostics, input_channel=channel)
            except Exception as exc:
                error = auth.safe_error(exc)
        self.assertEqual(auth.RESPONSES.session, "")
        self.assertTrue(auth.RESPONSES.completed)
        self.assertFalse((Path(os.environ["HOME"]) / ".xiaohongshu-cli/cookies.json").exists())
        # Never include fixture credentials or QR pixels in assertion output.
        safe = [{k: v for k, v in e.items() if k != "image"} for e in events]
        self.assertNotIn("fixture-session", json.dumps(safe))
        self.assertNotIn("000123", json.dumps(safe))
        self.sms_events = [event for event in safe if event["type"] in {"sms_check_started", "sms_check", "sms_login_checkpoint", "sms_result"}]
        self.observed_views = [e for e in safe if e["type"] == "verification_view" and e.get("available")]
        return result is not None, error, len(calls), dict(auth.RESPONSES.diagnostics)

    def test_normal_login(self):
        success, error, calls, diagnostics = self.run_fixture("normal")
        self.assertTrue(success)
        self.assertIsNone(error)
        self.assertEqual(calls, 1)
        self.assertFalse(diagnostics["verificationSeen"])

    def test_471_resumes_only_from_the_website_request(self):
        success, error, calls, diagnostics = self.run_fixture("recover")
        self.assertTrue(success)
        self.assertIsNone(error)
        self.assertEqual(calls, 2)
        self.assertTrue(diagnostics["recoveredAfterVerification"])

    def test_unresolved_471_has_no_extra_completion_request(self):
        success, error, calls, diagnostics = self.run_fixture("unresolved")
        self.assertFalse(success)
        self.assertEqual(error, "verification_required")
        self.assertEqual(calls, 1)
        self.assertFalse(diagnostics["recoveredAfterVerification"])

    def test_hard_failure_after_471(self):
        success, error, calls, diagnostics = self.run_fixture("signature")
        self.assertFalse(success)
        self.assertEqual(error, "signature_verification_failed")
        self.assertEqual(calls, 2)
        self.assertFalse(diagnostics["recoveredAfterVerification"])

    def test_cookie_mismatch_is_not_a_success(self):
        success, error, calls, _ = self.run_fixture("wrongcookie")
        self.assertFalse(success)
        self.assertEqual(error, "cookie_incomplete")
        self.assertEqual(calls, 1)

    def test_site_error_page_stops_without_replay(self):
        success, error, calls, diagnostics = self.run_fixture("errorpage")
        self.assertFalse(success)
        self.assertEqual(error, "verification_required")
        self.assertEqual(calls, 1)
        self.assertEqual(diagnostics["pageKind"], "error")

    def test_observation_mode_emits_only_the_challenged_login_picture(self):
        success, error, calls, diagnostics = self.run_fixture("observation", observe=True)
        self.assertFalse(success)
        self.assertEqual(error, "verification_required")
        self.assertEqual(calls, 1)
        self.assertTrue(self.observed_views)
        self.assertEqual(self.observed_views[0]["components"]["smsCodeCandidates"], 1)
        self.assertFalse(diagnostics["recoveredAfterVerification"])

    def test_observation_mode_does_not_capture_normal_qr_or_authenticated_pages(self):
        success, error, calls, _ = self.run_fixture("normal", observe=True)
        self.assertTrue(success)
        self.assertIsNone(error)
        self.assertEqual(calls, 1)
        self.assertFalse(self.observed_views)

    def test_enabling_sms_diagnostics_preserves_normal_login_and_unresolved_verification(self):
        for scenario, expected in [("normal", (True, None)), ("unresolved", (False, "verification_required"))]:
            with self.subTest(scenario=scenario):
                success, error, calls, _diagnostics = self.run_fixture(scenario, sms_diagnostics=True)
                self.assertEqual((success, error), expected)
                self.assertEqual(calls, 1)
                self.assertFalse(self.sms_events)

    def test_pending_sms_request_does_not_extend_the_deadline_or_turn_cleanup_into_network_failure(self):
        success, error, calls, _diagnostics = self.run_fixture("sms_pending", sms_diagnostics=True)
        self.assertFalse(success)
        self.assertEqual(error, "verification_required")
        self.assertEqual(calls, 1)
        self.assertEqual([event["state"] for event in self.sms_events if event["type"] == "sms_check"], ["response_not_observed"])
        checkpoint = [event for event in self.sms_events if event["type"] == "sms_login_checkpoint"]
        self.assertEqual(len(checkpoint), 1)
        self.assertFalse(checkpoint[0]["freshSessionObserved"])
        self.assertFalse(checkpoint[0]["cookiesMatched"])


if __name__ == "__main__":
    unittest.main()
