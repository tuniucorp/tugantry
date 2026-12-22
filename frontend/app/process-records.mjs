import { parseCompactionEvent } from "./context-usage.mjs";

// Shared workspace process projection; storage and authorization remain caller-owned.
export function updateLastAssistant(messages, update, createAfterGuidance = true) {
    let projected = messages;
    const latest = projected.at(-1);
    if (createAfterGuidance && latest?.role === "user" && latest.guidance) {
        projected = [...projected, { id: `${latest.id}:assistant`, role: "assistant", kind: "agent", text: "", createdAt: latest.createdAt, engine: latest.engine }];
    }
    return projected.map((message, index) => index === projected.length - 1 && message.role === "assistant" ? update(message) : message);
}
export function startThinking(messages) {
    return updateLastAssistant(messages, (message) => {
        const process = (message.process || []).map((step) => step.type === "thinking" && step.active ? { ...step, active: false } : step);
        return { ...message, process: [...process, { type: "thinking", id: `thinking-${process.length + 1}`, text: "", active: true }] };
    });
}
export function appendThinking(messages, delta) {
    if (typeof delta !== "string")
        return messages;
    return updateLastAssistant(messages, (message) => {
        const process = [...(message.process || [])];
        let index = process.length - 1;
        const current = process[index];
        if (!current || current.type !== "thinking" || !current.active) {
            index = process.length;
            process.push({ type: "thinking", id: `thinking-${process.length + 1}`, text: "", active: true });
        }
        const step = process[index];
        process[index] = { ...step, text: step.text + delta };
        return { ...message, process };
    });
}
export function endThinking(messages) {
    return updateLastAssistant(messages, (message) => ({ ...message, process: message.process?.flatMap((step) => {
            if (step.type !== "thinking" || !step.active)
                return [step];
            return step.text ? [{ ...step, active: false }] : [];
        }) }));
}
export function appendAnswer(messages, delta, id, fragmented = false) {
    if (typeof delta !== "string")
        return messages;
    return updateLastAssistant(messages, (message) => {
        const process = (message.process || []).map((step) => step.type === "thinking" && step.active ? { ...step, active: false } : step);
        const current = process[process.length - 1];
        if (current?.type === "answer" && (!id || current.id === id))
            process[process.length - 1] = { ...current, text: current.text + delta };
        else if (delta.trim() || fragmented && delta)
            process.push({ type: "answer", id: id || `answer-${process.length + 1}`, text: delta });
        return { ...message, text: message.text + delta, process };
    });
}
export function finishProcess(messages, completedAt) {
    const index = messages.findLastIndex((message) => message.role === "assistant");
    if (index < 0)
        return messages;
    return messages.map((message, messageIndex) => messageIndex === index ? {
        ...message,
        createdAt: completedAt || message.createdAt,
        process: message.process?.map((step) => step.type === "thinking" && step.active
            ? { ...step, active: false }
            : step.type === "tool" && step.state === "running" ? { ...step, state: "stopped" } : step),
    } : message);
}
export function updateTool(messages, value, eventState) {
    if (!value || typeof value !== "object")
        return messages;
    const data = value;
    if (typeof data.id !== "string" || typeof data.name !== "string")
        return messages;
    const id = data.id;
    const name = data.name;
    const existingMessageIndex = messages.findLastIndex((message) => message.role === "assistant" && message.process?.some((step) => step.type === "tool" && step.id === id));
    if (existingMessageIndex >= 0) {
        return messages.map((message, messageIndex) => {
            if (messageIndex !== existingMessageIndex)
                return message;
            return { ...message, process: message.process?.map((step) => {
                    if (step.type !== "tool" || step.id !== id)
                        return step;
                    return {
                        ...step,
                        name,
                        summary: typeof data.summary === "string" ? data.summary : step.summary,
                        output: typeof data.output === "string" ? data.output : step.output,
                        state: eventState || step.state,
                        truncated: typeof data.truncated === "boolean" ? data.truncated : step.truncated,
                    };
                }) };
        });
    }
    return updateLastAssistant(messages, (message) => {
        const process = [...(message.process || [])];
        const index = process.findIndex((step) => step.type === "tool" && step.id === id);
        const previous = index >= 0 ? process[index] : undefined;
        const next = {
            type: "tool", id, name,
            summary: typeof data.summary === "string" ? data.summary : previous?.summary,
            output: typeof data.output === "string" ? data.output : previous?.output,
            state: eventState || previous?.state || "running",
            truncated: typeof data.truncated === "boolean" ? data.truncated : previous?.truncated,
        };
        if (index >= 0)
            process[index] = next;
        else {
            for (let stepIndex = 0; stepIndex < process.length; stepIndex++) {
                const step = process[stepIndex];
                if (step.type === "thinking" && step.active)
                    process[stepIndex] = { ...step, active: false };
            }
            process.push(next);
        }
        return { ...message, process };
    });
}
export function appendArtifact(messages, value) {
    if (!value || typeof value !== "object")
        return messages;
    const data = value;
    if (data.version !== 1 || typeof data.id !== "string" || typeof data.url !== "string" || typeof data.title !== "string" || !["interactive-chart", "image", "file", "generated-media"].includes(data.kind || ""))
        return messages;
    const card = { type: "artifact", version: 1, id: data.id, kind: data.kind, url: data.url, title: data.title };
    if (data.kind === "file" && typeof data.downloadName === "string")
        card.downloadName = data.downloadName;
    const ordered = typeof data.toolCallId === "string" && data.toolCallId.length > 0 &&
        Number.isSafeInteger(data.artifactIndex) && data.artifactIndex >= 0;
    if (ordered) {
        card.toolCallId = data.toolCallId;
        card.artifactIndex = data.artifactIndex;
        // Guidance splits one turn into messages. A new prompt starts a separate tool-ID namespace.
        for (let index = messages.length - 1; index >= 0; index--) {
            const message = messages[index];
            if (message.role === "user" && !message.guidance) break;
            if (message.role === "assistant" && message.process?.some(step =>
                (step.type === "tool" && step.id === card.toolCallId) ||
                (step.type === "artifact" && step.toolCallId === card.toolCallId))) {
                const updated = messages.slice();
                updated[index] = insertArtifact(message, card);
                return updated;
            }
        }
    }
    return updateLastAssistant(messages, message => insertArtifact(message, card));
}

function insertArtifact(message, card) {
    const process = [...(message.process || [])];
    const existing = process.findIndex(step => step.type === "artifact" && step.kind === card.kind && step.id === card.id);
    if (existing >= 0) {
        const previous = process[existing];
        if (!card.toolCallId || previous.toolCallId !== card.toolCallId)
            return message;
        process.splice(existing, 1);
    }
    let position = existing >= 0 ? existing : process.length;
    if (card.toolCallId) {
        for (const [index, step] of process.entries()) {
            if (step.type !== "artifact" || step.toolCallId !== card.toolCallId) continue;
            if (step.artifactIndex >= card.artifactIndex) {
                position = index;
                break;
            }
            position = index + 1;
        }
    }
    process.splice(position, 0, card);
    return { ...message, process };
}

export function appendCompaction(messages, value) {
    const compacted = parseCompactionEvent(value);
    if (!compacted) return messages;
    return updateLastAssistant(messages, (message) => {
        const process = [...(message.process || [])];
        if (process.some((step) => step.type === "compaction" && step.id === compacted.id)) {
            return message;
        }
        return {
            ...message,
            process: [...process, { type: "compaction", ...compacted }],
        };
    });
}

// The same event contract is used across workspace task history projections.
export function applyProcessEvent(messages, event, fragmented = false) {
    switch (event.type) {
        case 'history_process': {
            const data = event.data;
            if (!data || typeof data.id !== 'string' || typeof data.cursor !== 'string' || !Array.isArray(data.names)) return messages;
            return updateLastAssistant(messages, message => ({ ...message, process: [...(message.process || []), {
                type: 'history-process', id: data.id, cursor: data.cursor, names: data.names, preview: typeof data.preview === 'string' ? data.preview : '',
            }] }));
        }
        case 'text_delta': return appendAnswer(messages, event.data, event.id, fragmented);
        case 'thinking_start': return startThinking(messages);
        case 'thinking_delta': return appendThinking(messages, event.data);
        case 'thinking_end': return endThinking(messages);
        case 'tool_start': return updateTool(messages, event.data, 'running');
        case 'tool_update': return updateTool(messages, event.data);
        case 'tool_end': return updateTool(messages, event.data, event.data?.state === 'failed' ? 'failed' : event.data?.state === 'stopped' ? 'stopped' : 'completed');
        case 'artifact': return appendArtifact(messages, event.data);
        case 'context_compacted': return appendCompaction(messages, event.data);
        case 'done': case 'error': {
            const text = event.data?.scmAnswer;
            if (typeof text !== 'string' || !text || (event.type === 'error' && !['scm_pr_preparation_incomplete', 'aborted', 'pi_rejected'].includes(event.data.code))) return finishProcess(messages);
            return finishProcess(updateLastAssistant(messages, message => ({
                ...message, text,
                process: [...(message.process || []).filter(step => step.type !== 'answer'), { id: 'scm-result', type: 'answer', text }],
            })));
        }
        default: return messages;
    }
}
