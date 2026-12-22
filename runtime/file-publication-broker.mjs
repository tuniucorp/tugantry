import { once } from "node:events";
import { publicationTitle, publicationErrors, PublishFileError, verifyPublishedFile } from "./project-file-publisher.mjs";
import { recordPublication } from "./file-publications.mjs";

export function ownsPublicationRequest(worker, input) {
  return worker.active && worker.active.publicationOpen?.() !== false && input && worker.executionProfile === "owner_normal" && worker.projectID &&
    worker.projectID === input.projectID && worker.legacyTaskID === input.taskID &&
    typeof input.callID === "string" && input.callID.length > 0 && input.callID.length <= 128 &&
    (worker.engine === "pi" ? worker.active.runId === input.runID : worker.runtime.threadID === input.threadID);
}

export function publicationContext(worker, input) {
  const active = worker.active;
  if (!ownsPublicationRequest(worker, input) || !active.publicationCalls.has(input.callID)) return null;
  const turn = worker.runtime.publicationTurnId(input.callID);
  return turn ? { engine: worker.engine, thread: worker.runtime.threadID, turn, run: active.runId, call: input.callID } : null;
}

export async function publishForWorker(worker, input) {
  const active = worker.active;
  // app-server can batch item/started after the child process has already reached the broker.
  // Wait for this exact native call. Never infer ownership from the latest command or cwd.
  if (worker.engine === "codex" && ownsPublicationRequest(worker, input) &&
      !active.publicationCalls.has(input.callID) && active.publicationStarts) {
    await once(active.publicationStarts, "call:" + input.callID, { signal: AbortSignal.timeout(4000) }).catch(() => {});
  }
  const context = worker.active === active && publicationContext(worker, input);
  if (!context) throw new Error("publication_context_unavailable");
  if (typeof input.title !== "string" || !input.title || input.title.length > 80 ||
      (input.error !== undefined && !publicationErrors.has(input.error))) throw new Error("invalid_publication_receipt");
  const receipt = input.error ? { title: publicationTitle(input.title), error: input.error }
    : await verifyPublishedFile(worker, input);
  // A cancelled or detached process cannot publish into a later turn.
  if (worker.active !== active || !publicationContext(worker, input)) throw new Error("publication_context_unavailable");
  const event = recordPublication(worker.taskRoot, context, receipt);
  if (!active.published.has(event.data.id)) {
    if (active.send(event) === false || active.publicationOpen?.() === false) throw new Error("publication_stream_closed");
    active.published.add(event.data.id);
  }
  if (receipt.error) throw new PublishFileError(receipt.error);
  return receipt;
}
