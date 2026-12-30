import { type FormEvent, useCallback, useEffect, useMemo, useRef, useState } from "react";
import { cn, FOCUS_RING } from "@baum/viewer/components/classnames";
import { DialogActions, DialogDetail, DialogTitle } from "@baum/viewer/components/dialog-shell";
import { Field } from "@baum/viewer/components/field";
import { formatCount } from "@baum/viewer/components/format";
import { ListRow } from "@baum/viewer/components/list-row";
import { dialogClassName, fieldClassName } from "@baum/viewer/components/primitive-classes";
import { Empty } from "@baum/viewer/components/states";
import { tabPanelProps } from "@baum/viewer/components/tabs";
import { Alert, Button, SegmentedControl } from "@baum/viewer/components/ui";
import type { FeatureSummary } from "@baum/viewer/decision-log";
import { ViewerLink } from "@baum/viewer/navigation";
import { request } from "./api";
import { CarriedOver, carriedGroups } from "./carried-over";
import {
  changeFeature,
  responseLine,
  responseTarget,
  unsureReason,
  useChangeResponses,
} from "./change-responses";
import { ChangeLine } from "./change-line";
import { MenuButton, type MenuItem, useContextMenu } from "./context-menu";
import { useModal } from "./modal";
import { LoadingStatus } from "./nine-dots";
import { ListHeading, ListSection } from "./list";
import { ReadFailed, RetryAlert } from "./page-state";

/** A repository's product areas on the Features page (`api/timeline/areas`,
 *  see the decision log README's "Areas"): the tree the directory groups its
 *  features into, the edits people make to it in place, its change records
 *  ("Map history") and a feature's place in it. */

export type AreaFeature = {
  id: string;
  title: string;
  share: number;
  /** A person set the area, rather than the feature's code. */
  area_set_by_person?: boolean;
};
/** A path the branch viewed lacks, with the branches holding it: none for
 *  one only a branch closed unmerged had. */
export type AreaPath = { path: string; branches: string[] };
export type Area = {
  id: string;
  name: string;
  description: string;
  paths: string[];
  merged_into?: string;
  state: string;
  pinned: string[];
  weight?: number;
  features?: AreaFeature[];
  secondary?: AreaFeature[];
  elsewhere?: AreaPath[];
  /** The area it sits in (see the decision log README's "Nesting"); left
   *  out at the top level and by maps from before nesting. */
  parent_id?: string;
  /** How deep it sits, 0 at the top. */
  depth?: number;
  /** The features homed at or below it. */
  tree_count?: number;
  tree_weight?: number;
};
type Unmapped = {
  weight: number;
  share: number;
  features: AreaFeature[];
  folders: { path: string; weight: number }[];
};
/** A branch the map can be viewed from: one with an open pull request, or a
 *  local branch without one. */
/** A branch to view the map from; a fork's name already carries its
 *  pull request's number. */
export type AreaBranch = { name: string; pull?: number; title?: string; fork?: boolean };
export type AreasView = {
  repository: string;
  areas: Area[];
  retired: Area[];
  /** The feature work under no area on the branch viewed. */
  unmapped: Unmapped;
  /** That under no area only on other branches. */
  not_on_branch?: Unmapped;
  default_branch?: string;
  /** The branch viewed, "" for the default branch. */
  branch?: string;
  branches?: AreaBranch[];
};

/** Where an area's path is when the branch viewed lacks it. */
export const elsewhereLabel = (each: AreaPath) =>
  each.branches.length > 0 ? `only on ${each.branches.join(", ")}` : "not in any open branch";

/** The heading of the features with no code on the branch viewed. */
export const notOnBranchTitle = (view: AreasView) =>
  view.branch ? `Not on ${view.branch}` : `Not on ${view.default_branch || "main"} yet`;
export type AreaChange = {
  id: string;
  at: string;
  kind: string;
  actor: "person" | "model" | "code";
  login?: string;
  prompt_version?: string;
  model?: string;
  area_id?: string;
  reason: string;
  detail: Record<string, unknown> | null;
  /** A placement the checks made with it don't back (`unsureReason`). */
  unsure?: boolean;
  /** The record a response (kept, moved, undone, wrong) answers. */
  responds_to?: string;
  /** The responses answering this record, oldest first. */
  responses?: AreaChange[];
};

/** The branch the address views a repository's areas from, "" for its
 *  default: a `branch=` naming the repository ("acme/demo:fix"; a branch's
 *  name holds no colon), else a plain one, which a repository without such a
 *  branch reads as its default. */
export function branchIn(search: URLSearchParams, repository: string): string {
  const asked = search.getAll("branch");
  const own = asked.find((each) => each.startsWith(`${repository}:`));
  return own?.slice(repository.length + 1) ?? asked.find((each) => !each.includes(":")) ?? "";
}

/** The address viewing one repository's areas from another branch, the
 *  others' staying as they are viewed, those not shown or not read too. A
 *  branch is named alone while it is the only one and one repository is
 *  shown. */
export function withBranch(
  search: URLSearchParams,
  repositories: string[],
  views: AreasView[],
  repository: string,
  branch: string,
): URLSearchParams {
  const next = new URLSearchParams(search);
  const asked = next.getAll("branch");
  next.delete("branch");
  const named = asked.filter((each) => each.includes(":") && !each.startsWith(`${repository}:`));
  // A plain branch stood for each repository that has it, as far as is known.
  const plain = asked.find((each) => !each.includes(":"));
  if (plain)
    for (const other of repositories) {
      const view = views.find((each) => each.repository === other);
      const viewed = view ? view.branch : plain;
      if (viewed && other !== repository && !named.some((each) => each.startsWith(`${other}:`)))
        named.push(`${other}:${viewed}`);
    }
  if (branch)
    named.push(
      repositories.length === 1 && named.length === 0 ? branch : `${repository}:${branch}`,
    );
  for (const each of named) next.append("branch", each);
  return next;
}

/** The areas of each repository shown, read again with the log, each viewed
 *  from its `branchOf` ("" for its default branch). `read` is false until
 *  the first reads for these repositories end; `failed` names those whose
 *  read failed, which have no view. */
export function useAreas(
  scope: string[],
  revision: number,
  branchOf: (repository: string) => string = () => "",
) {
  // Keyed by the scope alone: on picking another branch the last branch's
  // view stands until this one's read ends, so the page does not blank.
  const key = scope.join("\n");
  const [state, setState] = useState<{ key: string; views: AreasView[]; failed: string[] }>({
    key: "",
    views: [],
    failed: [],
  });
  const [again, setAgain] = useState(0);
  const branches = scope.map(branchOf).join("\n");
  useEffect(() => {
    if (!key) return;
    const abort = new AbortController();
    const failed: string[] = [];
    const one = (repository: string) => {
      const branch = branchOf(repository);
      return request<AreasView>(
        `api/timeline/areas?${new URLSearchParams(branch ? { repository, branch } : { repository })}`,
        undefined,
        "GET",
        abort.signal,
      ).catch(() => {
        failed.push(repository);
        return null;
      });
    };
    void Promise.all(scope.map(one)).then((read) => {
      if (abort.signal.aborted) return;
      setState({ key, views: read.filter((each) => each !== null), failed });
    });
    return () => abort.abort();
  }, [key, branches, revision, again]);
  const reload = useCallback(() => setAgain((n) => n + 1), []);
  // Another scope's areas are not these: until its read ends there are none.
  // Another branch's stand until this one's read ends.
  const current = state.key === key;
  return {
    views: current ? state.views : NO_VIEWS,
    read: !key || current,
    failed: current ? state.failed : NO_NAMES,
    reload,
    /** Counts the edits read again, which the tree reads again for. */
    edits: again,
  };
}
export type Areas = ReturnType<typeof useAreas>;
const NO_VIEWS: AreasView[] = [];
const NO_NAMES: string[] = [];

/** The repository has an active area: the directory is the tree once one of
 *  those shown has. */
export function hasAreas(view: AreasView | null | undefined): boolean {
  return (view?.areas.length ?? 0) > 0;
}

/** One heading of the tree (`api/timeline/areas/features`): an area's
 *  features, a repository's under no area, or those of a repository without
 *  areas; with how many the filters keep and the first of them. */
export type AreaTreeGroup = {
  repository: string;
  /** The repository's own heading, over several (`repositoryNodes`). */
  heading?: boolean;
  area_id?: string;
  /** The features under no area with no code on the branch viewed. */
  not_on_branch?: boolean;
  /** The area an area's group sits in, as the nesting reads it. */
  parent_id?: string;
  depth?: number;
  /** Its own features the filters keep. */
  count: number;
  /** Those at or below it; a map from before nesting leaves it out. */
  total?: number;
  features: FeatureSummary[];
};
export const repositoryKey = (repository: string) => `repository:${repository}`;
export const groupKey = (group: AreaTreeGroup) =>
  group.heading
    ? repositoryKey(group.repository)
    : group.area_id || `${group.not_on_branch ? "pending" : "none"}:${group.repository}`;

/** The features the filters keep at or below a group. */
export const groupTotal = (group: AreaTreeGroup) => group.total ?? group.count;

/** A group of the tree with the groups of the areas inside it. */
export type AreaTreeNode = { group: AreaTreeGroup; children: AreaTreeNode[] };

/** The groups, read in pre-order, as a tree: each area's group under its
 *  parent's, in the order read; a group whose parent is not among them,
 *  and those of features under no area, at the top. */
export function nestGroups(groups: AreaTreeGroup[]): AreaTreeNode[] {
  const top: AreaTreeNode[] = [];
  const byArea = new Map<string, AreaTreeNode>();
  for (const group of groups) {
    const node: AreaTreeNode = { group, children: [] };
    const parent = group.parent_id ? byArea.get(group.parent_id) : undefined;
    (parent ? parent.children : top).push(node);
    if (group.area_id) byArea.set(group.area_id, node);
  }
  return top;
}

/** The tree over several repositories, in the order given: each under its own
 *  heading, which counts all its features and holds its areas or, without
 *  areas, lists its features itself. */
export function repositoryNodes(
  repositories: string[],
  groups: AreaTreeGroup[],
  mapped: (repository: string) => boolean,
): AreaTreeNode[] {
  return repositories.map((repository) => {
    const own = groups.filter((group) => group.repository === repository);
    const total = own.reduce((sum, group) => sum + group.count, 0);
    const heading = { repository, heading: true, total };
    return mapped(repository)
      ? { group: { ...heading, count: 0, features: [] }, children: nestGroups(own) }
      : {
          group: { ...heading, count: total, features: own.flatMap((group) => group.features) },
          children: [],
        };
  });
}

/** The rows the keys walk in the tree, in its order: each heading, then,
 *  while it is open, its own features and the groups inside it. */
export function treeRowIds(
  nodes: AreaTreeNode[],
  isFolded: (key: string) => boolean,
  heading: (key: string) => string,
): string[] {
  return nodes.flatMap(({ group, children }) => {
    const key = groupKey(group);
    if (isFolded(key)) return [heading(key)];
    return [
      heading(key),
      ...group.features.map((row) => row.id),
      ...treeRowIds(children, isFolded, heading),
    ];
  });
}

/** An area's ancestors, from the top down, as the areas read name them. */
export function ancestorsOf(areas: Area[], id: string): Area[] {
  const byID = new Map(areas.map((area) => [area.id, area]));
  const chain: Area[] = [];
  const seen = new Set([id]);
  for (let at = byID.get(id)?.parent_id; at && !seen.has(at); at = byID.get(at)?.parent_id) {
    const area = byID.get(at);
    if (!area) break;
    seen.add(at);
    chain.unshift(area);
  }
  return chain;
}

/** The area and those inside it, at any depth: none of them can hold it. */
export function withinOf(areas: Area[], id: string): Set<string> {
  const within = new Set([id]);
  for (let grew = true; grew; ) {
    grew = false;
    for (const area of areas)
      if (area.parent_id && within.has(area.parent_id) && !within.has(area.id)) {
        within.add(area.id);
        grew = true;
      }
  }
  return within;
}

/** An area as a picker lists it: its name, a step in for each area above
 *  it. The areas are read in pre-order, so a list of them shows the tree. */
export const areaOption = (area: Area) => `${"\u00a0\u00a0".repeat(area.depth ?? 0)}${area.name}`;

/** What setting a feature's area does, as its dialogs say it. */
export const AREA_SET_STAYS =
  "It stays there when new pull requests change its code, until someone changes it back.";

/** Picks an active area from the tree; with none picked yet, it asks to. */
export function AreaField({
  areas,
  value,
  onChange,
}: {
  areas: Area[];
  value: string;
  onChange: (area: string) => void;
}) {
  return (
    <Field label="Area">
      <select
        className={fieldClassName({ kind: "select" })}
        value={value}
        onChange={(event) => onChange(event.target.value)}
      >
        {value ? null : (
          <option value="" disabled>
            Pick an area
          </option>
        )}
        {areas.map((each) => (
          <option key={each.id} value={each.id}>
            {areaOption(each)}
          </option>
        ))}
      </select>
    </Field>
  );
}

/** The features each area lists before its Show more. */
export const AREA_TOP = 5;
/** The features an area lists for each `open` naming it, as the daemon
 *  lists them (`AreaGroupMax`): each Show more reads up to the next multiple. */
export const AREA_PAGE = 500;

/** The area tree as the address asks (`directoryQuery`), each repository's
 *  viewed from its `branchOf`: each area's first AREA_TOP features and its
 *  count, an area opened by `open` AREA_PAGE more each time. In the shape of a list's
 *  pages, read again with the log and after an edit. Each repository is read
 *  on its own, so opening an area or picking a branch reads that one's alone,
 *  and one that fails (`failed`) leaves the others' groups, and its own last
 *  ones of the same query; `status` is failed when all do. */
export function useAreaTree(
  scope: string[],
  query: string,
  revision: number,
  enabled: boolean,
  edits: number,
  branchOf: (repository: string) => string,
) {
  const [opened, setOpened] = useState<readonly { repository: string; key: string }[]>([]);
  // Each repository's last answer: the address asked, as of which log and edit.
  const answers = useRef(new Map<string, { asked: string; groups: AreaTreeGroup[] }>());
  const [state, setState] = useState<{
    query: string | null;
    groups: AreaTreeGroup[];
    status: "loading" | "idle" | "failed";
    readAt: number;
    failed: string[];
  }>({ query: null, groups: [], status: "loading", readAt: -1, failed: [] });
  const addresses = scope.map((repository) => {
    const params = new URLSearchParams(query);
    params.set("repository", repository);
    params.set("per", String(AREA_TOP));
    const branch = branchOf(repository);
    if (branch) params.set("branch", branch);
    for (const each of opened) if (each.repository === repository) params.append("open", each.key);
    return params.toString();
  });
  useEffect(() => {
    if (!enabled) return;
    const abort = new AbortController();
    setState((current) => ({ ...current, status: "loading" }));
    const one = async (address: string, index: number) => {
      const asked = `${address}@${revision}:${edits}`;
      const last = answers.current.get(scope[index]!);
      if (last?.asked === asked) return last.groups;
      try {
        const { groups } = await request<{ groups: AreaTreeGroup[] }>(
          `api/timeline/areas/features?${address}`,
          undefined,
          "GET",
          abort.signal,
        );
        if (!abort.signal.aborted) answers.current.set(scope[index]!, { asked, groups });
        return groups;
      } catch {
        return null;
      }
    };
    void Promise.all(addresses.map(one)).then((read) => {
      if (abort.signal.aborted) return;
      const failed = scope.filter((_, index) => read[index] === null);
      setState((current) =>
        failed.length === scope.length
          ? { ...current, status: "failed", readAt: revision, failed: [] }
          : {
              query,
              groups: read.flatMap(
                (groups, index) =>
                  groups ??
                  (current.query === query
                    ? current.groups.filter((group) => group.repository === scope[index])
                    : []),
              ),
              status: "idle",
              readAt: revision,
              failed,
            },
      );
    });
    return () => abort.abort();
  }, [addresses.join("\n"), revision, enabled, edits]);
  const rows = useMemo(() => state.groups.flatMap((group) => group.features), [state.groups]);
  return {
    rows,
    groups: state.groups,
    failed: state.failed,
    cursor: null,
    status: state.status,
    more: "idle" as const,
    loaded: state.query === query,
    loadMore: () => {},
    readAt: state.readAt,
    open: (repository: string, ...keys: string[]) =>
      setOpened((current) => [...current, ...keys.map((key) => ({ repository, key }))]),
  };
}
export type AreaTree = ReturnType<typeof useAreaTree>;

/** A feature's primary area and its secondary areas, by share. */
export function areasOf(view: AreasView, id: string) {
  const primary = view.areas.find((area) => area.features?.some((each) => each.id === id));
  const secondary = view.areas.flatMap((area) => {
    const share = area.secondary?.find((each) => each.id === id)?.share;
    return share === undefined ? [] : [{ area, share }];
  });
  return { primary: primary ?? null, secondary: secondary.sort((a, b) => b.share - a.share) };
}

const percent = (share: number) => `${Math.round(share * 100)}%`;

/** The id of an area's section, which the breadcrumb scrolls to. */
export const areaAnchor = (id: string) => `area-${id}`;

/** A feature's home as its detail gives it: its area, "" for none, and
 *  whether a person set it rather than its code. */
export type FeatureHome = { area_id: string; area_set_by_person: boolean };

/** A feature page's place in the tree: its area, which leads back to it in
 *  the directory, whether a person set it, then the others holding much of
 *  its code. `home` is the area the feature's detail gives, ahead of the one
 *  in the areas read, which may be from before an edit. */
export function AreaBreadcrumb({
  view,
  id,
  home,
  onArea,
}: {
  view: AreasView;
  id: string;
  home: FeatureHome | null;
  onArea: (area: string) => void;
}) {
  const listed = areasOf(view, id);
  const primary = home
    ? (view.areas.find((area) => area.id === home.area_id) ?? null)
    : listed.primary;
  const secondary = listed.secondary.filter((each) => each.area.id !== primary?.id);
  const byPerson = home
    ? home.area_set_by_person
    : primary?.features?.find((each) => each.id === id)?.area_set_by_person;
  return (
    <nav aria-label="Areas" className="flex flex-wrap items-center gap-x-2 text-xs text-tertiary">
      {primary ? (
        <span>
          Area{" "}
          {[...ancestorsOf(view.areas, primary.id), primary].map((each, index) => (
            <span key={each.id}>
              {index > 0 ? <span aria-hidden="true">{" › "}</span> : null}
              <button
                type="button"
                className={cn(
                  "rounded-xs text-secondary underline decoration-dotted underline-offset-2 hover:text-primary",
                  FOCUS_RING,
                )}
                title={`Show ${each.name} in the areas`}
                onClick={() => onArea(each.id)}
              >
                {each.name}
              </button>
            </span>
          ))}
          {byPerson ? (
            <span title="New pull requests do not move it to another area"> · Set by a person</span>
          ) : null}
        </span>
      ) : (
        <span>Not in an area</span>
      )}
      {secondary.length > 0 ? (
        <span>
          Also in{" "}
          {secondary.map((each, index) => (
            <span key={each.area.id}>
              {index > 0 ? ", " : ""}
              <button
                type="button"
                className={cn("rounded-xs hover:text-primary hover:underline", FOCUS_RING)}
                title={`${percent(each.share)} of its code is in ${each.area.name}`}
                onClick={() => onArea(each.area.id)}
              >
                {each.area.name}
              </button>{" "}
              {percent(each.share)}
            </span>
          ))}
        </span>
      ) : null}
    </nav>
  );
}

/** What an edit sends: the area's fields, its paths one per line. */
type Draft = { name: string; description: string; paths: string };
type Editing = { repository: string } & (
  | { kind: "new" }
  | { kind: "edit"; area: Area }
  | { kind: "split"; area: Area }
  /** A new area inside `area`. */
  | { kind: "child"; area: Area }
  /** Moving `area` into another or to the top level. */
  | { kind: "nest"; area: Area }
  | { kind: "unnest"; area: Area }
  | { kind: "merge"; area: Area }
  | { kind: "retire"; area: Area }
  | { kind: "restore"; area: Area }
);

/** What an edit answers: the area it made, of the paths given that the
 *  branch viewed lacks those on other branches and those on none, and those
 *  it took from another area. */
type EditAnswer = {
  area?: Area | null;
  unknown_paths?: string[];
  elsewhere?: AreaPath[];
  taken?: { path: string; from: string }[];
};

/** What an edit says once made: what it did, the paths it took from other
 *  areas ("Took app/sync from Search."), those only on other branches
 *  ("app/sync is only on daniel/sync.") and those on none ("Not in the
 *  repository: app/typo."). */
export function editNotice(done: string, answer: EditAnswer | null): string {
  const from = new Map<string, string[]>();
  for (const each of answer?.taken ?? [])
    from.set(each.from, [...(from.get(each.from) ?? []), each.path]);
  const unknown = answer?.unknown_paths ?? [];
  return [
    done,
    ...[...from].map(([name, paths]) => `Took ${paths.join(", ")} from ${name}.`),
    ...(answer?.elsewhere ?? []).map((each) => `${each.path} is ${elsewhereLabel(each)}.`),
    unknown.length > 0 ? `Not in the repository: ${unknown.join(", ")}.` : "",
  ]
    .filter(Boolean)
    .join(" ");
}

const lines = (text: string) =>
  text
    .split("\n")
    .map((each) => each.trim())
    .filter(Boolean);
/** The paths typed, as the server keeps them: "./app/sync/" is "app/sync". */
const pathsOf = (text: string) =>
  lines(text)
    .map((each) => each.replace(/^(\.?\/)+/, "").replace(/\/+$/, ""))
    .filter(Boolean);

/** The area tree's sections over the rows shown and its edits in place:
 *  each area's ⋯ edits, splits, merges or retires it; New area adds one;
 *  Map history restores a retired one. Merge and retire ask first; the rest
 *  apply at once. Each edit is of one repository, whose view it is made
 *  over. What an edit made says so at the area it left in place
 *  (`notice.area`), or at its repository's top when none. */
export function useAreaEdits(
  views: AreasView[],
  reload: () => void,
  menu: ReturnType<typeof useContextMenu>,
) {
  const [editing, setEditing] = useState<Editing | null>(null);
  const [notice, setNotice] = useState<{
    text: string;
    repository: string;
    area: string | null;
  } | null>(null);
  const [error, setError] = useState("");
  const [pending, setPending] = useState(false);
  const viewOf = (repository: string) => views.find((each) => each.repository === repository);
  const open = (next: Editing) => {
    setEditing(next);
    setError("");
    setNotice(null);
  };
  /** Sends an edit; `at` is the area it leaves in place, from its answer. */
  const send = async (
    repository: string,
    path: string,
    body: unknown,
    method: string,
    done: string,
    at: (answer: EditAnswer | null) => string | null,
  ) => {
    setPending(true);
    setError("");
    // Edits say which branch they were made on, for the paths it holds.
    const branch = viewOf(repository)?.branch;
    const on = branch ? `${path.includes("?") ? "&" : "?"}${new URLSearchParams({ branch })}` : "";
    try {
      const answer = await request<EditAnswer>(path + on, body, method);
      setNotice({ text: editNotice(done, answer), repository, area: at(answer) });
      setEditing(null);
      reload();
    } catch (e) {
      setError(e instanceof Error ? e.message : "The edit failed.");
    } finally {
      setPending(false);
    }
  };
  const save = (draft: Draft) => {
    if (!editing) return;
    const { repository } = editing;
    const paths = pathsOf(draft.paths);
    const fields = { name: draft.name.trim(), description: draft.description.trim() };
    const made = (answer: EditAnswer | null) => answer?.area?.id ?? null;
    if (editing.kind === "new")
      return send(
        repository,
        `api/timeline/areas?${new URLSearchParams({ repository })}`,
        { ...fields, paths },
        "POST",
        `Created ${fields.name}.`,
        made,
      );
    if (editing.kind === "child")
      return send(
        repository,
        `api/timeline/areas?${new URLSearchParams({ repository })}`,
        { ...fields, paths, parent_id: editing.area.id },
        "POST",
        `Created ${fields.name} in ${editing.area.name}.`,
        made,
      );
    const id = editing.area.id;
    const at = `api/timeline/areas/${encodeURIComponent(id)}`;
    if (editing.kind === "split")
      return send(
        repository,
        `${at}/split`,
        { ...fields, paths },
        "POST",
        `Split ${fields.name} out.`,
        made,
      );
    if (editing.kind === "edit") {
      const before = editing.area.paths;
      return send(
        repository,
        at,
        {
          name: fields.name,
          description: fields.description,
          add_paths: paths.filter((each) => !before.includes(each)),
          remove_paths: before.filter((each) => !paths.includes(each)),
        },
        "PATCH",
        "Saved.",
        () => id,
      );
    }
  };
  const restore = (repository: string, area: Area) => {
    open({ kind: "restore", repository, area });
    void send(
      repository,
      `api/timeline/areas/${encodeURIComponent(area.id)}/restore`,
      {},
      "POST",
      `Restored ${area.name}.`,
      () => area.id,
    );
  };
  /** Moves an area into `to`, "" for the top level; said at the area. */
  const moveTo = (view: AreasView, area: Area, to: string) => {
    const name = view.areas.find((each) => each.id === to)?.name ?? "the other area";
    void send(
      view.repository,
      `api/timeline/areas/${encodeURIComponent(area.id)}`,
      { parent_id: to },
      "PATCH",
      to ? `Moved ${area.name} under ${name}.` : `Moved ${area.name} to the top level.`,
      () => area.id,
    );
  };
  /** The areas an area can move into: not itself or one inside it. */
  const homesFor = (view: AreasView, area: Area) => {
    const within = withinOf(view.areas, area.id);
    return view.areas.filter((each) => !within.has(each.id));
  };
  const actions = (view: AreasView, area: Area): MenuItem[] => {
    const { repository } = view;
    const homeless = !area.parent_id && homesFor(view, area).length === 0;
    return [
      { label: "Edit area", onSelect: () => open({ kind: "edit", repository, area }) },
      { label: "Add child area…", onSelect: () => open({ kind: "child", repository, area }) },
      { label: "Split area…", onSelect: () => open({ kind: "split", repository, area }) },
      {
        label: "Move under…",
        disabled: homeless,
        note: homeless ? "No area it can move under" : undefined,
        onSelect: () => open({ kind: "nest", repository, area }),
      },
      ...(area.parent_id
        ? [
            {
              label: "Move to top level",
              onSelect: () => {
                open({ kind: "unnest", repository, area });
                moveTo(view, area, "");
              },
            },
          ]
        : []),
      {
        label: "Merge into…",
        disabled: view.areas.length < 2,
        note: view.areas.length < 2 ? "There is no other area" : undefined,
        onSelect: () => open({ kind: "merge", repository, area }),
      },
      {
        label: "Retire area…",
        danger: true,
        onSelect: () => open({ kind: "retire", repository, area }),
      },
    ];
  };
  const close = () => setEditing(null);
  const form =
    editing?.kind === "new" ||
    editing?.kind === "edit" ||
    editing?.kind === "split" ||
    editing?.kind === "child"
      ? editing
      : null;
  /** The form open at an area, or with none a repository's New area. */
  const editor = (repository: string, area: Area | null) => {
    if (form?.repository !== repository) return null;
    if (form.kind === "new" ? area !== null : form.area.id !== area?.id) return null;
    return (
      <AreaEditor
        kind={form.kind}
        area={area}
        pending={pending}
        error={error}
        save={(draft) => void save(draft)}
        close={close}
      />
    );
  };
  const view = editing && viewOf(editing.repository);
  const dialog =
    !editing || !view ? null : editing.kind === "merge" || editing.kind === "retire" ? (
      <AreaDialog
        kind={editing.kind}
        area={editing.area}
        others={view.areas.filter((each) => each.id !== editing.area.id)}
        pending={pending}
        error={error}
        close={close}
        confirm={(into) => {
          const at = `api/timeline/areas/${encodeURIComponent(editing.area.id)}`;
          if (editing.kind === "retire")
            void send(
              view.repository,
              `${at}/retire`,
              {},
              "POST",
              `Retired ${editing.area.name}. Restore it from Map history.`,
              () => null,
            );
          else {
            const to = view.areas.find((each) => each.id === into)?.name ?? "the other area";
            void send(
              view.repository,
              `${at}/merge`,
              { into },
              "POST",
              `Merged ${editing.area.name} into ${to}.`,
              () => into,
            );
          }
        }}
      />
    ) : editing.kind === "nest" ? (
      <MoveDialog
        area={editing.area}
        homes={homesFor(view, editing.area)}
        pending={pending}
        error={error}
        close={close}
        confirm={(to) => moveTo(view, editing.area, to)}
      />
    ) : null;
  return {
    notice,
    /** Reads the areas again, after a response changed them. */
    reload,
    /** Why moving the area to the top level failed, while it is the edit
     *  open. */
    moveError: (area: Area) =>
      editing?.kind === "unnest" && editing.area.id === area.id ? error : "",
    restore,
    /** Why a repository's last restore failed, while it is the edit open. */
    restoreError: (repository: string) =>
      editing?.kind === "restore" && editing.repository === repository ? error : "",
    pending,
    startNew: (repository: string) => open({ kind: "new", repository }),
    creating: editing?.kind === "new",
    /** Where a form is open: at an area, or with none at its repository. */
    form: form && {
      repository: form.repository,
      area: form.kind === "new" ? null : form.area.id,
    },
    editor,
    dialog,
    button: (view: AreasView, area: Area) => (
      <MenuButton label={area.name} items={() => actions(view, area)} menu={menu} />
    ),
  };
}
export type AreaEdits = ReturnType<typeof useAreaEdits>;

/** The fields of a new, edited or split area, in place under its heading. */
function AreaEditor({
  kind,
  area,
  pending,
  error,
  save,
  close,
}: {
  kind: "new" | "edit" | "split" | "child";
  area: Area | null;
  pending: boolean;
  error: string;
  save: (draft: Draft) => void;
  close: () => void;
}) {
  const [draft, setDraft] = useState<Draft>(() =>
    kind === "edit" && area
      ? { name: area.name, description: area.description, paths: area.paths.join("\n") }
      : { name: "", description: "", paths: "" },
  );
  const field = (key: keyof Draft) => ({
    value: draft[key],
    onChange: (event: { target: { value: string } }) =>
      setDraft((current) => ({ ...current, [key]: event.target.value })),
  });
  const submit = (event: FormEvent) => {
    event.preventDefault();
    save(draft);
  };
  // The area's paths the branch viewed lacks, while the draft keeps them; a
  // path in no open branch is removed from the draft at one click.
  const kept = pathsOf(draft.paths);
  const elsewhere =
    kind === "edit" ? (area?.elsewhere ?? []).filter((each) => kept.includes(each.path)) : [];
  const remove = (path: string) =>
    setDraft((current) => ({
      ...current,
      paths: current.paths
        .split("\n")
        .filter((line) => pathsOf(line)[0] !== path)
        .join("\n"),
    }));
  const title =
    kind === "new"
      ? "New area"
      : kind === "child"
        ? `New area in ${area?.name}`
        : kind === "split"
          ? `Split ${area?.name}`
          : `Edit ${area?.name}`;
  return (
    <form
      aria-label={title}
      className="features-area-editor"
      onSubmit={submit}
      onKeyDown={(event) => {
        if (event.key === "Escape") {
          event.stopPropagation();
          close();
        }
      }}
    >
      <Field label="Name">
        <input className={fieldClassName()} autoFocus required maxLength={60} {...field("name")} />
      </Field>
      <Field label="Description">
        <input className={fieldClassName()} maxLength={300} {...field("description")} />
      </Field>
      <Field
        label={
          kind === "split"
            ? `Paths to move out, one per line, within ${area?.paths.join(", ")}`
            : "Paths, one per line: a folder holds the files under it"
        }
      >
        <textarea
          className={cn(fieldClassName(), "min-h-20 font-mono")}
          rows={Math.min(8, Math.max(3, lines(draft.paths).length + 1))}
          {...field("paths")}
        />
      </Field>
      {elsewhere.length > 0 ? (
        <ul aria-label="Paths not on this branch" className="features-area-elsewhere text-xs">
          {elsewhere.map((each) => (
            <li key={each.path}>
              <code className="font-mono text-secondary">{each.path}</code>
              <span className="text-tertiary">{elsewhereLabel(each)}</span>
              {each.branches.length === 0 ? (
                <Button
                  variant="ghost"
                  size="compact"
                  aria-label={`Remove ${each.path}`}
                  onClick={() => remove(each.path)}
                >
                  Remove
                </Button>
              ) : null}
            </li>
          ))}
        </ul>
      ) : null}
      {error ? <Alert>{error}</Alert> : null}
      <div className="flex justify-end gap-2">
        <Button variant="ghost" size="compact" onClick={close}>
          Cancel
        </Button>
        <Button type="submit" size="compact" disabled={pending || !draft.name.trim()}>
          {pending
            ? "Saving…"
            : kind === "new" || kind === "child"
              ? "Create area"
              : kind === "split"
                ? "Split"
                : "Save"}
        </Button>
      </div>
    </form>
  );
}

/** Asks before a merge, with the area to merge into, or a retirement: both
 *  take an area off the map. */
function AreaDialog({
  kind,
  area,
  others,
  pending,
  error,
  close,
  confirm,
}: {
  kind: "merge" | "retire";
  area: Area;
  others: Area[];
  pending: boolean;
  error: string;
  close: () => void;
  confirm: (into: string) => void;
}) {
  const dialog = useModal();
  const [into, setInto] = useState(others[0]?.id ?? "");
  const title = kind === "merge" ? `Merge ${area.name}` : `Retire ${area.name}`;
  return (
    <dialog ref={dialog} onCancel={close} aria-label={title} className={dialogClassName()}>
      <form
        className="flex flex-col gap-4"
        onSubmit={(event) => {
          event.preventDefault();
          confirm(into);
        }}
      >
        <div>
          <DialogTitle>{title}</DialogTitle>
          <DialogDetail>
            {kind === "merge"
              ? "Its paths and changes move to the area you pick, and it leaves the map."
              : "It leaves the map; its changes go to the areas holding their code, or to Not in an area. The model will not suggest it again."}
          </DialogDetail>
        </div>
        {kind === "merge" ? (
          <Field label="Merge into">
            <select
              className={fieldClassName({ kind: "select" })}
              value={into}
              onChange={(event) => setInto(event.target.value)}
            >
              {others.map((each) => (
                <option key={each.id} value={each.id}>
                  {each.name}
                </option>
              ))}
            </select>
          </Field>
        ) : null}
        {error ? <Alert>{error}</Alert> : null}
        <DialogActions>
          <Button variant="ghost" size="compact" disabled={pending} onClick={close}>
            Cancel
          </Button>
          <Button
            type="submit"
            size="compact"
            variant={kind === "retire" ? "danger" : "primary"}
            disabled={pending || (kind === "merge" && !into)}
          >
            {kind === "merge" ? "Merge" : "Retire"}
          </Button>
        </DialogActions>
      </form>
    </dialog>
  );
}

/** Asks where to move an area: into another active area, not itself or one
 *  inside it, or to the top level. */
function MoveDialog({
  area,
  homes,
  pending,
  error,
  close,
  confirm,
}: {
  area: Area;
  homes: Area[];
  pending: boolean;
  error: string;
  close: () => void;
  confirm: (to: string) => void;
}) {
  const dialog = useModal();
  // The first place other than where it sits.
  const [to, setTo] = useState(() => homes.find((each) => each.id !== area.parent_id)?.id ?? "");
  const title = `Move ${area.name}`;
  return (
    <dialog ref={dialog} onCancel={close} aria-label={title} className={dialogClassName()}>
      <form
        className="flex flex-col gap-4"
        onSubmit={(event) => {
          event.preventDefault();
          confirm(to);
        }}
      >
        <div>
          <DialogTitle>{title}</DialogTitle>
          <DialogDetail>
            It moves with the areas inside it. Its paths and changes stay its own; the area it moves
            into counts them too.
          </DialogDetail>
        </div>
        <Field label="Move under">
          <select
            className={fieldClassName({ kind: "select" })}
            value={to}
            onChange={(event) => setTo(event.target.value)}
          >
            <option value="">Top level</option>
            {homes.map((each) => (
              <option key={each.id} value={each.id}>
                {areaOption(each)}
              </option>
            ))}
          </select>
        </Field>
        {error ? <Alert>{error}</Alert> : null}
        <DialogActions>
          <Button variant="ghost" size="compact" disabled={pending} onClick={close}>
            Cancel
          </Button>
          <Button type="submit" size="compact" disabled={pending || to === (area.parent_id ?? "")}>
            Move
          </Button>
        </DialogActions>
      </form>
    </dialog>
  );
}

const KINDS: Record<string, string> = {
  create: "Created",
  rename: "Renamed",
  describe: "Described",
  paths: "Paths",
  merge: "Merged",
  split: "Split",
  retire: "Retired",
  restore: "Restored",
  path_renamed: "Path renamed",
  path_gone: "Path gone",
  feature_moved: "Change moved",
  feature_area_set: "Area set",
  carried_over: "Carried over a rebuild",
  features_followed: "Changes followed",
  rebuild: "Rebuild",
  pull_placed: "Pull request placed",
  pull_moved: "Pull request moved",
  feature_started: "Change started",
  feature_merged: "Changes merged",
  feature_split: "Change split",
  feature_renamed: "Change renamed",
  feature_described: "Change described",
  kept: "Kept",
  moved: "Moved",
  undone: "Undone",
  wrong: "Marked wrong",
  nest: "Moved",
};

/** Who made a change: a person by login (or, without one, by the name
 *  their clone gives), the model with its prompt version, or the code. */
export function changeActor(change: AreaChange): string {
  if (change.actor === "person") return change.login || "A person";
  if (change.actor === "model")
    return change.prompt_version ? `Model (${change.prompt_version})` : "Model";
  return "Code";
}

/** A feature that followed a change of the map, as its record names it. */
type FollowedFeature = { feature: string; title?: string; from?: string; to?: string };

/** One entry of Map history: a record and, for a person's edit, the
 *  features that followed it, recorded in the same moment. */
export type MapEntry = { change: AreaChange; followed: FollowedFeature[] };

const followedOf = (change: AreaChange): FollowedFeature[] =>
  change.kind === "features_followed" && Array.isArray(change.detail?.features)
    ? (change.detail.features as FollowedFeature[]).filter(
        (each) => typeof each?.feature === "string",
      )
    : [];

/** The records as Map history lists them, newest first: the features that
 *  followed a person's edit join the edit's entry. The edit and its
 *  follow-up are written in one transaction, the follow-up last, so it is
 *  the record just before the edit's, within a few seconds. A model pass
 *  writes several records for several areas, so what followed it stays an
 *  entry of its own. */
export function mapEntries(changes: AreaChange[]): MapEntry[] {
  const entries: MapEntry[] = [];
  for (let at = 0; at < changes.length; at++) {
    const change = changes[at]!;
    const next = changes[at + 1];
    if (
      change.kind === "features_followed" &&
      next &&
      next.actor === "person" &&
      Math.abs(Date.parse(change.at) - Date.parse(next.at)) < 5000
    ) {
      entries.push({ change: next, followed: followedOf(change) });
      at++;
    } else entries.push({ change, followed: followedOf(change) });
  }
  return entries;
}

const strings = (value: unknown): string[] =>
  Array.isArray(value) ? value.filter((each) => typeof each === "string") : [];

/** The paths a record moved, as it lists them: added and removed, or the
 *  paths an area was made, split, merged or restored with. */
export function changePaths(change: AreaChange): string {
  const detail = change.detail ?? {};
  const added = strings(detail.added);
  const removed = strings(detail.removed);
  if (added.length > 0 || removed.length > 0)
    return [
      added.length > 0 ? `Added ${added.join(", ")}` : "",
      removed.length > 0 ? `Removed ${removed.join(", ")}` : "",
    ]
      .filter(Boolean)
      .join(" · ");
  const paths = strings(detail.paths);
  return paths.length > 0 && change.kind !== "retire" ? `Paths ${paths.join(", ")}` : "";
}

const CHANGES_PAGE = 100;

/** What Map history lists: every record, what people did not make in the
 *  last 14 days, or the model's unsure placements no one answered; each with
 *  what it says beside the filter and when it has none. */
const CHANGE_FILTERS = {
  all: {
    label: "All",
    hint: "",
    title: "No map history yet",
    empty: "What the model and people did to changes and areas is listed here.",
  },
  new: {
    label: "New",
    hint: "Changes and areas made in the last 14 days, not by people",
    title: "Nothing new",
    empty: "Changes and areas made in the last 14 days, not by people, are listed here.",
  },
  unsure: {
    label: "Unsure",
    hint: "Placements where the evidence points elsewhere or the model could not see everything",
    title: "Nothing unsure",
    empty: "Such placements are listed here, each with why.",
  },
};
type ChangeFilter = keyof typeof CHANGE_FILTERS;

/** What a record's line says it is: its kind, then the last answer to it. */
function changeNote(change: AreaChange): string {
  const last = change.responses?.at(-1);
  return [change, last]
    .filter((each) => each !== undefined)
    .map((each) => KINDS[each.kind] ?? each.kind)
    .join(" · ");
}

/** The records the reader opened, so they are open when the log is drawn
 *  again, after another page too (as `useLastRow` keeps a list's row). */
const openedRecords = new Set<string>();

/** The strip over the log, whose tabs its filters are. */
const TABLIST = "map-changes";

/** "Map history": the repository's retired areas, each restored from its
 *  ⋯, then its change records of areas and features, newest first, 100 at a
 *  time (all, or those a filter keeps), each with the responses answering it
 *  and a ⋯ of those it takes; a feature opens from its record, by `link`,
 *  and the pull request it is about by its number. */
export function MapChanges({
  repository,
  view,
  revision,
  link,
  pullRequestHref,
  edits,
  menu,
}: {
  repository: string;
  view: AreasView | null;
  revision: number;
  link: (feature: string) => { href: string; onClick: (event: React.MouseEvent) => void };
  pullRequestHref: (number: number) => string;
  edits: AreaEdits;
  menu: ReturnType<typeof useContextMenu>;
}) {
  const [changes, setChanges] = useState<AreaChange[] | null>(null);
  const [failed, setFailed] = useState(false);
  const [more, setMore] = useState(true);
  // The next page on its way, which the button waits for, or failed.
  const [loading, setLoading] = useState<"idle" | "loading" | "failed">("idle");
  const [again, setAgain] = useState(0);
  const [filter, setFilter] = useState<ChangeFilter>("all");
  // The filter was switched: the list reads in place, under the filter.
  const [switched, setSwitched] = useState(false);
  // The records open in place, by id, as they were when the log was left.
  const [opened, setOpened] = useState<ReadonlySet<string>>(() => new Set(openedRecords));
  const setOpen = (id: string, open: boolean) => {
    if (open) openedRecords.add(id);
    else openedRecords.delete(id);
    setOpened(new Set(openedRecords));
  };
  // Counts the reads of the first page, for another filter or after a log
  // change, so a later page read for the list before is dropped.
  const generation = useRef(0);
  // Read again, the list keeps as many records as it showed.
  const shown = useRef(CHANGES_PAGE);
  const read = useCallback(
    async (before: string, signal?: AbortSignal, limit = CHANGES_PAGE) => {
      const params = new URLSearchParams({ repository, limit: String(limit) });
      if (before) params.set("before", before);
      if (filter !== "all") params.set("filter", filter);
      const body = await request<{ changes?: AreaChange[] }>(
        `api/timeline/areas/changes?${params}`,
        undefined,
        "GET",
        signal,
      );
      const page = body.changes ?? [];
      return { page, more: page.length === limit };
    },
    [repository, filter],
  );
  useEffect(() => {
    const abort = new AbortController();
    generation.current++;
    setFailed(false);
    setLoading("idle");
    read("", abort.signal, Math.min(shown.current, 500)).then(
      (first) => {
        if (abort.signal.aborted) return;
        // A page asked for while this was read went on from the list before.
        generation.current++;
        setLoading("idle");
        setChanges(first.page);
        setMore(first.more);
      },
      () => {
        if (!abort.signal.aborted) setFailed(true);
      },
    );
    return () => abort.abort();
  }, [read, revision, again]);
  const loadMore = () => {
    const asked = generation.current;
    setLoading("loading");
    void read(changes!.at(-1)!.id).then(
      (next) => {
        if (generation.current !== asked) return;
        setChanges((was) => {
          const all = [...(was ?? []), ...next.page];
          shown.current = all.length;
          return all;
        });
        setMore(next.more);
        setLoading("idle");
      },
      () => {
        if (generation.current === asked) setLoading("failed");
      },
    );
  };
  // An answered entry leaves Unsure at once, as the server leaves it out.
  const listed = (changes ?? []).filter((each) => filter !== "unsure" || !each.responses?.length);
  // Where the entry last answered was, in the list as it stood then.
  const left = useRef<{ id: string; at: number; of: AreaChange[] | null } | null>(null);
  const list = useRef<HTMLUListElement>(null);
  const filterBar = useRef<HTMLDivElement>(null);
  // Every entry read was answered: the next ones are read.
  const drained = changes !== null && changes.length > 0 && listed.length === 0 && more;
  useEffect(() => {
    if (drained) setAgain((n) => n + 1);
  }, [drained]);
  const responses = useChangeResponses({
    repository,
    areas: view?.areas ?? [],
    // The record as it stands now, with its new response; when it cannot
    // be read back, the list is read again.
    answered: (change, id) => {
      left.current = { id, at: listed.findIndex((each) => each.id === id), of: changes };
      // A response to an area's change changed the tree and its pickers.
      if (
        !change ||
        change.area_id ||
        responseTarget(change) === "area" ||
        change.kind === "feature_area_set"
      )
        edits.reload();
      if (!change) return setAgain((n) => n + 1);
      // Its answer is listed in it.
      setOpen(change.id, true);
      // A list still being read stays so.
      setChanges(
        (current) => current?.map((each) => (each.id === change.id ? change : each)) ?? null,
      );
    },
  });
  // The keys go on from where an answered entry was when it left the list
  // with them, or from the filter when it was the last: once the list is the
  // one after the answer and the dialog, which a refusal keeps open, closed.
  const answering = responses.dialog !== null;
  useEffect(() => {
    const was = left.current;
    if (!changes || !was || answering || changes === was.of) return;
    left.current = null;
    if (listed.some((each) => each.id === was.id) || document.activeElement !== document.body)
      return;
    const entries = list.current?.querySelectorAll<HTMLElement>(".row-menu-button") ?? [];
    const next =
      entries[Math.min(was.at, entries.length - 1)] ??
      filterBar.current?.querySelector<HTMLElement>('[aria-selected="true"]');
    next?.focus();
  }, [changes, answering]);
  const names = new Map<string, string>();
  for (const area of [...(view?.areas ?? []), ...(view?.retired ?? [])])
    names.set(area.id, area.name);
  const retired = view?.retired ?? [];
  const restoring = (area: Area): MenuItem[] => [
    {
      label: "Restore area",
      disabled: edits.pending,
      onSelect: () => edits.restore(repository, area),
    },
  ];
  const retiredList =
    retired.length > 0 ? (
      <ListSection title="Retired areas" count={retired.length}>
        {retired.map((area) => (
          <ListRow
            key={area.id}
            className="features-change"
            onContextMenu={(event) => {
              event.preventDefault();
              menu.open(event, restoring(area), area.name);
            }}
          >
            <div className="min-w-0">
              <p className="break-words text-primary">{area.name}</p>
              <p className="break-words text-xs text-tertiary">
                {[
                  area.merged_into
                    ? `Merged into ${names.get(area.merged_into) ?? "another area"}`
                    : "Retired",
                  area.paths.join(", "),
                ]
                  .filter(Boolean)
                  .join(" · ")}
              </p>
            </div>
            <MenuButton label={area.name} items={() => restoring(area)} menu={menu} />
          </ListRow>
        ))}
      </ListSection>
    ) : null;
  const status = (
    <>
      {edits.notice?.area && edits.notice.repository === repository ? (
        <p role="status" className="features-area-notice text-xs text-secondary">
          {edits.notice.text}
        </p>
      ) : null}
      {edits.restoreError(repository) ? (
        <Alert className="mx-6 mb-2">{edits.restoreError(repository)}</Alert>
      ) : null}
    </>
  );
  if (failed && !changes && !switched)
    return (
      <>
        {status}
        {retiredList}
        <ReadFailed what="the map history" retry={() => setAgain((n) => n + 1)} />
      </>
    );
  const filters = (
    <div ref={filterBar} className="flex flex-col gap-2 px-4 pb-2 sm:px-6">
      <SegmentedControl
        variant="tabs"
        tablist={TABLIST}
        label="Show entries"
        value={filter}
        onChange={(next) => {
          if (next === filter) return;
          shown.current = CHANGES_PAGE;
          setChanges(null);
          setFailed(false);
          setLoading("idle");
          setSwitched(true);
          responses.dismiss();
          setFilter(next);
        }}
        items={(Object.keys(CHANGE_FILTERS) as ChangeFilter[]).map((value) => ({
          value,
          label: CHANGE_FILTERS[value].label,
        }))}
      />
      {CHANGE_FILTERS[filter].hint ? (
        <p className="text-xs text-tertiary">{CHANGE_FILTERS[filter].hint}</p>
      ) : null}
    </div>
  );
  if (!changes && !switched) return <LoadingStatus block>Loading map history…</LoadingStatus>;
  return (
    <>
      {status}
      {retiredList}
      {responses.dialog}
      {retiredList ? <ListHeading title="Entries" /> : null}
      {filters}
      <div {...tabPanelProps(TABLIST, filter, true)}>
        {failed && changes ? (
          <RetryAlert retry={() => setAgain((n) => n + 1)}>
            Couldn't read the map history again.
          </RetryAlert>
        ) : null}
        {/* A refused answer whose entry left the list, changed since. */}
        {changes &&
        responses.refusal &&
        !listed.some((each) => each.id === responses.refusal?.id) ? (
          <Alert className="mx-6 mb-2">{responses.refusal.message}</Alert>
        ) : null}
        {!changes || (drained && !failed) ? (
          failed ? (
            <ReadFailed what="the map history" retry={() => setAgain((n) => n + 1)} />
          ) : (
            <LoadingStatus block>Loading map history…</LoadingStatus>
          )
        ) : listed.length === 0 ? (
          drained ? null : (
            <Empty variant="page" title={CHANGE_FILTERS[filter].title}>
              {CHANGE_FILTERS[filter].empty}
            </Empty>
          )
        ) : (
          <>
            <ul ref={list} aria-label="Map history" className="list">
              {mapEntries(listed).map(({ change, followed }) => {
                const feature = changeFeature(change);
                const actions = () => responses.items(change);
                const refusal =
                  responses.refusal?.id === change.id ? responses.refusal.message : "";
                const area = change.area_id ? names.get(change.area_id) : undefined;
                const paths = changePaths(change);
                const unsure = unsureReason(change);
                const pull = change.detail?.pull_request;
                const pullTitle = change.detail?.pull_title;
                const places = (each: { from?: string; to?: string }) =>
                  `${names.get(each.from ?? "") ?? "no area"} → ${names.get(each.to ?? "") ?? "no area"}`;
                const route = (each: FollowedFeature) =>
                  [each.from, each.to].some(Boolean) ? ` (${places(each)})` : "";
                // Where a feature whose area was set was and is now.
                const set =
                  change.kind === "feature_area_set"
                    ? (change.detail as { from?: string; to?: string } | null)
                    : null;
                return (
                  <ChangeLine
                    key={change.id}
                    kind={change.kind}
                    reason={change.reason}
                    link={feature ? link(feature) : undefined}
                    note={
                      <>
                        {changeNote(change)}
                        {typeof pull === "number" ? (
                          <>
                            {" · "}
                            <ViewerLink
                              className={cn(
                                "rounded-xs underline-offset-2 hover:underline",
                                FOCUS_RING,
                              )}
                              href={pullRequestHref(pull)}
                              title={typeof pullTitle === "string" ? pullTitle : undefined}
                            >
                              #{pull}
                            </ViewerLink>
                          </>
                        ) : null}
                      </>
                    }
                    at={change.at}
                    expanded={opened.has(change.id)}
                    onToggle={() => setOpen(change.id, !opened.has(change.id))}
                    onContextMenu={(event) => menu.open(event, actions(), change.reason)}
                    action={
                      actions().length > 0 ? (
                        <MenuButton label={change.reason} items={actions} menu={menu} />
                      ) : null
                    }
                    detail={unsure ? `Unsure: ${unsure}` : undefined}
                    below={refusal ? <Alert className="mx-6 mb-2">{refusal}</Alert> : null}
                  >
                    <p className="text-xs text-tertiary">
                      {[changeActor(change), KINDS[change.kind] ?? change.kind, area]
                        .filter(Boolean)
                        .join(" · ")}
                    </p>
                    {paths ? (
                      <p className="break-words font-mono text-xs text-secondary">{paths}</p>
                    ) : null}
                    {set && (set.from ?? "") !== (set.to ?? "") ? (
                      <p className="text-base break-words text-secondary">
                        {places(set).replace(/^no area/, "No area")}
                      </p>
                    ) : null}
                    {followed.length > 0 ? (
                      <p className="text-base break-words text-secondary">
                        {change.kind === "features_followed" ? "" : "Changes moved: "}
                        {followed.map((each, index) => (
                          <span key={each.feature}>
                            {index > 0 ? ", " : ""}
                            <ViewerLink
                              className={cn(
                                "rounded-xs underline-offset-2 hover:underline",
                                FOCUS_RING,
                              )}
                              {...link(each.feature)}
                            >
                              {each.title || "Untitled change"}
                            </ViewerLink>
                            {route(each)}
                          </span>
                        ))}
                      </p>
                    ) : null}
                    {change.responses?.length ? (
                      <ul aria-label="Responses" className="flex flex-col gap-0.5">
                        {change.responses.map((each) => (
                          <li key={each.id} className="text-xs text-secondary" title={each.at}>
                            {responseLine(each)}
                          </li>
                        ))}
                      </ul>
                    ) : null}
                    {change.kind === "carried_over" ? (
                      <CarriedOver
                        id={change.id}
                        groups={carriedGroups(change, names)}
                        link={link}
                      />
                    ) : null}
                  </ChangeLine>
                );
              })}
            </ul>
          </>
        )}
        {listed.length > 0 && more ? (
          <div className="features-more">
            {loading === "failed" ? (
              <RetryAlert retry={loadMore}>Couldn't load more entries.</RetryAlert>
            ) : (
              <Button
                variant="secondary"
                size="compact"
                disabled={loading === "loading"}
                onClick={loadMore}
              >
                {loading === "loading" ? "Loading…" : `Show ${formatCount(CHANGES_PAGE)} more`}
              </Button>
            )}
          </div>
        ) : null}
      </div>
      {/* The other tabs' panels, for the tabs to name. */}
      {Object.keys(CHANGE_FILTERS).map((value) =>
        value === filter ? null : <div key={value} {...tabPanelProps(TABLIST, value, false)} />,
      )}
    </>
  );
}
