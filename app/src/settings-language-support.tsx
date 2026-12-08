import { Alert, Badge, type BadgeTone, Button } from "@baum/viewer/components/ui";
import { useCallback, useEffect, useRef, useState } from "react";
import { request } from "./api";
import { NineDots } from "./nine-dots";
import { SectionHead, SettingRow } from "./settings";
import { visibleTimeout } from "./visible-interval";

const POLL_MS = 1000;

export type LanguageServerInfo = {
  id: string;
  label: string;
  binary: string;
  version: string;
  state: "installed" | "not_installed" | "installing" | "failed";
  source?: "bundled" | "downloaded" | "path" | "env";
  can_install: boolean;
  can_remove: boolean;
  needs?: string;
  needs_met: boolean;
  needs_detail?: string;
  error?: string;
};

export type LanguageServersResponse = {
  available: boolean;
  dir?: string;
  home?: string;
  servers: LanguageServerInfo[];
};

function errorText(error: unknown) {
  return error instanceof Error ? error.message : "Local request failed.";
}

function formatDir(dir: string, home?: string) {
  if (home && (dir === home || dir.startsWith(`${home}/`) || dir.startsWith(`${home}\\`))) {
    return `~${dir.slice(home.length)}`;
  }
  return dir;
}

const SOURCE_LABEL: Record<NonNullable<LanguageServerInfo["source"]>, string> = {
  bundled: "Bundled",
  downloaded: "Installed",
  path: "On PATH",
  env: "Custom",
};

function statusBadge(server: LanguageServerInfo) {
  if (server.state === "installing") {
    return (
      <Badge tone="info" size="compact">
        Installing
      </Badge>
    );
  }
  if (server.state === "installed") {
    const tone: BadgeTone = server.needs_met ? "positive" : "caution";
    const label = server.source ? SOURCE_LABEL[server.source] : "Installed";
    return (
      <Badge tone={tone} size="compact">
        {label}
      </Badge>
    );
  }
  if (server.state === "failed") {
    return (
      <Badge tone="critical" size="compact">
        Failed
      </Badge>
    );
  }
  return (
    <Badge tone="neutral" size="compact">
      Not installed
    </Badge>
  );
}

function serverDetail(server: LanguageServerInfo) {
  const version = server.version ? `${server.binary} ${server.version}` : server.binary;
  if (server.state === "failed" && server.error) {
    return (
      <>
        <span>{version}</span>
        <span className="mt-1 block text-status-critical">{server.error}</span>
      </>
    );
  }
  if (!server.needs_met && server.needs_detail) {
    return `${version} · ${server.needs_detail}.`;
  }
  if (server.state === "not_installed" && !server.can_install) {
    return `${version} · Automatic download is not available on this platform.`;
  }
  return version;
}

/** Settings › Reviews › Language support: shows each supported language server,
 *  whether it is bundled, downloaded in baum's own data folder or on PATH, and
 *  lets the person download or remove servers kept by baum. */
export function LanguageSupportSection() {
  const [data, setData] = useState<LanguageServersResponse | null>(null);
  const [loadError, setLoadError] = useState("");
  const [actionError, setActionError] = useState("");
  const [busy, setBusy] = useState<Record<string, "install" | "remove">>({});
  const sectionRef = useRef<HTMLElement>(null);
  const scrolledRef = useRef(false);

  const load = useCallback(
    (signal?: AbortSignal) =>
      request<LanguageServersResponse>("api/settings/language-servers", undefined, "GET", signal),
    [],
  );

  useEffect(() => {
    let live = true;
    const abort = new AbortController();
    load(abort.signal).then(
      (next) => {
        if (live) setData(next);
      },
      (e) => {
        if (live && !abort.signal.aborted) setLoadError(errorText(e));
      },
    );
    return () => {
      live = false;
      abort.abort();
    };
  }, [load]);

  const anyInstalling = Boolean(data?.servers?.some((s) => s.state === "installing"));
  useEffect(() => {
    if (!anyInstalling) return;
    let live = true;
    let cancel = () => {};
    const abort = new AbortController();
    const poll = async () => {
      try {
        const next = await load(abort.signal);
        if (!live) return;
        setData(next);
        if (next.servers?.some((s) => s.state === "installing")) {
          cancel = visibleTimeout(() => void poll(), POLL_MS);
        }
      } catch {
        if (live && !abort.signal.aborted) {
          cancel = visibleTimeout(() => void poll(), POLL_MS * 2);
        }
      }
    };
    cancel = visibleTimeout(() => void poll(), POLL_MS);
    return () => {
      live = false;
      abort.abort();
      cancel();
    };
  }, [anyInstalling, load]);

  useEffect(() => {
    if (scrolledRef.current || !data?.available) return;
    if (location.hash === "#language-support") {
      scrolledRef.current = true;
      sectionRef.current?.scrollIntoView?.({ block: "start" });
    }
  }, [data?.available]);

  async function install(id: string) {
    setActionError("");
    setBusy((prev) => ({ ...prev, [id]: "install" }));
    try {
      const next = await request<LanguageServersResponse>(
        `api/settings/language-servers/${encodeURIComponent(id)}/install`,
        {},
        "POST",
      );
      setData(next);
    } catch (e) {
      setActionError(errorText(e));
    } finally {
      setBusy((prev) => {
        const copy = { ...prev };
        delete copy[id];
        return copy;
      });
    }
  }

  async function remove(id: string) {
    setActionError("");
    setBusy((prev) => ({ ...prev, [id]: "remove" }));
    try {
      const next = await request<LanguageServersResponse>(
        `api/settings/language-servers/${encodeURIComponent(id)}`,
        undefined,
        "DELETE",
      );
      setData(next);
    } catch (e) {
      setActionError(errorText(e));
    } finally {
      setBusy((prev) => {
        const copy = { ...prev };
        delete copy[id];
        return copy;
      });
    }
  }

  if (!data) return loadError ? <Alert>{loadError}</Alert> : null;
  if (!data.available || !Array.isArray(data.servers) || data.servers.length === 0) return null;

  return (
    <section
      ref={sectionRef}
      id="language-support"
      aria-labelledby="language-support-heading"
      className="settings-section"
    >
      <SectionHead
        id="language-support-heading"
        title="Language support"
        detail="Language servers power hover, go to definition and references in Files changed."
      />
      {actionError ? <Alert>{actionError}</Alert> : null}
      <div className="local-panel settings-list">
        {data.servers.map((server) => {
          const pending = busy[server.id];
          const downloading = server.state === "installing" || pending === "install";
          return (
            <SettingRow
              key={server.id}
              label={
                <span className="inline-flex items-center gap-2">
                  {server.label}
                  {statusBadge(server)}
                </span>
              }
              detail={serverDetail(server)}
            >
              {downloading ? (
                <span className="inline-flex items-center gap-2 text-xs text-secondary">
                  <NineDots size={12} />
                  {server.id === "go" ? "Building…" : "Downloading…"}
                </span>
              ) : server.state === "installed" ? (
                server.can_remove ? (
                  <Button
                    size="compact"
                    variant="secondary"
                    disabled={pending === "remove"}
                    onClick={() => void remove(server.id)}
                  >
                    Remove
                  </Button>
                ) : null
              ) : (
                <Button
                  size="compact"
                  variant="secondary"
                  disabled={!server.can_install}
                  onClick={() => void install(server.id)}
                >
                  {server.state === "failed" ? "Try again" : "Download"}
                </Button>
              )}
            </SettingRow>
          );
        })}
      </div>
      {data.dir ? (
        <p className="settings-footnote">
          Downloaded servers are stored in{" "}
          <code className="font-mono text-xs">{formatDir(data.dir, data.home)}</code>, separate from
          your PATH.
        </p>
      ) : null}
    </section>
  );
}
