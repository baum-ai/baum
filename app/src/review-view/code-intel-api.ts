import { createContext, useContext } from "react";
import { request } from "../api";

/** The daemon's code intelligence routes for the review on the page. Every
 *  one takes the selector that `api/file` and `api/patch` take (the clone,
 *  the pull request and the version), which `CodeIntelContext` holds. Lines
 *  are 1-based, as the diff shows them; `character` is a 0-based UTF-16 index
 *  in the line. */
export type IntelKind = "definition" | "typeDefinition" | "implementation" | "references" | "hover";

export type IntelLocation = {
  path: string;
  line: number;
  character: number;
  endLine: number;
  endCharacter: number;
  /** `repo`: in the repository at the head; `dependency`: in a linked
   *  dependency directory; `external`: anywhere else (path is absolute). */
  where: "repo" | "dependency" | "external";
  display: string;
  preview: { line: number; text: string }[];
};

export type IntelAnswer = {
  locations?: IntelLocation[];
  /** There were more than the daemon returns (500). */
  truncated?: boolean;
  hover?: { markdown: string; range?: unknown } | null;
  /** The reason nothing can be answered (no server, no workspace). */
  unavailable?: string;
  /** True when the server binary or its required toolchain is missing on this
   *  computer, so Settings › Reviews › Language support can set it up. */
  missing?: boolean;
};

export const LANGUAGE_SUPPORT_HREF = "?page=settings&section=reviews#language-support";

const INTEL_EXTENSIONS = new Set([
  ".ts",
  ".mts",
  ".cts",
  ".tsx",
  ".js",
  ".mjs",
  ".cjs",
  ".jsx",
  ".go",
  ".rs",
  ".py",
  ".pyi",
]);

/** Whether code intelligence supports files with this path's extension. */
export function isIntelSupportedPath(path: string) {
  const slash = path.lastIndexOf("/");
  const base = slash >= 0 ? path.slice(slash + 1) : path;
  const dot = base.lastIndexOf(".");
  return dot > 0 && INTEL_EXTENSIONS.has(base.slice(dot).toLowerCase());
}

export type IntelLanguage = {
  id: string;
  label: string;
  state: "installing" | "preparing" | "starting" | "indexing" | "ready" | "unavailable" | "failed";
  detail?: string;
  /** True when the server binary or its required toolchain is missing on this
   *  computer, so Settings › Reviews › Language support can set it up. */
  missing?: boolean;
};

export type IntelStatus = {
  head?: string;
  languages: IntelLanguage[];
  unavailable?: string;
};

export type IntelFile = { path: string; content: string | null; truncated: boolean };

/** The selector of the review on the page, or null where the daemon has no
 *  review to read code for (a draft). */
export const CodeIntelContext = createContext<string | null>(null);
export const useCodeIntel = () => useContext(CodeIntelContext);

export function intelStatus(selector: string, signal?: AbortSignal) {
  return request<IntelStatus>(`api/intel/status?${selector}`, undefined, "GET", signal);
}

export function intelQuery(
  selector: string,
  body: { kind: IntelKind; path: string; line: number; character: number },
  signal?: AbortSignal,
) {
  return request<IntelAnswer>(`api/intel/query?${selector}`, body, "POST", signal);
}

/** The file routes, as `RepositoryFileView`'s `source`: `&path=` follows. */
export const intelFileSource = (selector: string) => `api/intel/file?${selector}`;
export const intelExternalSource = (selector: string) => `api/intel/external?${selector}`;

/** What the daemon called each outside path, so a file view of it is labelled
 *  with it. A reloaded page falls back to the path. */
const displays = new Map<string, string>();
export const rememberDisplay = (location: IntelLocation) => {
  if (location.where !== "repo") displays.set(location.path, location.display);
};
export const displayOf = (path: string) => displays.get(path) ?? path;
