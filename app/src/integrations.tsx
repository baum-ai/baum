import { useEffect, useState } from "react";
import { ExternalLinkIcon } from "@baum/viewer/components/icons";
import { RetryButton } from "./page-state";
import { Alert, Badge, Button } from "@baum/viewer/components/ui";
import { request } from "./api";
import { LinearIcon } from "./linked-issues";
import { openExternal } from "./outside-links";
import { PanelHeader } from "./shell";

type Connection = {
  id: string;
  name: string;
  state: "disconnected" | "connected" | "pending" | "reconnect" | "unconfigured" | "unavailable";
  resolves_issues?: boolean;
  account?: string;
  message?: string;
};
const labels = {
  connected: "Connected",
  disconnected: "Disconnected",
  pending: "Awaiting sign-in",
  reconnect: "Reconnect required",
  unconfigured: "Setup required",
  unavailable: "Unavailable",
};

export function IntegrationConnections() {
  const [connections, setConnections] = useState<Connection[]>([]);
  const [error, setError] = useState("");
  const [readFailed, setReadFailed] = useState(false);
  const [browserLink, setBrowserLink] = useState<{ id: string; url: string } | null>(null);
  const [busy, setBusy] = useState("");
  const [revision, setRevision] = useState(0);
  useEffect(() => {
    const abort = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    async function read() {
      try {
        const rows = await request<Connection[]>(
          "api/integrations",
          undefined,
          "GET",
          abort.signal,
        );
        if (abort.signal.aborted || !Array.isArray(rows)) return;
        setConnections(rows);
        if (rows.some((row) => row.state === "pending")) timer = setTimeout(read, 1500);
      } catch {
        if (!abort.signal.aborted) {
          setReadFailed(true);
          setError("Could not read integration connections.");
        }
      }
    }
    void read();
    return () => {
      abort.abort();
      clearTimeout(timer);
    };
  }, [revision]);
  async function change(id: string, action: "connect" | "disconnect") {
    setBusy(id);
    setReadFailed(false);
    setBrowserLink(null);
    setError("");
    try {
      const result = await request<{ url: string }>(`api/integrations/${id}/${action}`, {});
      if (action === "connect") {
        setBrowserLink({ id, url: result.url });
        openExternal(result.url);
      }
    } catch {
      setError("Could not change the connection. Try again.");
    } finally {
      setBusy("");
      setRevision((n) => n + 1);
    }
  }
  return (
    <>
      {error && (
        <Alert>
          {error}{" "}
          {readFailed && (
            <RetryButton
              onClick={() => {
                setError("");
                setRevision((n) => n + 1);
              }}
            />
          )}
        </Alert>
      )}
      {connections.map((c) => (
        <section key={c.id} aria-labelledby={`connection-${c.id}`} className="local-panel p-0!">
          <PanelHeader
            id={`connection-${c.id}`}
            icon={c.id === "linear" ? <LinearIcon size={20} /> : <ExternalLinkIcon />}
            title={c.name}
            badge={
              <Badge tone={c.state === "connected" ? "positive" : "neutral"}>
                {labels[c.state]}
              </Badge>
            }
            detail={
              c.message ||
              c.account ||
              (c.state === "pending" ? "Finish signing in in your browser." : undefined)
            }
            actions={
              <>
                {c.state === "pending" && browserLink?.id === c.id && (
                  <a href={browserLink.url} target="_blank" rel="noreferrer">
                    Open sign-in page
                  </a>
                )}
                {c.state !== "unconfigured" && c.state !== "pending" && (
                  <Button
                    disabled={Boolean(busy)}
                    size="compact"
                    onClick={() => void change(c.id, "connect")}
                  >
                    {c.account ? "Reconnect" : "Connect"}
                  </Button>
                )}
                {(c.account || c.state === "pending") && (
                  <Button
                    disabled={Boolean(busy)}
                    variant="secondary"
                    size="compact"
                    onClick={() => void change(c.id, "disconnect")}
                  >
                    Disconnect
                  </Button>
                )}
              </>
            }
          />
        </section>
      ))}
    </>
  );
}
