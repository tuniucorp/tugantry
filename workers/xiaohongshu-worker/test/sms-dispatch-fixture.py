"""断网进程夹具：原响应观察器通过真实 stdout 交付诊断，不执行登录。"""
import argparse
import importlib.util
import json
from pathlib import Path
from types import SimpleNamespace

parser = argparse.ArgumentParser()
parser.add_argument("--fixture-sms-module", required=True)
parser.add_argument("--fixture-cases", required=True)
parser.add_argument("--fixture-browser", action="store_true")
args, _ = parser.parse_known_args()
spec = importlib.util.spec_from_file_location("sms", args.fixture_sms_module)
sms = importlib.util.module_from_spec(spec)
spec.loader.exec_module(sms)


def emit(value):
    print(json.dumps(value, ensure_ascii=True), flush=True)


emit({"type": "qr", "image": "data:image/png;base64,YWJjZA=="})
emit({"type": "verification", "diagnostics": {"endpoint": "qrcode_status", "httpStatus": 471}})
cases = json.loads(Path(args.fixture_cases).read_text())
if args.fixture_browser:
    spec = importlib.util.spec_from_file_location("browser_tests", Path(__file__).with_name("sms-verification.test.py"))
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    suite = module.BrowserSMSTest
    suite.setUpClass()
    try:
        case = suite("test_official_sdk_send_rejection_is_observed_without_any_input_or_resend")
        case.setUp()
        try:
            _, check, checks, _ = case.official_sdk_check("send_rejected", deliver=False, send_payload=cases[0], dispatch_sink=emit)
            for _ in range(200):
                if any(event["type"] == "sms_dispatch" and event["phase"] == "send" for event in case.dispatch_events):
                    break
                case.page.wait_for_timeout(50)
            for observer in case.dispatch_observers:
                observer.close(True)
            check.close()
            case.assertEqual(case.page.locator("body").get_attribute("data-fixture-inits"), "1")
            case.assertEqual(case.page.locator("body").get_attribute("data-fixture-sends"), "1")
            case.assertEqual(case.page.locator("body").get_attribute("data-fixture-checks"), "0")
            case.assertEqual(checks, [])
        finally:
            case.tearDown()
    finally:
        suite.tearDownClass()
else:
    observer = sms.SMSDispatchObserver(emit)
    for payload in cases:
        request = SimpleNamespace(url="https://edith.xiaohongshu.com/api/redcaptcha/v2/vc/send", method="POST")
        response = SimpleNamespace(request=request, status=200, body=lambda payload=payload: json.dumps(payload).encode())
        request.response = lambda response=response: response
        observer.on_request(request)
        observer.on_finished(request)
        observer.on_finished(request)  # 重复完成通知不得再记录。
    observer.close(True)
