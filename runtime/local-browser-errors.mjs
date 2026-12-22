// Only fixed codes and hints cross this boundary. Upstream error text can contain
// page contents, selectors, URLs or credentials.
export const localBrowserErrorHints = Object.freeze({
  local_browser_operation_unsupported: "当前连接器不支持这项操作。请核对平台与连接器版本，再读取页面实际状态。",
  local_browser_element_not_found: "当前页面未找到该元素；请根据最新页面内容重新定位。",
  local_browser_element_ambiguous: "该定位匹配了多个元素；请缩小范围。",
  local_browser_selector_invalid: "选择器语法无效；请修正选择器。",
  local_browser_element_not_visible: "目标元素当前不可见。",
  local_browser_element_covered: "目标元素被遮挡。",
  local_browser_frame_changed: "目标子页面（iframe）已刷新或切换，请重新取快照定位后再继续。",
  local_browser_option_state_unverifiable: "无法确认该选项当前的勾选状态，已停止操作，请先读取面板 HTML 核对状态选择器。",
  local_browser_option_state_not_updated: "点击后选项状态未更新为目标值，已停止操作，请先只读核对页面状态，勿盲目重发。",
  local_browser_output_too_large: "返回内容超过读取上限；请读取更小的页面区域。",
  local_browser_timeout: "调用超时；操作结果可能未知，请先核实页面，勿自动重发写操作。",
  local_browser_busy: "连接器正在处理其他操作，本次请求未执行。",
  local_browser_transport_failed: "连接器通信失败；操作结果可能未知，请先核实连接与页面。",
  local_browser_command_failed: "浏览器命令失败；请检查当前页面，勿自动重发写操作。",
  local_browser_invalid_response: "返回了无效结果；不能视为执行成功。",
  local_browser_not_installed: "本机自动化浏览器尚未安装。",
  local_browser_launch_failed: "本机自动化浏览器启动失败。",
  local_browser_target_closed: "目标页面或浏览器已关闭。",
  local_browser_authorization_failed: "连接器授权校验失败。",
  local_browser_unavailable: "本机浏览器服务当前不可用。",
});

const boundaryErrors = new Set([
  "invalid_request", "invalid_local_browser_request", "local_browser_connector_ambiguous",
  "local_browser_download_invalid", "local_browser_screenshot_invalid", "local_browser_screenshot_unavailable",
  "local_computer_shared_task_forbidden", "local_computer_policy_unavailable", "task_not_found",
  "scm_task_context_unavailable", "scm_gateway_unavailable", "integration_operation_disabled",
]);

export function safeLocalBrowserError(code) {
  return typeof code === "string" && (Object.hasOwn(localBrowserErrorHints, code) || boundaryErrors.has(code))
    ? code : "local_browser_command_failed";
}

export function localBrowserTransportError(error) {
  return ["TimeoutError", "AbortError"].includes(error?.name)
    ? "local_browser_timeout" : "local_browser_transport_failed";
}

export function localBrowserResponseError(error) {
  return error?.name === "SyntaxError"
    ? "local_browser_invalid_response" : localBrowserTransportError(error);
}
