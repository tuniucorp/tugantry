type GuidanceMessage = {
  id: string;
  role: "user" | "assistant";
  text: string;
  process?: unknown[];
  createdAt: string;
  engine?: "pi" | "codex";
  actorUsername?: string;
  guidance?: boolean;
  guidanceId?: string;
  guidancePending?: boolean;
};

export function appendTurnGuidance<T extends GuidanceMessage>(
  messages: T[],
  value: unknown,
  engine?: "pi" | "codex",
  turnID?: string,
  pending?: boolean,
  fragmented?: boolean,
): T[];

export function removePendingTurnGuidance<T extends GuidanceMessage>(messages: T[], guidanceId: string): T[];
