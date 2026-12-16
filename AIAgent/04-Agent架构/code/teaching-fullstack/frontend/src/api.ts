export type AgentEventName =
  | "meta"
  | "state"
  | "citation"
  | "approval_required"
  | "tool"
  | "token"
  | "trace"
  | "done"
  | "error";

export type AgentEvent = {
  event: AgentEventName;
  data: Record<string, unknown>;
};

export type ChatInput = {
  requestId: string;
  sessionId: string;
  message: string;
  confirmWrite?: boolean;
};

function parseFrame(frame: string): AgentEvent | null {
  let event = "";
  const dataLines: string[] = [];

  for (const line of frame.split("\n")) {
    if (line.startsWith("event:")) {
      event = line.slice(6).trim();
    } else if (line.startsWith("data:")) {
      dataLines.push(line.slice(5).trimStart());
    }
  }

  if (!event || dataLines.length === 0) return null;

  return {
    event: event as AgentEventName,
    data: JSON.parse(dataLines.join("\n")),
  };
}

export async function* streamChat(
  input: ChatInput,
  signal?: AbortSignal,
): AsyncGenerator<AgentEvent> {
  const response = await fetch("/api/chat/stream", {
    method: "POST",
    signal,
    headers: {
      "Content-Type": "application/json",
      // 仅教学演示。生产身份必须来自可信 OIDC/JWT。
      "X-Tenant-Id": "demo",
      "X-User-Id": "web-user",
      "X-Roles": "employee",
      "X-Scopes": "knowledge:read,ticket:write",
    },
    body: JSON.stringify({
      request_id: input.requestId,
      session_id: input.sessionId,
      message: input.message,
      confirm_write: input.confirmWrite ?? false,
    }),
  });

  if (!response.ok || !response.body) {
    throw new Error(`请求失败：${response.status}`);
  }

  const reader = response.body.getReader();
  const decoder = new TextDecoder();
  let buffer = "";

  while (true) {
    const { value, done } = await reader.read();
    buffer += decoder
      .decode(value, { stream: !done })
      .replace(/\r\n/g, "\n");

    let separator = buffer.indexOf("\n\n");
    while (separator >= 0) {
      const frame = buffer.slice(0, separator);
      buffer = buffer.slice(separator + 2);
      const parsed = parseFrame(frame);
      if (parsed) yield parsed;
      separator = buffer.indexOf("\n\n");
    }

    if (done) break;
  }

  if (buffer.trim()) {
    const parsed = parseFrame(buffer);
    if (parsed) yield parsed;
  }
}
