"""本人短信输入：只向已识别的小红书原生短信字段交付一次输入。"""

import json
import math
import queue
import re
import threading
import time
import unicodedata
from uuid import uuid4
from urllib.parse import urlsplit

UUID = re.compile(r"[a-f0-9]{8}(?:-[a-f0-9]{4}){3}-[a-f0-9]{12}\Z")
MESSAGE_MASK = "【已隐藏】"
MESSAGE_LIMIT = 1024
MESSAGE_PRIVATE = r"(?<![a-z])(?:token|cookie|authorization|bearer|session|password|secret|rid|otp|api\s*key|access\s*key)(?![a-z])|令牌|密钥|密码|会话标识|凭证|口令|签名"
MESSAGE_VALUE = re.compile(r"(" + MESSAGE_PRIVATE + r''')(?:(?:【已隐藏】|\s*["']?\s*[:=]\s*["']?|\s+)[^,;.!?，。！？；]*)?''', re.I)
MESSAGE_ADDRESS = re.compile(r"[a-z]{1,12}://[^\s,;!?，。！？；]+|[A-Za-z0-9._%+-]{1,64}@[A-Za-z0-9.-]{1,253}|[a-z\u4e00-\u9fff][a-z0-9\u4e00-\u9fff-]{0,62}(?:\.[a-z0-9\u4e00-\u9fff-]{1,63}){1,8}", re.I)


def safe_message_text(raw):
    """保留业务短句，敏感片段逐段遮挡；Node 在日志边界独立执行同一规则。"""
    text = unicodedata.normalize("NFKC", raw)
    text = "".join(" " if ch.isspace() else ch for ch in text if ch.isspace() or not unicodedata.category(ch).startswith("C"))
    text = " ".join(text.split())
    text = MESSAGE_ADDRESS.sub(MESSAGE_MASK, text)
    text = re.sub(r"(?<![a-z])(cookie|authorization)(?![a-z])\s*[:=]\s*[^.!?。！？]*", lambda match: match[1] + MESSAGE_MASK, text, flags=re.I)
    text = MESSAGE_VALUE.sub(lambda match: match[1] + MESSAGE_MASK if match[0] != match[1] else match[1], text)
    text = re.sub(r"[A-Za-z0-9_/@=\\%-]+", lambda match: MESSAGE_MASK if re.search(r"[0-9_/@=\\%]|[A-Za-z]{20,}", match[0]) else match[0], text)
    # 标点允许引号、连字符和括号；其他表示不携带到日志，不再因此丢弃整句。
    text = MESSAGE_MASK.join(re.sub(r'''[^\u4e00-\u9fffA-Za-z ,.!?;:()'"\-\[\]，。！？；：、（）]+''', MESSAGE_MASK, part) for part in text.split(MESSAGE_MASK))
    return " ".join(text.split())


def message_result(status, reason, **fields):
    return {"upstreamMessageStatus": status, "upstreamMessageStage": "python", "upstreamMessageReason": reason,
            "upstreamMessageOutputBytes": 0, "upstreamMessageTruncated": False, **fields}


def dispatch_error_message(payload):
    """只读取顶层说明；脱敏后有界截断，每个失败分支都有固定原因。"""
    fields = {}
    try:
        source = next((key for key in ("msg", "message") if isinstance(payload.get(key), str) and payload[key].strip()), None)
        if source is None:
            invalid = any(payload.get(key) is not None and not isinstance(payload[key], str) for key in ("msg", "message"))
            return message_result("invalid" if invalid else "missing", "invalid_type" if invalid else "missing")
        fields["upstreamMessageSource"] = source
        raw = payload[source]
        size = len(raw.encode("utf-8"))
        fields["upstreamMessageInputBytes"] = min(size, 65536)
        if size > 65536:
            return message_result("omitted", "input_limit", **fields)
        text = safe_message_text(raw)
        if not re.search(r"[\u4e00-\u9fffA-Za-z]", text.replace(MESSAGE_MASK, "")):
            return message_result("omitted", "no_readable_text", **fields)
        normalized = unicodedata.normalize("NFKC", raw)
        normalized = " ".join("".join(" " if ch.isspace() else ch for ch in normalized if ch.isspace() or not unicodedata.category(ch).startswith("C")).split())
        reason = "sensitive_redacted" if text != normalized else "normalized" if text != raw else "complete"
        # 先处理整段，再按 UTF-8 预算截断；遮挡占位符作为整体，不能截成半个。
        if len(text.encode("utf-8")) > MESSAGE_LIMIT:
            parts, used = [], 0
            for part in re.findall(MESSAGE_MASK + r"|.", text):
                used += len(part.encode("utf-8"))
                if used > MESSAGE_LIMIT:
                    break
                parts.append(part)
            text = "".join(parts).rstrip()
            fields["upstreamMessageTruncated"] = True
            reason = "truncated"
        return message_result("recorded" if reason == "complete" else "redacted", reason,
                              **{**fields, "upstreamMessage": text, "upstreamMessageOutputBytes": len(text.encode("utf-8"))})
    except UnicodeError:
        return message_result("unavailable", "invalid_encoding", **fields)
    except Exception:
        return message_result("unavailable", "extraction_error", **fields)


def response_result(request, accepted_state, include_response_id=False, include_error_message=False):
    """只在 requestfinished 后读取有界响应；原始正文始终不输出。"""
    result = {"state": "unavailable"}
    try:
        response = request.response()
        if response is None or response.request is not request:
            return result
        status = response.status
        if type(status) is not int or not 100 <= status <= 599:
            return result
        result["httpStatus"] = status
        if not 200 <= status < 300:
            return {"state": "http_error", "httpStatus": status}
        body = response.body()
        if len(body) > 64 * 1024:
            return result
        payload = json.loads(body)
        body = b""
        code = payload.get("code") if isinstance(payload, dict) else None
        response_id = payload.get("data", {}).get("rid") if include_response_id and isinstance(payload, dict) and isinstance(payload.get("data"), dict) else None
        if type(code) is int and -(2 ** 31) <= code < 2 ** 31:
            result.update(state=accepted_state if code == 0 else "rejected", upstreamCode=code)
            if include_response_id:
                result["responseIdPresent"] = isinstance(response_id, str) and bool(response_id)
            if include_error_message and code != 0:
                # 说明提取异常不能丢失已确认的 HTTP／业务结果。
                result.update(message_result("unavailable", "extraction_error"))
                result.update(dispatch_error_message(payload))
        payload = None
    except Exception:
        pass
    return result


class SMSCheckObserver:
    """只观察原 SDK 与登录请求；诊断不等待网络、不改变授权结果。"""
    def __init__(self, on_event, login_state=None, login_status_path=""):
        self.on_event, self.login_state = on_event, login_state
        self.login_status_path = login_status_path
        self.pending, self.request, self.window = "", None, None
        self.login_requests = []
        self.closed = False

    def publish(self, event):
        try:
            self.on_event(event)
        except Exception:
            pass

    def arm(self, challenge_id):
        if self.closed or not isinstance(challenge_id, str) or not UUID.fullmatch(challenge_id):
            return
        self.finish()
        self.checkpoint()
        self.pending = challenge_id
        if self.login_state is not None:
            self.window = {"challengeId": challenge_id, "sequence": self.login_state.sequence,
                           "completionRequestObserved": False, "completionResponseObserved": False}

    def finish(self):
        if self.pending:
            self.result({"state": "response_not_observed" if self.request is not None else "no_request_observed"})

    def checkpoint(self):
        window, self.window = self.window, None
        self.login_requests.clear()
        if window is None:
            return
        state = self.login_state
        baseline = window.pop("sequence")
        fresh = bool(state.session and state.session_sequence > max(baseline, state.qr_sequence, state.verification_sequence))
        self.publish({"type": "sms_login_checkpoint", **window,
                      "freshSessionObserved": fresh, "cookiesMatched": bool(state.success)})

    def close(self):
        if self.closed:
            return
        self.closed = True
        self.finish()
        self.checkpoint()

    def login_request(self, request, url):
        return (self.window is not None and request.method == "GET" and url.scheme == "https"
                and url.netloc in {"www.xiaohongshu.com", "edith.xiaohongshu.com"}
                and url.path == self.login_status_path)

    def on_request(self, request):
        if self.closed:
            return
        try:
            url = urlsplit(request.url)
            if self.login_request(request, url):
                self.window["completionRequestObserved"] = True
                if len(self.login_requests) < 16:
                    self.login_requests.append(request)
            if (not self.pending or self.request is not None or request.method != "POST"
                    or url.scheme != "https" or url.netloc != "edith.xiaohongshu.com"
                    or url.path != "/api/redcaptcha/v2/vc/check"):
                return
            self.request = request
            self.publish({"type": "sms_check_started", "challengeId": self.pending})
        except Exception:
            pass

    def result(self, value):
        challenge_id, self.pending, self.request = self.pending, "", None
        self.publish({"type": "sms_check", "challengeId": challenge_id, **value})

    def on_failed(self, request):
        if not self.closed and self.pending and request is self.request:
            self.result({"state": "network_error"})
        self.login_requests = [known for known in self.login_requests if known is not request]

    def on_finished(self, request):
        if self.closed:
            return
        if self.window is not None and any(known is request for known in self.login_requests):
            self.login_requests = [known for known in self.login_requests if known is not request]
            self.window["completionResponseObserved"] = True
        if not self.pending or request is not self.request:
            return
        # requestfinished 已确认响应体结束；不在 response（仅响应头到达）时等待 body。
        self.result(response_result(request, "passed"))


class SMSDispatchState:
    """输入资格只来自最近一次原请求的完成结果；初始化不授予资格。"""
    def __init__(self):
        self.latest = None
        self.accepted = False

    def observe(self, event):
        key = (event.get("phase"), event.get("requestAttempt"))
        if event.get("type") == "sms_dispatch_started":
            self.latest, self.accepted = key, False
        elif event.get("type") == "sms_dispatch" and key == self.latest:
            self.accepted = (key[0] == "send" and event.get("state") == "accepted"
                             and type(event.get("upstreamCode")) is int and event["upstreamCode"] == 0
                             and type(event.get("httpStatus")) is int and 200 <= event["httpStatus"] < 300)


class SMSDispatchObserver:
    """分别观察原 SDK 初始化与发送；受理不表示手机实收。"""
    def __init__(self, on_event, phase="send"):
        if phase not in {"init", "send"}:
            raise ValueError("invalid SMS phase")
        self.phase = phase
        self.on_event = on_event
        self.requests = []
        self.closed = False

    def publish(self, event):
        try:
            self.on_event(event)
        except Exception:
            pass

    def on_request(self, request):
        if self.closed or len(self.requests) >= 64:
            return
        try:
            url = urlsplit(request.url)
            if (request.method != "POST" or url.scheme != "https"
                    or url.netloc != "edith.xiaohongshu.com"
                    or url.path != "/api/redcaptcha/v2/vc/" + self.phase
                    or any(item["request"] is request for item in self.requests)):
                return
            item = {"request": request, "requestAttempt": len(self.requests) + 1, "finished": False}
            self.requests.append(item)
            self.publish({"type": "sms_dispatch_started", "phase": self.phase, "requestAttempt": item["requestAttempt"]})
        except Exception:
            pass

    def pending(self, request):
        return next((item for item in self.requests if item["request"] is request and not item["finished"]), None)

    def result(self, item, value):
        item["finished"] = True
        self.publish({"type": "sms_dispatch", "phase": self.phase, "requestAttempt": item["requestAttempt"], **value})

    def on_finished(self, request):
        if not self.closed and (item := self.pending(request)) is not None:
            self.result(item, response_result(request, "accepted", include_response_id=True, include_error_message=True))

    def on_failed(self, request):
        if not self.closed and (item := self.pending(request)) is not None:
            self.result(item, {"state": "network_error"})

    def close(self, verification_seen=False):
        if self.closed:
            return
        self.closed = True
        if not self.requests and verification_seen:
            self.publish({"type": "sms_dispatch", "phase": self.phase, "requestAttempt": 0, "state": "no_request_observed"})
        for item in self.requests:
            if not item["finished"]:
                self.result(item, {"state": "response_not_observed"})
        self.requests.clear()


class InputMailbox:
    """读取线程只解析有界消息，不调用浏览器，也不打印输入或异常。"""
    def __init__(self, stream):
        self.messages = queue.Queue(maxsize=1)
        self.closed = threading.Event()
        self.admission = threading.Lock()
        threading.Thread(target=self._read, args=(getattr(stream, "buffer", stream),), daemon=True).start()

    def _read(self, stream):
        try:
            while not self.closed.is_set():
                line = stream.readline(1025)
                if not line or len(line) > 1024:
                    return
                if isinstance(line, bytes):
                    line = line.decode("utf-8")
                if not line.endswith("\n"):
                    return
                value = json.loads(line)
                line = ""
                if (not isinstance(value, dict) or set(value) != {"type", "submissionId", "challengeId", "code"}
                        or value["type"] != "submit_sms"
                        or not all(isinstance(value[k], str) and UUID.fullmatch(value[k]) for k in ("submissionId", "challengeId"))
                        or not isinstance(value["code"], str) or not re.fullmatch(r"[0-9]{6}", value["code"])):
                    return
                with self.admission:
                    if self.closed.is_set():
                        return
                    self.messages.put_nowait(value)
                value = None
        except Exception:
            return

    def take(self):
        try:
            return self.messages.get_nowait()
        except queue.Empty:
            return None

    def close(self):
        with self.admission:
            self.closed.set()
            while self.take() is not None:
                pass


# 来自 2026-10-20 实际短信弹窗及同日官方 SDK 的组件结构。
# 不读取输入值、手机号、验证标识、响应或 Cookie；只返回 DOM 引用和静态判断。
BINDING = r"""() => {
  if (location.origin !== 'https://www.xiaohongshu.com' ||
      !['/login','/web-login/captcha','/website-login/captcha'].includes(location.pathname)) return null;
  const visible = e => {
    if (!e || !e.isConnected || !e.checkVisibility({checkOpacity:true,checkVisibilityCSS:true})) return false;
    const r=e.getBoundingClientRect();
    return r.width>0 && r.height>0 && r.top>=0 && r.left>=0 && r.bottom<=innerHeight && r.right<=innerWidth;
  };
  const roots=[...document.querySelectorAll('[id^="fe-captcha-container-"].fe-captcha-app')]
    .filter(e=>e.isConnected&&[...e.querySelectorAll('.captcha-modal-content')].some(visible));
  if (roots.length!==1) return null;
  const root=roots[0], dialogs=[...root.querySelectorAll('.captcha-modal-content')].filter(visible);
  if (dialogs.length!==1) return null;
  const dialog=dialogs[0], title=dialog.querySelector('.captcha-modal-title');
  if (!visible(title) || !['SMS Verification','短信验证码验证'].includes(title.textContent.trim())) return null;
  const inputs=[...dialog.querySelectorAll('input')].filter(visible);
  if (inputs.length!==1) return null;
  const input=inputs[0];
  if (!['text','tel'].includes(input.type) || input.maxLength!==6 ||
      !input.classList.contains('r-input-inner') ||
      !['Please enter verification code','请输入验证码'].includes(input.getAttribute('placeholder'))) return null;
  const buttons=[...dialog.querySelectorAll('.btn[role="button"]')].filter(e=>visible(e)&&['Verify','验证','Verifying...','验证中'].includes(e.textContent.trim()));
  if (buttons.length!==1) return null;
  const rect=dialog.getBoundingClientRect();
  if (rect.width<200 || rect.width>640 || rect.height<150 || rect.height>720) return null;
  return {root,dialog,input,button:buttons[0]};
}"""


class SMSVerification:
    def __init__(self):
        self.binding = None
        self.challenge_id = ""
        self.used = False
        self.submitted_at = 0
        self.meta = None
        self.clip = None

    def clear(self):
        if self.binding is not None:
            try:
                self.binding.dispose()
            except Exception:
                pass
        self.binding, self.meta, self.clip = None, None, None
        self.challenge_id = ""
        self.used = False

    def observe(self, page, state, clock=time.monotonic):
        if not state.verification or state.completed or state.failure or state.session:
            self.clear()
            return None
        candidate = None
        try:
            candidate = page.main_frame.evaluate_handle(BINDING)
            meta = candidate.evaluate("""b=>b && ({ready:!b.input.readOnly&&!b.input.disabled,
              error:[...b.dialog.querySelectorAll('.error-box')].some(e=>e.checkVisibility({checkOpacity:true,checkVisibilityCSS:true})),
              x:b.dialog.getBoundingClientRect().x,y:b.dialog.getBoundingClientRect().y,
              width:b.dialog.getBoundingClientRect().width,height:b.dialog.getBoundingClientRect().height})""")
            if meta is None:
                candidate.dispose()
                # 暂时隐藏或无法识别不等于新组件；保留原引用及已消费代次，
                # 防止同一字段重新出现后获得第二次交付资格。
                self.meta, self.clip = None, None
                return None
            same = self.binding is not None and self.binding.evaluate("(a,b)=>a.root===b.root&&a.input===b.input&&a.dialog===b.dialog&&a.button===b.button", candidate)
            if not same:
                self.clear()
                self.binding, candidate = candidate, None
                self.challenge_id = str(uuid4())
            else:
                candidate.dispose()
                candidate = None
            if self.used and meta["ready"] and meta["error"] and clock() - self.submitted_at >= 1:
                # 只在 SDK 已结束检查并显示错误后，允许本人显式提交新一轮输入。
                self.challenge_id, self.used = str(uuid4()), False
            self.clip = {"x": math.floor(meta["x"]), "y": math.floor(meta["y"]),
                         "width": math.ceil(meta["x"] + meta["width"]) - math.floor(meta["x"]),
                         "height": math.ceil(meta["y"] + meta["height"]) - math.floor(meta["y"])}
            self.meta = {"challengeId": self.challenge_id, "ready": bool(meta["ready"] and not self.used),
                         "submitted": self.used, "retry": bool(meta["error"])}
            return self.meta
        except Exception:
            if candidate is not None:
                try:
                    candidate.dispose()
                except Exception:
                    pass
            self.clear()
            return None

    def deliver(self, page, state, challenge_id, code, deadline, clock=time.monotonic, before_input=lambda: None, can_submit=lambda: False):
        if not isinstance(code, str) or not re.fullmatch(r"[0-9]{6}", code) or clock() >= deadline or not can_submit():
            return False
        self.observe(page, state, clock)
        if (clock() >= deadline or state.completed or state.failure or state.session
                or not self.meta or not self.meta["ready"] or challenge_id != self.challenge_id or not can_submit()):
            return False
        self.used, self.submitted_at = True, clock()
        self.meta["ready"], self.meta["submitted"] = False, True
        try:
            before_input()
            # 在同一个 JS 任务内复核原 DOM 引用、固定页面和组件，然后交付输入。
            # 官方 SDK 会在第六位输入时自行提交；不再点击 Verify，不调用校验 API。
            return self.binding.evaluate("""(previous,command) => {
              const current=(""" + BINDING + """)();
              if (Date.now()>=command.expiresAt || !current || current.root!==previous.root || current.input!==previous.input ||
                  current.dialog!==previous.dialog || current.button!==previous.button || current.input.readOnly || current.input.disabled) return false;
              const setter=Object.getOwnPropertyDescriptor(HTMLInputElement.prototype,'value').set;
              setter.call(current.input,command.code);
              current.input.dispatchEvent(new Event('input',{bubbles:true}));
              return true;
            }""", {"code": code, "expiresAt": int((time.time() + deadline - clock()) * 1000)}) is True
        except Exception:
            return False
        finally:
            code = ""
