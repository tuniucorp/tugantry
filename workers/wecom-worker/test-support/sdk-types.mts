import { WsConnectionManager } from "@wecom/aibot-node-sdk/dist/ws";
import AiBot, { type TuGantryRequestControl, type UploadMediaOptions, WSClient } from "@wecom/aibot-node-sdk";
import { WSClient as SplitClient } from "@wecom/aibot-node-sdk/dist/client";
import type { TuGantryRequestControl as SplitControl } from "@wecom/aibot-node-sdk/dist/types";
const control: TuGantryRequestControl & SplitControl = {
  deadlineAt: performance.now() + 40000,
  signal: new AbortController().signal,
  ackTimeoutMs: 40000,
  onMetric(event) { const phase: string = event.phase; const chunk: number | undefined = event.chunkIndex; void phase; void chunk; },
};
const options: UploadMediaOptions = { type: "file", filename: "test.txt", requestControl: control };
declare const client: WSClient;
declare const split: SplitClient;
declare const manager: WsConnectionManager;
void AiBot.WSClient.tugantryCompatibility;
void client.uploadMedia(Buffer.from("x"), options);
void split.uploadMedia(Buffer.from("x"), options);
void client.sendMediaMessage("user", "file", "media", undefined, control);
void split.sendMediaMessage("user", "file", "media", undefined, control);
void manager.sendReply("request", {}, "aibot_upload_media_init", control);
