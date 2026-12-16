import { FormEvent, useRef, useState } from "react";
import { ChatInput, streamChat } from "./api";

type Message = {
  id: string;
  role: "user" | "assistant";
  text: string;
};

type Citation = {
  chunkId: string;
  title: string;
  source: string;
};

type PendingApproval = ChatInput & {
  tool: string;
  warning: string;
};

export function ChatPage() {
  const [input, setInput] = useState("");
  const [messages, setMessages] = useState<Message[]>([]);
  const [citations, setCitations] = useState<Citation[]>([]);
  const [status, setStatus] = useState("就绪");
  const [approval, setApproval] =
    useState<PendingApproval | null>(null);
  const sessionId = useRef(crypto.randomUUID());
  const abortRef = useRef<AbortController | null>(null);

  async function execute(
    request: ChatInput,
    assistantId: string,
  ) {
    const controller = new AbortController();
    abortRef.current = controller;
    setCitations([]);
    setApproval(null);

    try {
      for await (const item of streamChat(
        request,
        controller.signal,
      )) {
        if (item.event === "state") {
          setStatus(String(item.data.state ?? "执行中"));
        }

        if (item.event === "citation") {
          setCitations(current => [
            ...current,
            {
              chunkId: String(item.data.chunk_id),
              title: String(item.data.title),
              source: String(item.data.source),
            },
          ]);
        }

        if (item.event === "token") {
          const token = String(item.data.text ?? "");
          setMessages(current => current.map(message =>
            message.id === assistantId
              ? { ...message, text: message.text + token }
              : message
          ));
        }

        if (item.event === "tool") {
          const toolText = JSON.stringify(item.data.output);
          setMessages(current => current.map(message =>
            message.id === assistantId
              ? {
                  ...message,
                  text: `${message.text}\n工具结果：${toolText}`,
                }
              : message
          ));
        }

        if (item.event === "approval_required") {
          setApproval({
            ...request,
            tool: String(item.data.tool),
            warning: String(item.data.warning),
          });
          setStatus("等待确认");
        }

        if (item.event === "error") {
          throw new Error(
            String(item.data.message ?? "Agent 执行失败")
          );
        }

        if (
          item.event === "done" &&
          item.data.status === "completed"
        ) {
          setStatus("完成");
        }
      }
    } catch (error) {
      if ((error as Error).name !== "AbortError") {
        setStatus((error as Error).message);
      }
    } finally {
      abortRef.current = null;
    }
  }

  async function submit(event: FormEvent) {
    event.preventDefault();
    const text = input.trim();
    if (!text) return;

    const assistantId = crypto.randomUUID();
    const request: ChatInput = {
      requestId: crypto.randomUUID(),
      sessionId: sessionId.current,
      message: text,
    };

    setInput("");
    setMessages(current => [
      ...current,
      {
        id: crypto.randomUUID(),
        role: "user",
        text,
      },
      {
        id: assistantId,
        role: "assistant",
        text: "",
      },
    ]);

    await execute(request, assistantId);
  }

  async function approve() {
    if (!approval) return;
    const assistantId = crypto.randomUUID();
    setMessages(current => [
      ...current,
      {
        id: assistantId,
        role: "assistant",
        text: "",
      },
    ]);
    await execute(
      { ...approval, confirmWrite: true },
      assistantId,
    );
  }

  return (
    <main>
      <h1>企业 Agent 助手</h1>
      <p aria-live="polite">状态：{status}</p>

      <section aria-label="对话记录">
        {messages.map(message => (
          <article key={message.id}>
            <strong>
              {message.role === "user" ? "用户" : "Agent"}：
            </strong>
            <span style={{ whiteSpace: "pre-wrap" }}>
              {message.text}
            </span>
          </article>
        ))}
      </section>

      {citations.length > 0 && (
        <aside>
          <h2>引用</h2>
          <ul>
            {citations.map(item => (
              <li key={item.chunkId}>
                {item.title}：{item.source}
              </li>
            ))}
          </ul>
        </aside>
      )}

      {approval && (
        <section role="alert">
          <p>{approval.warning}</p>
          <p>工具：{approval.tool}</p>
          <button type="button" onClick={approve}>
            确认执行
          </button>
          <button
            type="button"
            onClick={() => setApproval(null)}
          >
            取消
          </button>
        </section>
      )}

      <form onSubmit={submit}>
        <textarea
          aria-label="消息"
          value={input}
          onChange={event => setInput(event.target.value)}
        />
        <button type="submit">发送</button>
        <button
          type="button"
          onClick={() => abortRef.current?.abort()}
        >
          停止
        </button>
      </form>
    </main>
  );
}
