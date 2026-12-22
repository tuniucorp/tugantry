"""平台只读观察：仅在额外验证期间显示固定登录页，不读取输入值。"""

import base64
from urllib.parse import urlsplit

MAX_IMAGE_CHARS = 192 * 1024
WIDTH, HEIGHT = 1280, 960


def login_page_allowed(page):
    url = urlsplit(page.url)
    return (url.scheme == "https" and url.netloc == "www.xiaohongshu.com"
            and url.path in {"/login", "/web-login/captcha", "/website-login/captcha"})


def component_counts(page):
    """只保留结构计数，不导出字段、文字、地址或验证码。"""
    result = {"visibleCaptchaRegions": 0, "smsCodeCandidates": 0,
              "visibleInputFields": 0, "initCaptchaFrames": 0,
              "inspectedFrames": 0}
    if not login_page_allowed(page):
        return result
    for frame in page.frames[:16]:
        try:
            if frame != page.main_frame:
                element = frame.frame_element()
                if not element.is_visible():
                    continue
            counts = frame.evaluate("""() => {
              const visible = e => {
                if (!e.checkVisibility({checkOpacity:true,checkVisibilityCSS:true})) return false;
                const r=e.getBoundingClientRect();
                return r.width>0 && r.height>0 && r.bottom>0 && r.right>0 && r.top<innerHeight && r.left<innerWidth;
              };
              const inputs=Array.from(document.querySelectorAll('input')).slice(0,64).filter(visible);
              const sms=inputs.filter(e => (e.getAttribute('autocomplete')||'').toLowerCase()==='one-time-code' ||
                (/验证码|短信|verification|code/i.test(e.placeholder||'') &&
                  ['text','tel','number'].includes(e.type) && !/密码|password/i.test(e.placeholder||'')));
              return {
                visibleCaptchaRegions:Array.from(document.querySelectorAll('[id*="captcha"],[class*="captcha"]')).slice(0,64).filter(visible).length,
                smsCodeCandidates:sms.length,visibleInputFields:inputs.length,
                initCaptchaFrames:typeof window.initCaptcha==='function'?1:0
              };
            }""")
            result["inspectedFrames"] += 1
            for key in result:
                if key != "inspectedFrames":
                    result[key] = min(64, result[key] + int(counts[key]))
        except Exception:
            # 跨帧销毁和导航仅影响本次观察，不生成伪造的零故障结论。
            continue
    return result


def capture_login_observation(page, observation, sequence, sms=None):
    if not observation.verification or observation.completed or observation.failure or observation.session or not login_page_allowed(page):
        return None
    # 已交付的验证码可能仍留在被重新渲染、暂时无法识别的字段中。
    # 未知组件的只读回退也必须遮挡全部输入，不能回显上一轮输入。
    if len(page.frames) > 16:
        return None
    counts = component_counts(page)
    masks = [frame.locator('input,textarea,[contenteditable="true"]') for frame in page.frames]
    options = {"type": "jpeg", "quality": 45, "full_page": False, "timeout": 1000, "mask": masks}
    clip = dict(sms.clip) if sms is not None and sms.clip is not None else None
    challenge_id = sms.challenge_id if clip else None
    if sms is not None and not clip:
        return None
    if clip:
        options.update(clip=clip)
    image = page.screenshot(**options)
    # 截图会分发响应；完成或导航后的图像不得作为验证页发出。
    if observation.completed or observation.failure or observation.session or not login_page_allowed(page):
        return None
    if sms is not None:
        current = sms.observe(page, observation)
        if not current or current["challengeId"] != challenge_id or sms.clip != clip:
            return None
    if len(image) * 4 // 3 + 28 > MAX_IMAGE_CHARS:
        return {"type": "verification_view", "available": False, "reason": "image_too_large", "components": counts}
    width, height = (clip["width"], clip["height"]) if clip else (WIDTH, HEIGHT)
    return {"type": "verification_view", "available": True, "sequence": sequence,
            "width": width, "height": height, "components": counts,
            **({"region": "sms", "challengeId": challenge_id} if clip else {}),
            "image": "data:image/jpeg;base64," + base64.b64encode(image).decode("ascii")}
