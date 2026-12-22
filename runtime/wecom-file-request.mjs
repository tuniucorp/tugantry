// File delivery has an external side effect: absent/invalid receipts are unknown,
// including failures while reading a response body after HTTP headers arrived.
export async function requestWeComFileResult(url, options) {
  let response, body;
  try {
    response = await fetch(url, options);
    body = await response.json();
  } catch { throw new Error("wecom_file_result_unknown"); }
  if (!response.ok) {
    if (typeof body?.error === "string" && /^[a-z][a-z0-9_]{0,95}$/u.test(body.error)) throw new Error(body.error);
    throw new Error("wecom_file_result_unknown");
  }
  if (body?.status !== "success" || typeof body.operationId !== "string" || !body.operationId || body.target !== "self") {
    throw new Error("wecom_file_result_unknown");
  }
  return body;
}

export async function withWeComFileRequest(req, res, execute) {
  const controller = new AbortController();
  const abort = () => controller.abort();
  const closed = () => { if (!res.writableFinished) abort(); };
  req.once("aborted", abort);
  res.once("close", closed);
  if (req.aborted || res.destroyed) abort();
  const timer = setTimeout(abort, 60_000);
  try { return await execute(controller.signal); }
  finally {
    clearTimeout(timer);
    req.off("aborted", abort);
    res.off("close", closed);
  }
}
