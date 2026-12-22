"""仅供断网测试：保留真实浏览器和 CLI 解析，所有页面响应均由夹具提供。"""

import importlib.util
import json
import time
from contextlib import contextmanager
from pathlib import Path
from urllib.parse import parse_qs, urlparse

import camoufox.sync_api as camoufox_sync

spec = importlib.util.spec_from_file_location(
    "xhs_auth", "/opt/tugantry/xiaohongshu/xhs-auth.py"
)
auth = importlib.util.module_from_spec(spec)
spec.loader.exec_module(auth)
original = camoufox_sync.Camoufox
scenario = Path(__file__).stem.removeprefix("offline-auth-")
if scenario == "mixed":
    scenarios = ["success", "failure", "verification461", "verification471", "signature400", "signature200", "businessfailure", "invalidresponse", "cookieincomplete", "success"]
    counter = Path("/tmp/tugantry-offline-scenario-index")
    index = int(counter.read_text()) if counter.exists() else 0
    scenario = scenarios[index % len(scenarios)]
    counter.write_text(str(index + 1))

html = """<!doctype html><html><head><meta charset="utf-8"></head><body>Offline authorization fixture<script>
async function run() {
  await fetch('/api/sns/web/v1/login/qrcode/create', {method:'POST'});
  await new Promise(resolve => setTimeout(resolve, 4000));
  await fetch('/api/qrcode/userinfo');
  let r=await fetch('/api/sns/web/v1/login/qrcode/status');
  if(r.status===471 && SCENARIO==='recover471') {
    const input=document.createElement('input');input.setAttribute('autocomplete','one-time-code');input.placeholder='短信验证码';document.body.append(input);
    await new Promise(resolve=>setTimeout(resolve,8000));
    await fetch('/api/sns/web/v1/login/qrcode/status');
  }
  if(r.status===471 && (SCENARIO==='sms471'||SCENARIO==='smsquota471')) {
    await fetch('https://edith.xiaohongshu.com/api/redcaptcha/v2/vc/init',{method:'POST'});
    await fetch('https://edith.xiaohongshu.com/api/redcaptcha/v2/vc/send',{method:'POST'});
    const root=document.createElement('div');root.id='fe-captcha-container-fixture';root.className='fe-captcha-app';
    root.innerHTML='<div class="captcha-modal-content" style="position:fixed;left:300px;top:150px;width:400px;height:400px;background:white"><div class="captcha-modal-title">SMS Verification</div><input class="r-input-inner" maxlength="6" placeholder="Please enter verification code" style="width:200px;height:30px"><div class="btn" role="button" style="height:40px">Verify</div></div>';
    document.body.append(root);
    let deliveries=0;
    await new Promise(resolve=>root.querySelector('input').addEventListener('input',event=>{if(event.target.value.length===6){deliveries++;resolve()}}));
    await new Promise(resolve=>setTimeout(resolve,4000));
    await fetch('/api/sns/web/v1/login/qrcode/status?fixtureDeliveries='+deliveries);
    root.remove();
  }
  history.replaceState({}, '', '/explore');
}
run();
</script></body></html>""".replace("SCENARIO", json.dumps(scenario))
sdk_fixture = Path("/fixtures/public-redcaptcha.js")
if sdk_fixture.is_file() and scenario in {"sms471", "smsquota471"}:
    html = html.replace("<body>", '<body><script src="/fixture-redcaptcha.js"></script>', 1)
    begin = html.index("  if(r.status===471 && (SCENARIO") if "  if(r.status===471 && (SCENARIO" in html else html.index("  if(r.status===471 && (" + json.dumps(scenario))
    end = html.index("  history.replaceState", begin)
    html = html[:begin] + """
  if(r.status===471) {
    const post=(url,data)=>fetch(new URL(url,'https://edith.xiaohongshu.com').href,{method:'POST',headers:{'content-type':'application/json'},body:JSON.stringify(data)}).then(r=>r.json());
    window.FeCaptcha.showSmsCaptcha({lang:'en',mode:'popup',verifyType:118,verifyUuid:'offline-fixture',http:{post,get:post},onSuccess:async()=>{
      await fetch('/api/sns/web/v1/login/qrcode/status?fixtureDeliveries=1');
      history.replaceState({},'', '/explore');
    }});
    return;
  }
""" + html[end:]
completion_calls = 0


def respond(route):
    global completion_calls
    path = urlparse(route.request.url).path
    if path == "/fixture-redcaptcha.js":
        route.fulfill(status=200, content_type="application/javascript; charset=utf-8", body=sdk_fixture.read_text())
        return
    if path == "/login":
        route.fulfill(status=200, content_type="text/html; charset=utf-8", body=html)
        return
    if path in {"/api/redcaptcha/v2/vc/init", "/api/redcaptcha/v2/vc/send", "/api/redcaptcha/v2/vc/check"}:
        if route.request.method == "OPTIONS":
            route.fulfill(status=204, headers={"access-control-allow-origin": "*", "access-control-allow-methods": "POST, OPTIONS", "access-control-allow-headers": "content-type"})
            return
        denied = scenario == "smsquota471" and path.endswith("/send")
        route.fulfill(status=200, content_type="application/json", headers={"access-control-allow-origin": "*", "access-control-allow-methods": "POST, OPTIONS", "access-control-allow-headers": "content-type"},
                      body=json.dumps({"code": 40012 if denied else 0, "msg": "Exceeded today's SMS limit." if denied else "", "data": {} if denied else {"receiver": "fixture only", "rid": "offline-rid", "expireSec": 60}}))
        return
    data = {}
    if path == auth.qr_login.QR_CREATE_ENDPOINT:
        data = {"url": "https://offline.invalid/not-a-real-login"}
    elif path == auth.qr_login.QR_USERINFO_ENDPOINT:
        if scenario == "verification461":
            route.fulfill(status=461, body="offline fixture verification")
            return
        if scenario == "signature200":
            route.fulfill(status=200, content_type="application/json", body=json.dumps({"code": 300015, "success": False}))
            return
        data = {"codeStatus": 2}
    elif path == auth.qr_login.QR_STATUS_ENDPOINT:
        completion_calls += 1
        if scenario == "failure":
            route.fulfill(status=500, body="offline fixture failure")
            return
        if scenario in {"verification461", "verification471"}:
            route.fulfill(status=int(scenario[-3:]), body="offline fixture verification")
            return
        if scenario in {"recover471", "sms471", "smsquota471"} and completion_calls == 1:
            route.fulfill(status=471, body="offline fixture verification")
            return
        if scenario == "sms471" and parse_qs(urlparse(route.request.url).query) != {"fixtureDeliveries": ["1"]}:
            route.fulfill(status=500, body="offline input count mismatch")
            return
        if scenario in {"signature400", "signature200", "businessfailure"}:
            code = 12345 if scenario == "businessfailure" else 300015
            route.fulfill(status=400 if scenario == "signature400" else 200, content_type="application/json", body=json.dumps({"code": code, "success": False, "message": "offline verification fixture"}))
            return
        if scenario == "invalidresponse":
            route.fulfill(status=200, body="not JSON")
            return
        data = {"login_info": {"session": "offline-session", "user_id": "offline-user"}}
        if scenario == "cookieincomplete":
            data = {"login_info": {"user_id": "offline-user"}}
    route.fulfill(
        status=200, content_type="application/json", body=json.dumps({"data": data}),
        headers={"Set-Cookie": "web_session=offline-session;Path=/;Secure;SameSite=Lax"} if path == auth.qr_login.QR_STATUS_ENDPOINT and scenario != "cookieincomplete" else {},
    )


class FixtureBrowser:
    def __init__(self, browser):
        self.browser = browser

    def new_page(self):
        page = self.browser.new_page()
        page.route("**/*", respond)
        page.context.add_cookies(
            [
                {
                    "name": "a1",
                    "value": "offline-a1",
                    "domain": ".xiaohongshu.com",
                    "path": "/",
                },
                {
                    "name": "webId",
                    "value": "offline-webid",
                    "domain": ".xiaohongshu.com",
                    "path": "/",
                },
            ]
        )
        return page


@contextmanager
def fixture_camoufox(**kwargs):
    with original(**kwargs) as browser:
        yield FixtureBrowser(browser)


camoufox_sync.Camoufox = fixture_camoufox
# 断网未恢复分支只虚拟推进同一个业务时钟；正式驱动的预算不变。
if scenario in {"verification471", "smsquota471"}:
    original_login, original_emit = auth.browser_qrcode_login, auth.emit
    elapsed = [0]
    denied_at = [None]

    def fixture_emit(event):
        original_emit(event)
        if scenario == "verification471" and event.get("type") == "verification":
            elapsed[0] = 241
        if scenario == "smsquota471" and event.get("type") == "sms_dispatch" and event.get("phase") == "send":
            denied_at[0] = time.monotonic()

    auth.emit = fixture_emit
    auth.browser_qrcode_login = lambda **kwargs: original_login(**kwargs, clock=lambda: time.monotonic() + (241 if denied_at[0] is not None and time.monotonic() - denied_at[0] > 20 else elapsed[0]))
try:
    auth.prepare_process_cleanup()
    auth.main()
except Exception as error:
    auth.emit(auth.failure_event(error))
    raise SystemExit(1) from None
finally:
    auth.reap_children()
