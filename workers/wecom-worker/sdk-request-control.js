// Inserted into both pinned SDK bundles at build time. No prototype patching
// or shared timeout mutation at runtime. Calls without requestControl use the
// original SDK path. Inputs and generated bundles are hash-verified at build time.
function tugantryError(kind, errcode) {
    return Object.assign(new Error(kind), { kind, ...(Number.isSafeInteger(errcode) ? { errcode } : {}) });
}
function tugantryCheck(control) {
    if (control.signal?.aborted) throw tugantryError(control.signal.reason?.kind === 'budget_exhausted' ? 'budget_exhausted' : 'aborted');
    if (Number.isFinite(control.deadlineAt) && performance.now() >= control.deadlineAt) throw tugantryError('budget_exhausted');
}
function tugantryMetric(control, phase, outcome, startedAt, errcode) {
    try { control.onMetric?.({ phase, outcome, elapsedMs: Math.max(0, Math.round(performance.now() - startedAt)),
        ...(Number.isSafeInteger(control.chunkIndex) ? { chunkIndex: control.chunkIndex } : {}),
        ...(Number.isFinite(control.queueMs) ? { queueMs: control.queueMs } : {}),
        ...(Number.isFinite(control.writeMs) ? { writeMs: control.writeMs } : {}),
        ...(Number.isFinite(control.bufferedBytes) ? { bufferedBytes: control.bufferedBytes } : {}),
        ...(Number.isSafeInteger(errcode) ? { errcode } : {}) }); } catch { /* Observability must not change delivery. */ }
}
function tugantryRememberLate(manager, reqId, control, phase, startedAt) {
    const entries = manager.tugantryLateAcks ??= new Map();
    if (entries.has(reqId)) clearTimeout(entries.get(reqId).timer);
    if (entries.size >= 1024) {
        const oldest = entries.keys().next().value;
        clearTimeout(entries.get(oldest).timer);
        entries.delete(oldest);
    }
    // Retain only bounded metadata/callback, never frame bodies or file data.
    const onMetric = control.onMetric;
    const timer = setTimeout(() => entries.delete(reqId), 60000);
    timer.unref?.();
    entries.set(reqId, { timer, phase, startedAt, onMetric, chunkIndex: control.chunkIndex });
}
function tugantryHandleLate(manager, reqId, frame) {
    const entry = manager.tugantryLateAcks?.get(reqId);
    if (!entry) return false;
    clearTimeout(entry.timer);
    manager.tugantryLateAcks.delete(reqId);
    tugantryMetric(entry, entry.phase, 'late_ack', entry.startedAt, frame.errcode);
    return true;
}
function tugantrySendReply(manager, reqId, body, cmd, control) {
    const phase = ({ aibot_upload_media_init: 'init', aibot_upload_media_chunk: 'chunk',
        aibot_upload_media_finish: 'finish', aibot_send_msg: 'send' })[cmd];
    if (!phase) return Promise.reject(tugantryError('invalid_control'));
    const ackTimeoutMs = control.ackTimeoutMs ?? 5000;
    const maxAckTimeoutMs = phase === 'send' ? 5000 : 40000;
    if (!Number.isFinite(ackTimeoutMs) || ackTimeoutMs <= 0 || ackTimeoutMs > maxAckTimeoutMs ||
        !Number.isFinite(control.deadlineAt)) return Promise.reject(tugantryError('invalid_control'));
    // Per-request metadata only; never change a shared timeout or retain body data.
    control = { ...control, chunkIndex: phase === 'chunk' ? body.chunk_index : undefined };
    try { tugantryCheck(control); } catch (error) { return Promise.reject(error); }
    return new Promise((resolve, reject) => {
        let settled = false, written = false, seq, ackTimer, deadlineTimer;
        const startedAt = performance.now();
        const item = { frame: { cmd, headers: { req_id: reqId }, body }, started: false };
        const settle = (error, frame, advance = false) => {
            if (settled) return;
            settled = true;
            clearTimeout(ackTimer);
            clearTimeout(deadlineTimer);
            control.signal?.removeEventListener('abort', abort);
            const pending = manager.pendingAcks.get(reqId);
            if (seq !== undefined && pending?.seq === seq) manager.pendingAcks.delete(reqId);
            const queue = manager.replyQueues.get(reqId);
            const wasHead = queue?.[0] === item;
            if (queue) {
                const index = queue.indexOf(item);
                if (index >= 0) queue.splice(index, 1);
                if (!queue.length) manager.replyQueues.delete(reqId);
            }
            if (error && !error.kind) error = tugantryError(Number.isSafeInteger(error.errcode) ? 'ack_rejected' : error instanceof Error ? 'disconnected' : 'invalid_response', error.errcode);
            if (written && error && error.kind !== 'ack_rejected') tugantryRememberLate(manager, reqId, control, phase, startedAt);
            tugantryMetric(control, phase, error?.kind ?? 'success', startedAt, error?.errcode);
            if (error) reject(error); else resolve(frame);
            if (advance && wasHead) queueMicrotask(() => {
                if (!manager.pendingAcks.has(reqId)) manager.processReplyQueue(reqId);
            });
        };
        const abort = () => settle(tugantryError(control.signal?.reason?.kind === 'budget_exhausted' ? 'budget_exhausted' : 'aborted'), undefined, true);
        item.resolve = frame => settle(null, frame);
        item.reject = error => settle(error);
        item.tugantryStart = () => {
            if (item.started || settled) return;
            item.started = true;
            try { tugantryCheck(control); } catch (error) { settle(error, undefined, true); return; }
            const writeStartedAt = performance.now();
            control.queueMs = writeStartedAt - startedAt;
            control.bufferedBytes = manager.ws?.bufferedAmount;
            seq = ++manager.pendingAckSeq;
            ackTimer = setTimeout(() => settle(tugantryError('ack_timeout'), undefined, true), ackTimeoutMs);
            manager.pendingAcks.set(reqId, { resolve: item.resolve, reject: item.reject, timer: ackTimer, seq });
            try {
                manager.send(item.frame, error => {
                    control.writeMs = performance.now() - writeStartedAt;
                    if (error) { settle(tugantryError('disconnected'), undefined, true); return; }
                    tugantryMetric(control, phase, 'written', startedAt);
                });
                written = true;
            }
            catch { settle(tugantryError('disconnected'), undefined, true); }
        };
        const queue = manager.replyQueues.get(reqId) ?? [];
        if (queue.length >= manager.maxReplyQueueSize) { settle(tugantryError('queue_full')); return; }
        queue.push(item);
        manager.replyQueues.set(reqId, queue);
        deadlineTimer = setTimeout(() => settle(tugantryError('budget_exhausted'), undefined, true), Math.max(1, control.deadlineAt - performance.now()));
        control.signal?.addEventListener('abort', abort, { once: true });
        if (control.signal?.aborted) abort();
        else if (queue.length === 1) manager.processReplyQueue(reqId);
    });
}
async function tugantryUploadMedia(client, fileBuffer, options) {
    const failure = new AbortController();
    const parent = options.requestControl;
    const control = { ...parent, signal: parent.signal ? AbortSignal.any([parent.signal, failure.signal]) : failure.signal };
    const chunkSize = 512 * 1024, totalChunks = Math.ceil(fileBuffer.length / chunkSize);
    if (totalChunks < 1 || totalChunks > 100) throw tugantryError('invalid_file');
    const call = async (cmd, body) => {
        tugantryCheck(control);
        return client.wsManager.sendReply(generateReqId(cmd), body, cmd, control);
    };
    const init = await call(WsCmd.UPLOAD_MEDIA_INIT, { type: options.type, filename: options.filename,
        total_size: fileBuffer.length, total_chunks: totalChunks, md5: crypto.createHash('md5').update(fileBuffer).digest('hex') });
    const uploadId = init.body?.upload_id;
    if (!uploadId) throw tugantryError('invalid_response');
    const concurrency = totalChunks <= 4 ? totalChunks : totalChunks <= 10 ? 3 : 2;
    let nextIndex = 0, firstError;
    const uploadChunk = async index => {
        const body = { upload_id: uploadId, chunk_index: index, base64_data: fileBuffer.subarray(index * chunkSize, (index + 1) * chunkSize).toString('base64') };
        // Missing ACK does not prove that a written chunk was lost. Keep the
        // original request pending within the upload deadline; never enqueue a
        // duplicate chunk while the first one may still be in flight.
        await call(WsCmd.UPLOAD_MEDIA_CHUNK, body);
    };
    await Promise.all(Array.from({ length: concurrency }, async () => {
        while (nextIndex < totalChunks && !control.signal.aborted) {
            const index = nextIndex++;
            try { await uploadChunk(index); }
            catch (error) { firstError ??= error; failure.abort(); }
        }
    }));
    if (firstError) throw firstError;
    tugantryCheck(control);
    const finish = await call(WsCmd.UPLOAD_MEDIA_FINISH, { upload_id: uploadId });
    if (!finish.body?.media_id) throw tugantryError('invalid_response');
    return { type: finish.body.type ?? options.type, media_id: finish.body.media_id, created_at: finish.body.created_at ?? new Date().toISOString() };
}
