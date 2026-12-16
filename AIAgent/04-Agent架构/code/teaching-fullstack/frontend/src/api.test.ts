import { describe, expect, it, vi } from "vitest";
import { streamChat } from "./api";

describe("streamChat", () => {
  it("能解析被拆分的数据块", async () => {
    const encoder = new TextEncoder();
    const body = new ReadableStream({
      start(controller) {
        controller.enqueue(
          encoder.encode(
            'event: token\ndata: {"text":"你'
          ),
        );
        controller.enqueue(
          encoder.encode(
            '好"}\n\nevent: done\ndata: {"status":"completed"}\n\n'
          ),
        );
        controller.close();
      },
    });

    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(
        new Response(body, {
          status: 200,
          headers: {
            "Content-Type": "text/event-stream",
          },
        }),
      ),
    );

    const events = [];
    for await (const item of streamChat({
      requestId: crypto.randomUUID(),
      sessionId: crypto.randomUUID(),
      message: "测试",
    })) {
      events.push(item);
    }

    expect(events[0].data.text).toBe("你好");
    expect(events[1].event).toBe("done");
  });
});
