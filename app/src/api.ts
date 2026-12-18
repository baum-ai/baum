import { formatUSD } from "@baum/viewer/components/format";
import type { ReviewDocument } from "@baum/viewer/review-document";
import { chromeOf } from "./review-view/chrome";
import { parseReviewV2, REVIEW_V2, type ReviewV2 } from "./review-view/document";
import { withReview } from "./review-view/model";
export type Clone = {
  id: string;
  path: string;
  repository: string;
  available: boolean;
  settings: {
    /** null follows the global automatic generation preference. */
    automatic: boolean | null;
    /** Decision capture for this repository: false turns it off, null and
     *  true follow the global switches. Absent from an older daemon. */
    decisions?: boolean | null;
    /** The saved tile types pinned to this repository, which its reviews
     *  always fill (Settings › Tile library sets them); absent when none
     *  are. */
    tiles?: TileSettings | null;
    /** The review unit scopers this repository runs side by side; absent
     *  or null is DEFAULT_UNIT_SCOPERS. */
    unit_scopers?: UnitScoper[] | null;
    /** The one scoper an older app picked, on beside unit_scopers until
     *  the next save stores the set. */
    unit_scoper?: UnitScoper;
    /** The time-window scoper's window in days, without Linear cycles;
     *  absent is two weeks. */
    unit_window_days?: number;
  };
};
/** What a repository's review units are made at: an agent session's goal,
 *  an issue or a project of the issue tracker (Linear), a sprint (a time
 *  window) or a feature. */
export type UnitScoper = "session" | "issue" | "project" | "time_window" | "feature";

/** The review unit scopers a repository runs until it lists its own:
 *  agent sessions and issues and projects, not sprints or features. */
export const DEFAULT_UNIT_SCOPERS: UnitScoper[] = ["session", "issue", "project"];

/** The review unit scopers, in the order the setting lists them: what
 *  each groups a repository's work by, named as the setting lists them and,
 *  `one`, as a unit's badge names its scoper. */
export const UNIT_SCOPERS: { id: UnitScoper; name: string; one: string; detail: string }[] = [
  {
    id: "session",
    one: "Agent session",
    name: "Agent sessions",
    detail:
      "A session's goal and the pull requests it opened or committed to. Off hides this repository's session units until it is on again.",
  },
  {
    id: "feature",
    one: "Feature",
    name: "Features",
    detail: "Features from the feature log: each one's open pull requests, merged ones as context.",
  },
  {
    id: "issue",
    one: "Issue",
    name: "Issues",
    detail:
      "Issues in your issue tracker (Linear) with open pull requests: the pull requests and sessions of the last 30 days that name them.",
  },
  {
    id: "project",
    one: "Project",
    name: "Projects",
    detail:
      "The same work across the issues of a project in your issue tracker (Linear), with the project's description as the intent.",
  },
  {
    id: "time_window",
    one: "Sprint",
    name: "Sprints",
    detail:
      "Work merged in a Linear cycle or a 1–4 week window, including commits without a pull request.",
  },
];
/** A repository's tile settings: the library types pinned to it. */
export type TileSettings = { types?: string[] };
export type Repository = {
  repository: string;
  settings: Clone["settings"];
  clones: Clone[];
  /** Names GitHub forwards to the repository that its clones' remotes were
   *  registered with. */
  earlier_names?: string[];
};
export class LocalRequestError extends Error {
  code?: string;
  status?: number;
  /** The error's JSON body, for a refusal that carries more than its code
   *  (the session panel's `operation_changed` holds the new summary). */
  body?: unknown;
  constructor(message: string, code?: string, status?: number, body?: unknown) {
    super(message);
    this.code = code;
    this.status = status;
    this.body = body;
  }
}
export type GitHubState = {
  review: "" | "approved" | "changes_requested" | "commented" | "unreviewed";
  checks: "" | "passing" | "failing" | "running" | "none";
  merge: "" | "ready" | "conflict" | "blocked" | "draft";
  unresolved: number | null;
  unresolved_capped: boolean;
};
export type PR = GitHubState & {
  repository: string;
  number: number;
  head_sha: string;
  title: string;
  author?: string;
  /** The author is a bot (a GitHub App), not a person. Absent in older snapshots. */
  author_bot?: boolean;
  url: string;
  state: string;
  draft: boolean;
  fork: boolean;
  authored_by_me: boolean;
  review_requested_from_me: boolean;
  /** The person is among its first 20 assignees; absent in data from an older daemon. */
  assigned_to_me?: boolean;
  /** It has an assignee; absent in data from an older daemon. */
  assigned?: boolean;
  /** A review is requested from someone, a person or a team; absent in data
   *  from an older daemon. */
  review_requested?: boolean;
  author_has_write: boolean | null;
  team_membership_known: boolean;
  head_ref?: string;
  /** The branch it merges into; absent in data from an older daemon. */
  base_ref?: string;
  /** Lines added and deleted and files changed across the pull request, as
   *  GitHub counts them; absent or zero in data from an older daemon. */
  additions?: number;
  deletions?: number;
  changed_files?: number;
  /** Whether the signed-in account may push to the repository, which a fix
   *  needs; null or absent when GitHub did not say. */
  viewer_can_push?: boolean | null;
  /** GitHub says the branch is out of date with its base and not conflicting,
   *  which Update branch fixes; absent in data from an older daemon. */
  behind?: boolean;
  /** When it was opened and last updated on GitHub (RFC 3339); absent in
   *  data from an older daemon. */
  created_at?: string;
  updated_at?: string;
  /** GitHub still waits for a required approving review. False when none is
   *  required or the one required is given; null or absent when unknown. */
  review_required?: boolean | null;
};
export type Entry = GitHubState & {
  review_minutes: number | null;
  pull_request: PR;
  clone_id?: string;
  /** The repository has no available clone: listed from discovery, and a review waits for one. */
  needs_clone?: boolean;
  status: string;
  version_count: number;
  latest: {
    version: number;
    generated_at: string;
    backend: string;
    model: string;
    recorded_cost_usd: number | null;
  } | null;
  risk_score: { score: number | null; status: string } | null;
  /** The latest review's verdict points to do after merging, by their text
   *  (`when: "after"`); absent when there are none, and from an older daemon. */
  after_steps?: string[];
  /** A newer head the latest review was found to still cover: with
   *  automatic reviews set to On change, the agent read what it changed and
   *  kept the review, which is then current at that head. Absent when there
   *  is none, and from an older daemon. */
  kept?: { head: string; reason: string; kept_at: string };
  historical: boolean;
  /** The repository's list is not current (discovery failed, unvalidated or past its next poll). Age is not part of it: see `metadataStale`. */
  stale: boolean;
  /** When the pull request's state, head and checks were fetched (RFC 3339). */
  metadata_fetched_at?: string;
  /** When the observation applied to the entry was fetched (RFC 3339); absent
   *  without one. `metadataStale` counts its age. */
  observed_at?: string;
  failure_reason?: string;
  store_error?: string;
};
export type Usage = {
  Input: number;
  Output: number;
  CacheRead: number;
  CacheCreate: number;
  CacheCreate1h: number | null;
  Speed: string | null;
  MinPrompt: number | null;
  MaxPrompt: number | null;
  Unreported: boolean;
};
export type Accounting = {
  usage: Usage;
  charged_tokens: number;
  attempts: {
    model: string;
    model_source?: string;
    usage: Usage;
    calls: number;
    charged_tokens: number;
    failed: boolean;
  }[];
};
/** A named set of 2 to 8 open pull requests of one repository, reviewed as one. */
export type ReviewGroup = {
  id: string;
  repository: string;
  name: string;
  members: number[];
  /** baum made the group for stacked pull requests, not a person. */
  stack?: boolean;
  /**
   * A stack group's members that are no longer open, ascending: still part of
   * the stack, in place, but not reviewed. `unknown`: not open any more, and
   * not yet seen whether it merged.
   */
  landed?: { number: number; state: "merged" | "closed" | "unknown" }[];
  created_at: string;
  updated_at: string;
  version_count: number;
  latest: {
    version: number;
    generated_at: string;
    backend: string;
    model: string;
    recorded_cost_usd: number | null;
  } | null;
  /** The latest version's risk; a stack's is its riskiest member review's. */
  risk_score: {
    score: number | null;
    status: string;
    reasons?: { section: string; text: string }[];
  } | null;
  /** The members the latest version covered, with the heads it read. */
  reviewed: { number: number; head_sha: string; review_version: number }[];
  outdated: boolean;
  /** A group's or a stack's members the reader approved at their current
   *  head; a unit's are `unit.approved`. Absent when none, and from an older
   *  daemon. */
  approved?: number[];
  /** A stack's overview, in place of a combined review; absent for a group a
   *  person made (and from an older daemon). */
  overview?: StackOverviewData;
  /** A review unit read as a group: its kind, intent and the scoper that
   *  made it. Its members and why they are in it are `api/units/<id>`'s. */
  unit?: {
    kind: string;
    intent: string;
    scoper: string;
    /** How many commits without a pull request it holds; absent from an
     *  older daemon. */
    commits?: number;
    /** Its pull requests that merged or closed unmerged, its open ones
     *  the reader approved at their current head, and the reader's own
     *  open ones not approved, which are not left to review; absent from
     *  an older daemon. */
    merged?: number[];
    closed?: number[];
    /** Its merged pull requests without a saved review, which its review
     *  does not read, so they count toward no unit; absent from an older
     *  daemon. */
    unread?: number[];
    approved?: number[];
    own?: number[];
  };
  /** A unit no longer shown (not chosen, removed, or of fewer than two pull
   *  requests) whose saved reviews its page still shows, read only. Only
   *  `api/groups/<id>` answers one. */
  read_only?: boolean;
};
/** What a stack's page shows beside its pull requests, from their saved
 *  reviews. */
export type StackOverviewData = {
  /** The open pull request whose saved review scores the highest risk. */
  riskiest?: number;
  /** How many open pull requests have a saved review. */
  reviewed: number;
  /** A few sentences about the whole stack, written from those reviews. */
  summary: {
    text: string;
    model: string;
    created_at: string;
    members: { number: number; review_version: number }[];
  } | null;
  /** The summary read every open pull request's latest saved review. */
  current: boolean;
};
export const MAX_GROUP_MEMBERS = 8;
/** An older daemon answers 404 or `available: false`: no groups. */
export function parseGroups(body: unknown): ReviewGroup[] {
  const list = (body as { available?: unknown; groups?: unknown } | null)?.groups;
  return (body as { available?: unknown } | null)?.available !== false && Array.isArray(list)
    ? (list as ReviewGroup[])
    : [];
}
/** A unit's pull requests by what is left: those still to review (open, not
 *  approved by the reader and not the reader's own), the reader's own, and
 *  its done work, approved or merged. A
 *  group's or a stack's are all open (a stack's landed ones are not members),
 *  with its approved ones. */
export function unitProgress(group: Pick<ReviewGroup, "members" | "unit" | "approved">) {
  const merged = group.unit?.merged ?? [];
  const closed = group.unit?.closed ?? [];
  return splitDone(
    group.members.map((number) => ({
      number,
      state: merged.includes(number) ? "merged" : closed.includes(number) ? "closed" : "open",
    })),
    group.unit?.approved ?? group.approved ?? [],
    group.unit?.own ?? [],
  );
}

/** A unit's pull requests that are not left to review though open: those
 *  the reader approved and the reader's own, as `api/groups` reports them. */
export type UnitDone = { approved?: number[]; own?: number[] };

/** Pull requests by what is left: `toReview` (open, not in `approved`, the
 *  reader's approvals, nor in `own`, the reader's own), the reader's own
 *  `own`, `unknown` (state "", not known, and no review page: neither to
 *  review nor done) and
 *  the done ones, `approved`, `merged` and `closed`; `open` is to review,
 *  own, approved and unknown. A state other than merged or closed is open. */
export function splitDone<P extends { number: number; state: string; review_page?: boolean }>(
  pulls: P[],
  approved: number[],
  own: number[] = [],
) {
  const open = pulls.filter((p) => p.state !== "merged" && p.state !== "closed");
  const unknown = open.filter(
    (p) =>
      p.state === "" && !p.review_page && !approved.includes(p.number) && !own.includes(p.number),
  );
  return {
    open,
    unknown,
    toReview: open.filter(
      (p) => !approved.includes(p.number) && !own.includes(p.number) && !unknown.includes(p),
    ),
    own: open.filter((p) => !approved.includes(p.number) && own.includes(p.number)),
    approved: open.filter((p) => approved.includes(p.number)),
    merged: pulls.filter((p) => p.state === "merged"),
    closed: pulls.filter((p) => p.state === "closed"),
  };
}

/** The label of a section of a unit's review that covers only done work:
 *  "Merged" when every pull request it covers merged, "Closed" when they all
 *  closed unmerged, else "Approved by you" when each is merged, closed or
 *  approved. Null when one is to review or no longer in the unit. */
export function doneSection(
  group: Pick<ReviewGroup, "unit">,
  pulls: number[] | undefined,
): "Merged" | "Closed" | "Approved by you" | null {
  const { merged = [], closed = [], approved = [] } = group.unit ?? {};
  if (!pulls?.length) return null;
  if (pulls.every((n) => merged.includes(n))) return "Merged";
  if (pulls.every((n) => closed.includes(n))) return "Closed";
  return pulls.every((n) => merged.includes(n) || closed.includes(n) || approved.includes(n))
    ? "Approved by you"
    : null;
}

/** A unit, group or stack that asks the reader for no review: it has open
 *  pull requests and the reader approved them all. `open`, when given, says
 *  which of a group's or a stack's members are still open, as a person's
 *  group keeps those that merged or closed; a unit knows its own. */
export function groupSettled(
  group: Pick<ReviewGroup, "members" | "unit" | "approved">,
  open?: (number: number) => boolean,
) {
  const members = group.unit || !open ? group.members : group.members.filter(open);
  const progress = unitProgress({ ...group, members });
  return progress.open.length > 0 && progress.toReview.length === 0;
}

/** A unit's label by what is left to review, then its done work:
 *  ["Unit of 3", "4 merged"], or ["Unit", "2 approved"] once nothing is left.
 *  `held`, the pull requests a list's row of it holds, narrows the count and
 *  the approved ones to them (merged ones are in no list's row); `elsewhere`, those of its pull requests other rows of the list hold,
 *  names those left to review: ["Unit of 2", "#7 in another row"]. */
export function unitLabelParts(
  group: Pick<ReviewGroup, "members" | "unit">,
  held?: number[],
  elsewhere: number[] = [],
) {
  const { toReview, own, approved, merged } = unitProgress(group);
  const mine = <P extends { number: number }>(pulls: P[]) =>
    held ? pulls.filter((p) => held.includes(p.number)) : pulls;
  const here = mine(toReview);
  const done = mine(approved);
  const yours = mine(own);
  const away = toReview.filter((p) => elsewhere.includes(p.number)).map((p) => `#${p.number}`);
  return [
    here.length > 0 ? `Unit of ${here.length}` : "Unit",
    away.length > 0
      ? `${away.join(", ")} in ${away.length > 1 ? "other rows" : "another row"}`
      : "",
    yours.length > 0 ? `${yours.length} yours` : "",
    done.length > 0 ? `${done.length} approved` : "",
    merged.length > 0 ? `${merged.length} merged` : "",
  ].filter(Boolean);
}

/** "Stack", "Unit" or "Group": what a review group is, in a word. */
export function groupKind(group: Pick<ReviewGroup, "stack" | "unit">) {
  return group.stack ? "Stack" : group.unit ? "Unit" : "Group";
}
/** The review groups that take a row of their own in a list of pull
 *  requests, each with the rows it holds in member order. A pull request is
 *  held by one row only: a group a person made first, then a review unit
 *  (oldest first), then a stack. A unit takes a row only for two or more
 *  pull requests no other row holds, so a pull request in several units, or
 *  a unit's lone shown pull request, stays where it is; and a stack keeps
 *  its row when every one of them is in it, for its merge order and
 *  overview. Such a unit is reached from its pull requests' "Part of".
 *  Without `units` (the Pull requests list unless the person turned its units
 *  on) no unit takes a row; groups and stacks are as they were. */
export function groupRows<R>(
  groups: ReviewGroup[],
  rows: R[],
  pullOf: (row: R) => { repository: string; number: number },
  { units = true }: { units?: boolean } = {},
): { group: ReviewGroup; members: R[]; elsewhere: number[] }[] {
  if (!units) groups = groups.filter((group) => !group.unit);
  const rank = (group: ReviewGroup) => (group.stack ? 2 : group.unit ? 1 : 0);
  const created = (group: ReviewGroup) => (group.unit ? Date.parse(group.created_at) || 0 : 0);
  const held = new Set<R>();
  const out: { group: ReviewGroup; members: R[]; elsewhere: number[] }[] = [];
  for (const group of [...groups].sort((a, b) => rank(a) - rank(b) || created(a) - created(b))) {
    const members = rows
      .filter((row) => {
        const pr = pullOf(row);
        return (
          !held.has(row) &&
          sameRepository(pr.repository, group.repository) &&
          group.members.includes(pr.number)
        );
      })
      .sort(
        (a, b) => group.members.indexOf(pullOf(a).number) - group.members.indexOf(pullOf(b).number),
      );
    if (members.length < (group.unit ? 2 : 1)) continue;
    if (
      group.unit &&
      groups.some(
        (stack) =>
          stack.stack &&
          sameRepository(stack.repository, group.repository) &&
          members.every((m) => stack.members.includes(pullOf(m).number)),
      )
    )
      continue;
    for (const member of members) held.add(member);
    out.push({ group, members, elsewhere: [] });
  }
  // What each row's group has in the other rows.
  for (const line of out)
    line.elsewhere = out
      .filter((other) => other !== line)
      .flatMap((other) => other.members.map(pullOf))
      .filter(
        (pr) =>
          sameRepository(pr.repository, line.group.repository) &&
          line.group.members.includes(pr.number),
      )
      .map((pr) => pr.number);
  return out;
}
export function sameRepository(a: string, b: string) {
  return a.toLowerCase() === b.toLowerCase();
}
/** One prompt baum uses, as `api/settings/prompts` lists it. */
export type PromptEntry = {
  id: string;
  title: string;
  group: "reviews" | "fixes" | "extraction";
  used_by: string;
  default_text: string;
  default_version: string;
  /** The person's replacement at this level; null when there is none. */
  custom_text: string | null;
  based_on: string | null;
  outdated: boolean;
  safety_rules: { id: string; label: string; text: string }[];
  missing_safety_rules: string[];
  /** A stored custom text that no longer passes validation: jobs skip it. */
  invalid?: boolean;
  invalid_reason?: string | null;
};
/** A prompt as `api/repositories/{owner}/{name}/prompts` lists it: `custom_text`
 *  is the repository's own, `inherited_text` what it falls back to. */
export type RepositoryPromptEntry = PromptEntry & {
  source: "repository" | "global" | "default";
  inherited_text: string;
};
export type Provenance = {
  /** Where the custom prompts the version used came from; absent when all
   *  were built in. */
  prompt_source?: "" | "global" | "repository";
  tokens?: number;
  version: number;
  model: string;
  accounting?: Accounting;
  recorded_cost_usd: number | null;
  cost_reason?: string;
  /** A group or unit version's pull requests, each at the head it read. */
  members?: { number: number; head_sha: string; review_version: number }[];
  /** A unit version's commits without a pull request. */
  commits?: string[];
  /** The pull requests a unit version read as approved; null or absent
   *  when the version did not record them. */
  approved?: number[] | null;
};
/** Evidence made available during a feature build, not proof every title was read. */
export type BuildCoverage = {
  protocol: string;
  since: string;
  catalogued: number;
  inspected: number;
  selected: number;
  completed: number;
  remaining: number;
  truncated: boolean;
  exploration_closed?: boolean;
  reason?: string;
  retry_at?: string;
  source?: { revision: string; omissions: number; limitations: string[] };
};
export type Job = {
  build_coverage?: BuildCoverage;
  build_workflow?: string;
  feature_build_mode?: "fresh";
  id: string;
  clone: string;
  repository: string;
  pr: number;
  state: string;
  phase: string;
  calls: number;
  tokens: number;
  repairs: number;
  actual_cost_usd: number | null;
  accounting?: Accounting;
  cost_reason?: string;
  reason?: string;
  /** A failure in words, from the generator; absent for other failures. */
  detail?: string;
  /** Queued by the daemon's scheduler, not confirmed by a person. */
  automatic?: boolean;
  trigger?: string;
  /** A review group job names its group; its `pr` is 0. */
  group?: string;
  group_name?: string;
  /** The group job's group is a review unit. */
  unit?: boolean;
  members?: string;
  /** When the job last changed. */
  updated_at?: string;
  /** "fix" for a fix of the pull request, "feature_build" for a
   * repository's first feature build (its `pr` is 0); absent for a review. */
  kind?: "fix" | "feature_build" | "chat" | "details";
  /** While a review of one pull request is written in stages, how many drafts
   *  the daemon holds so far; above 0 `api/jobs/{id}/draft` answers. */
  draft?: number;
  /** The sections the review was published without details for, and whether
   *  without its context. */
  failed_sections?: string[];
  context_failed?: boolean;
  /** A details job's saved version, the one it writes the details of. */
  version?: number;
  fix?: FixInputs;
  /** The conversation turn a chat job answers. */
  chat?: { conversation: string; turn: number; version: number };
  /** The agent's transcript (a fix's, question's or review's) can be read
   *  from `api/jobs/{id}/transcript`. */
  has_transcript?: boolean;
  created_at?: string;
  /** When the job first left the queue to run; absent before it ran and on
   *  jobs saved before it was recorded. */
  started_at?: string;
  head_sha?: string;
  backend?: string;
  model?: string;
  /** The commit a fix pushed, and where GitHub shows it. */
  commit?: string;
  commit_url?: string;
  /** The fix agent's own account of what it changed, secrets masked. */
  summary?: string;
  /** The review threads a fix addressed, and what became of each once its
   *  push succeeded. */
  fix_threads?: FixThread[];
  thread_outcomes?: ThreadOutcome[];
};
/** The model a job ran: the one chosen, else, for the agent's default, the
 *  one its calls reported; empty while neither is known. */
export function jobModel(job: Job): string {
  if (job.model) return job.model;
  const reported = (job.accounting?.attempts ?? []).map((a) => a.model).filter(Boolean);
  return reported.at(-1) ?? "";
}

/** What a fix was started for. `threads`, when set, identifies the review
 *  threads it addresses. */
export type FixInputs = {
  conflicts?: boolean;
  checks?: boolean;
  threads?: string;
  /** The conversation with the review's agent the fix makes the change of,
   *  and the last turn it uses. */
  chat?: string;
  chat_turn?: number;
  head_ref?: string;
  base_ref?: string;
};
/** A review thread a fix addresses. Author and excerpt (the first line of its
 *  first comment) are the reviewer's. */
export type FixThread = {
  ref: string;
  path: string;
  line?: number;
  outdated?: boolean;
  author?: string;
  excerpt?: string;
};
/** What became of a review thread after a fix pushed: baum replied and
 *  resolved it, replied only, left it (the agent did not address it), found it
 *  already resolved, or could not reply. `summary` is the agent's, cleaned. */
export type ThreadOutcome = {
  ref: string;
  outcome: "resolved" | "replied" | "skipped" | "already_resolved" | "failed";
  summary?: string;
};
/** One repository's automatic generation, from `api/automatic`. */
export type AutomaticStatus = {
  repository: string;
  enabled: boolean;
  notice?: string;
  pending: number;
};
export type Automatic = {
  enabled: boolean;
  /** Which pull requests get automatic reviews; absent from older daemons. */
  pull_requests?: "all" | "both" | "authored" | "requested" | "inboxes";
  /** What a push to a reviewed pull request does; absent from older daemons,
   *  which review every push. */
  updates?: "always" | "on_open" | "on_change";
  /** The largest pull request (additions plus deletions) reviewed
   *  automatically; 0 is no limit. Absent from older daemons. */
  max_lines?: number;
  repositories: AutomaticStatus[];
};
const jobReasons: Record<string, string> = {
  input:
    "baum couldn't gather what the review needs: the pull request, its commits in your clone, or GitHub.",
  backend: "The agent couldn't run, or its provider was unavailable.",
  signed_out:
    "The agent isn't signed in, or its sign-in expired. Sign in to Claude Code with /login or to Codex with codex login in a terminal, then try again.",
  budget: "The run reached its time or size limit before it finished.",
  validation: "The agent's review didn't pass baum's checks, even after repairs.",
  interrupted: "The run stopped before it finished.",
  internal: "Something went wrong inside baum.",
  signing: "Git couldn't sign a commit, so the agent didn't run.",
  superseded: "A newer commit replaced it.",
  version_changed: "A newer review replaced this version, so its details weren't written.",
  nothing_to_retry: "Every section of this review already has its details.",
  prompts_changed:
    "The review prompts changed since this review was written. Regenerate the review.",
  // A job an older baum stopped for its daily spending cap, which is gone.
  daily_cap: "It stopped before it started.",
  draft: "The pull request became a draft.",
  members_changed:
    "The pull requests in the group kept changing while its review waited. Generate it again.",
  group_removed: "The review group was deleted, or its stack dissolved, before its review ran.",
  members_moved:
    "A pull request in the unit got new commits before its review ran. The unit is reviewed again once that pull request's review is done.",
  members_need_reviews:
    "A pull request's own review failed or was cancelled, and the group review builds on it. Generate it again to retry.",
  fork: "The pull request's branch is in a fork, which baum never pushes to.",
  no_push_access: "Your GitHub account can't push to this repository.",
  nothing_to_fix:
    "GitHub reports no merge conflict, failing check or unresolved review comment to fix on this pull request now.",
  chat_unavailable:
    "The conversation has no answer to fix from, or does not belong to this pull request.",
  chat_changed:
    "The conversation changed after you confirmed the fix, so it stopped. Start it again from the answer.",
  chat_outdated:
    "This conversation is about an older review of the pull request. Ask again on the current review to fix from its answer.",
  threads_changed:
    "The review comments changed after you started the fix, so it stopped. Check them and start it again.",
  unsupported_backend:
    "Fixes run with Claude Code or Codex only. Choose one of them as the agent for fixes in Settings.",
  head_changed: "New commits arrived on the branch, so the fix stopped. Try again on the new head.",
  no_remote: "The local clone has no remote for this repository to push to.",
  git: "A git command in the temporary checkout failed.",
  no_significant_change:
    "The new commits don't change what the review says, so baum kept the existing review.",
  no_changes: "The agent changed nothing, so there was nothing to push.",
  conflicts_remain: "The agent left conflict markers in a file, so nothing was pushed.",
  history_rewritten:
    "The result didn't build on the pull request's commits, so baum refused to push it.",
  workflow_changed:
    "The agent changed a GitHub workflow or action, which needs workflow access that baum's GitHub connection does not have, so nothing was pushed. Choose Reconnect with workflow access in Settings, then run the fix again.",
  workflow_scope:
    "GitHub refused the push because the git credential it used can't change workflows. Give that credential the workflow scope (for the GitHub CLI: gh auth refresh -s workflow), then run the fix again.",
  credential_added:
    "The agent's change adds what looks like a credential, which baum never pushes. Nothing was pushed.",
  nested_repository:
    "The agent's change adds a nested repository or changes a submodule, which a fix never pushes. Nothing was pushed.",
  push_rejected:
    "GitHub refused the push, usually because the branch moved on. Nothing was force-pushed.",
  push_failed: "The push failed. Check that git can push to this repository from your clone.",
};
/** A fix that ended without changing anything: the agent found nothing it
 *  should change, or nothing it could. It is an outcome to read, not an
 *  error, so it is shown in neutral words with what the agent said. The
 *  daemon completes it without a commit; one saved by an older daemon
 *  failed. */
export function changedNothing(job: Job): boolean {
  return (
    job.kind === "fix" &&
    job.reason === "no_changes" &&
    (job.state === "completed" || job.state === "failed")
  );
}
/** A review that ended by keeping the saved review: the agent read what
 *  changed since it and found nothing that would make a difference. It is an
 *  outcome to read, not an error and not a new review; the agent's one line
 *  is in `summary`. */
export function keptReview(job: Job): boolean {
  return !job.kind && job.reason === "no_significant_change" && job.state === "completed";
}
/** The first paragraph of what a fix's agent said, which says why when it
 *  changed nothing; empty without a summary. */
export function summaryLead(summary: string | undefined): string {
  return (summary ?? "")
    .trim()
    .split(/\n\s*\n/, 1)[0]!
    .trim();
}
/** A job's reason in words: a feature build's in its own, a review unit's
 *  (`unit`) naming the unit, others' as reviews and fixes say them. */
export function jobReasonText(reason: string, kind?: Job["kind"], unit?: boolean): string {
  if (kind === "details" && Object.hasOwn(detailsReasons, reason)) return detailsReasons[reason]!;
  if (kind === "feature_build" && Object.hasOwn(buildReasons, reason)) return buildReasons[reason]!;
  if (unit && Object.hasOwn(unitReasons, reason)) return unitReasons[reason]!;
  return jobReasons[reason] ?? reason.replaceAll("_", " ");
}
/** Why a review unit's review failed, where a group's words would say group. */
const unitReasons: Record<string, string> = {
  members_changed:
    "The pull requests in the unit kept changing while its review waited. Generate it again.",
  group_removed: "The review unit was removed before its review ran.",
  members_need_reviews:
    "A pull request's own review failed or was cancelled, and the unit review builds on it. Generate it again to retry.",
};
/** Why a retry of a review's details stopped or cannot run. */
const detailsReasons: Record<string, string> = {
  superseded:
    "A newer review of this pull request replaced this retry, so its details weren't written.",
  head_changed:
    "This pull request has new commits since this review, so its details weren't written.",
  base_changed:
    "This pull request's base branch moved since this review, so its details weren't written.",
};
/** Why a feature build stopped or cannot run. None asks to confirm it again:
 *  where a build can be resumed, the page offers that itself. */
const buildReasons: Record<string, string> = {
  no_progress:
    "The build needs attention because recent steps made no progress. Saved progress is ready to resume.",
  selected_work_incomplete: "Some selected work is unfinished. Saved progress is ready to resume.",
  concurrent_build: "Another build changed the saved progress. Resume to use its latest results.",
  build_running: "A feature build is already queued or running for this repository.",
  rate_limited: "GitHub asked baum to wait before reading more pull requests.",
  workflow_mismatch:
    "This saved build uses a different discovery method. Resume it or start a new build.",
  version_retired: "A newer build replaced this saved build.",
  disabled: "Decisions are turned off for this repository, so it cannot be built.",
  preferences_unreadable: "baum could not read its preferences, so it did not make a call.",
  backend_unavailable: "The model backend is not available on this computer.",
  backend_unsupported: "The configured backend cannot make the feature log's calls.",
  git_auth_ssh:
    "baum couldn't sign in over SSH to fetch pull requests. Background fetches can't ask for a key passphrase, so add your key to your SSH agent (ssh-add) and try again.",
  git_auth_https:
    "baum couldn't sign in over HTTPS to fetch pull requests. Background fetches can't ask for a password, so connect GitHub in Settings or save the credential in a Git credential helper, and try again.",
  failed: "It failed before it finished.",
  cancelled: "It was cancelled before it finished.",
  interrupted: "baum stopped before the build finished.",
};
/** How the jobs list and PR page say a job started without confirmation. */
export function automaticLabel(job: Job): string | null {
  // A stack's group review, generated with its members' automatic reviews,
  // reads like one generated by hand.
  if (!job.automatic || job.group) return null;
  const why =
    job.trigger === "review_requested"
      ? "your review was requested"
      : job.trigger === "new_head"
        ? "new commits were pushed"
        : job.trigger === "ready_for_review"
          ? "the pull request was marked ready for review"
          : "";
  if (job.trigger === "setup") return "Started automatically when baum was set up";
  if (job.trigger === "retry")
    return "Started automatically again: the daemon stopped during the previous automatic run";
  return why ? `Started automatically because ${why}` : "Started automatically";
}
/** Plain-language text for a repository's automatic generation notice. */
export function automaticNotice(status: AutomaticStatus): string | null {
  switch (status.notice) {
    case undefined:
    case "":
    // An older daemon refused or paused these for the price; nothing does
    // now, so a notice it left behind says nothing.
    case "cursor_agent_acknowledgement_required":
    case "unknown_model_price":
    case "daily_cap":
      return null;
    case "isolation_confirmation_required":
      return "A pull request was not generated automatically: it comes from a fork or an author without known write access, which always needs your confirmation.";
    case "too_large":
      return "A pull request was over the automatic size limit; start its review yourself.";
    case "unavailable":
      return "A pull request was not generated automatically: GitHub or the local clone was unavailable after several attempts.";
    default:
      return `A pull request was not generated automatically (${status.notice}).`;
  }
}
export type DiagnosticStatus = "ok" | "warning" | "problem" | "info";
export type DiagnosticCheck = {
  id: string;
  label: string;
  status: DiagnosticStatus;
  detail: string;
  path?: string;
  version?: string;
  source?: string;
  fix?: string;
};
/** The same report as `baum internal doctor --json`. */
export type DiagnosticReport = {
  status: "ok" | "warning" | "problem";
  checks: DiagnosticCheck[];
};
export type Diagnostics = {
  local: boolean;
  generation_runner: boolean;
  discovery: boolean;
  index: boolean;
  /** This user's home directory, which the app shows as ~ in the report. */
  home?: string;
  report: DiagnosticReport | null;
  /** A new GitHub issue with the version, OS and a redacted summary filled in. */
  report_issue_url?: string;
  /** What Report a problem may attach, each part already redacted. */
  report_issue?: IssueParts;
};
/** The parts of a new GitHub issue the daemon redacted (`doctor.IssueParts`):
 *  the version and OS fields and the diagnostics field at either level. */
export type IssueParts = {
  version: string;
  os: string;
  /** Per tool that reported one, its version. */
  versions: string;
  /** The whole redacted Diagnostics summary. */
  diagnostics: string;
  /** The longest link GitHub is sure to answer with the form. */
  max_url: number;
  /** Ends a diagnostics field that lost lines to fit `max_url`. */
  truncation_note: string;
};
/** Why a session waits on its user: it asks to run a tool, it asked a
 *  question, its turn ended, or it went quiet (silent for 10 minutes with no
 *  tool call still running: an interrupted turn or an agent that died). */
export type WaitingReason = "permission" | "input" | "turn_finished" | "quiet";
/** An agent session in progress, from `api/live-sessions`: identifiers and
 * times, and the one masked line a waiting agent showed; never a path or any
 * transcript content. */
export type LiveSession = {
  agent: string;
  session_id: string;
  state: "running" | "idle" | "ended";
  started_at: string;
  last_activity_at: string;
  /** When the user last prompted it, absent before a prompt the daemon saw. */
  last_prompt_at?: string;
  /** When an ended session ended; absent otherwise. */
  ended_at?: string;
  /** The normalised kind of the latest hook event. */
  last_event: "start" | "prompt" | "tool" | "wait" | "stop" | "end";
  /** Why it waits on its user; absent while it works, once it ended, and
   *  from a daemon older than this field. */
  waiting_reason?: WaitingReason;
  /** When that wait began. */
  waiting_since?: string;
  /** The line the agent showed, such as "Claude needs your permission to
   *  use Bash", masked by the daemon. */
  waiting_message?: string;
  /** Whether the app may end it (`endSession`): it waits on its user or went
   *  quiet, and the daemon can stop its agent now (not while a Claude Code
   *  session still runs a background command). */
  endable?: boolean;
  /** Why a waiting session is not `endable`, where the app can say so:
   *  `running_command` while a Claude Code session still runs a background
   *  command. */
  end_blocked?: "running_command";
  /** Whether the app may send it a message (`messageSession`): it waits at
   *  its prompt, and the daemon can reach its agent. */
  messageable?: boolean;
  repository: string;
  branch?: string;
  /** Absent while the branch has no unique matching pull request. */
  pr?: number;
  pr_state?: "OPEN" | "MERGED" | "CLOSED";
  link_status?:
    | "resolved"
    | "unmatched"
    | "ambiguous"
    | "stale"
    | "unavailable"
    | "unknown_history"
    /** A session panel's session whose directory is in no clone: it has no
     *  repository. */
    | "panel";
  /** How `pr` was found: from the session's directory (`branch`, `upstream`,
   *  `head`), or from its agent's latest commit or push elsewhere. */
  link_method?: "branch" | "upstream" | "head" | "commit" | "push";
  head_sha?: string;
  upstream?: string;
  observed_at?: string;
  /** The session's name as its agent shows it (Claude Code's title, Codex's
   *  thread name, Cursor's conversation name), else its first prompt; one
   *  line, masked by the daemon. Absent when the agent's files cannot be
   *  read, and from a daemon older than this field. */
  title?: string;
  /** The opening of the session's latest compaction summary (the request
   *  it records), one line, masked; absent until the agent compacted it. */
  summary?: string;
  /** What the agent is doing, read from its transcript; absent when nothing
   *  was found, and from a daemon older than this field. */
  activity?: Activity;
  /** How precisely the daemon can bring the session forward: its own tab,
   *  tmux pane or Claude desktop conversation, or only the window it runs
   *  in. Absent when it cannot, as once the session ended. */
  focus?: "session" | "window";
  /** `panel` for a session the app's session panel runs, which has no end,
   *  message or focus actions (the panel runs and stops it); absent for
   *  every other session. */
  origin?: "panel";
  /** The panel conversation a panel session belongs to. */
  conversation?: string;
};
/** One tool call of a session: the tool as displayed ("Read", "Edit",
 *  "Bash", "server: tool") and what it works on, one masked line. */
export type ActivityStep = { tool: string; target?: string; at?: string };
export type Activity = {
  /** The latest tool calls, oldest first. */
  steps: ActivityStep[];
  files_touched?: number;
  /** The agent's latest text message, masked, its line breaks kept. */
  last_message?: string;
  /** The latest message the user typed, one line, masked. */
  last_prompt?: string;
};
/** Brings a running session forward on this computer. The answer's message
 *  says what could not be done (a tab it could not select); a failure throws
 *  with why. */
export function focusSession(
  session: Pick<LiveSession, "agent" | "session_id">,
): Promise<{ focused: "session" | "window"; message?: string }> {
  return request(
    `api/live-sessions/${encodeURIComponent(session.agent)}/${encodeURIComponent(session.session_id)}/focus`,
    {},
  );
}
/** A path with the home folder written as `~`. */
export const homePath = (path: string) => path.replace(/^\/(?:Users|home)\/[^/]+(?=\/|$)/, "~");

const agentNames: Record<string, string> = {
  "claude-code": "Claude Code",
  // Analytics names agents by their session store's vendor slug.
  claude_code: "Claude Code",
  codex: "Codex",
  cursor: "Cursor",
  opencode: "OpenCode",
  antigravity: "Antigravity",
};
export function agentName(agent: string): string {
  return agentNames[agent] ?? agent;
}
/** The sessions an older daemon, or one without the capability, does not
 * serve are none. */
export function parseLive(body: unknown): LiveSession[] {
  const list = (body as { sessions?: unknown } | null)?.sessions;
  return Array.isArray(list)
    ? list
        .filter(
          (s): s is LiveSession =>
            !!s && typeof s.session_id === "string" && typeof s.repository === "string",
        )
        .map((s) => {
          const { activity, ...rest } = s;
          const clean = parseActivity(activity);
          return clean ? { ...rest, activity: clean } : rest;
        })
    : [];
}
function parseActivity(value: unknown): Activity | undefined {
  if (!value || typeof value !== "object") return undefined;
  const a = value as Partial<Activity>;
  const steps = Array.isArray(a.steps)
    ? a.steps.filter((s): s is ActivityStep => !!s && typeof s.tool === "string")
    : [];
  const files = typeof a.files_touched === "number" && a.files_touched > 0 ? a.files_touched : 0;
  const message = typeof a.last_message === "string" && a.last_message ? a.last_message : "";
  const prompt = typeof a.last_prompt === "string" && a.last_prompt ? a.last_prompt : "";
  if (steps.length === 0 && !files && !message && !prompt) return undefined;
  return {
    steps,
    ...(files ? { files_touched: files } : {}),
    ...(message ? { last_message: message } : {}),
    ...(prompt ? { last_prompt: prompt } : {}),
  };
}

/** One row of what a request would do. */
export type RequestInput = { label: string; value: string; code?: boolean };
export type RequestSuggestion = { id: string; label: string };
export type RequestQuestion = {
  question: string;
  header?: string;
  multi_select?: boolean;
  options: { label: string; description?: string }[];
};
/** A permission or a question an agent waits on, answerable from the app. */
export type AgentRequest = {
  id: string;
  agent: string;
  session_id: string;
  kind: "permission" | "question";
  tool: string;
  created_at: string;
  input: RequestInput[];
  suggestions: RequestSuggestion[];
  questions: RequestQuestion[];
};
/** A message waiting for the session's turn to end. */
export type AgentMessage = { agent: string; session_id: string; text: string; queued_at: string };
export type AgentSettings = { codex_approvals: boolean };
/** `api/agent-requests`; `settings` is null from a daemon without the route. */
export type AgentRequests = {
  requests: AgentRequest[];
  messages: AgentMessage[];
  settings: AgentSettings | null;
};
export const noAgentRequests: AgentRequests = { requests: [], messages: [], settings: null };

const isText = (v: unknown): v is string => typeof v === "string";
export function parseAgentRequests(body: unknown): AgentRequests {
  const b = body as {
    requests?: unknown;
    messages?: unknown;
    settings?: { codex_approvals?: unknown } | null;
  } | null;
  const requests = (Array.isArray(b?.requests) ? b.requests : [])
    .filter(
      (r: Partial<AgentRequest> | null): r is AgentRequest =>
        !!r &&
        isText(r.id) &&
        isText(r.agent) &&
        isText(r.session_id) &&
        isText(r.created_at) &&
        (r.kind === "permission" || r.kind === "question"),
    )
    .map((r) => ({
      ...r,
      tool: isText(r.tool) ? r.tool : "",
      input: Array.isArray(r.input) ? r.input.filter((i) => !!i && isText(i.label)) : [],
      suggestions: Array.isArray(r.suggestions)
        ? r.suggestions.filter((x) => !!x && isText(x.id) && isText(x.label))
        : [],
      questions: Array.isArray(r.questions)
        ? r.questions
            .filter((q) => !!q && isText(q.question))
            .map((q) => ({ ...q, options: Array.isArray(q.options) ? q.options : [] }))
        : [],
    }));
  const messages = (Array.isArray(b?.messages) ? b.messages : []).filter(
    (m: Partial<AgentMessage> | null): m is AgentMessage =>
      !!m && isText(m.agent) && isText(m.session_id) && isText(m.text),
  );
  const settings =
    b?.settings && typeof b.settings.codex_approvals === "boolean"
      ? { codex_approvals: b.settings.codex_approvals }
      : null;
  return { requests, messages, settings };
}
/** The body of an answer: allow or deny a permission (with the suggestion
 *  that makes it permanent), or the labels chosen for a question's options. */
export type AnswerBody = {
  behavior: "allow" | "deny";
  suggestion?: string;
  answers?: Record<string, string>;
};
export function answerRequest(id: string, body: AnswerBody) {
  return request<{ ok: boolean }>(`api/agent-requests/${encodeURIComponent(id)}/answer`, body);
}
/** Queues a message for the session's next stop. */
export function sendMessage(agent: string, sessionId: string, text: string) {
  return request<{ ok: boolean }>("api/agent-messages", {
    agent,
    session_id: sessionId,
    text,
  });
}
export function cancelMessage(agent: string, sessionId: string) {
  return request<{ ok: boolean }>(
    `api/agent-messages/${encodeURIComponent(agent)}/${encodeURIComponent(sessionId)}`,
    undefined,
    "DELETE",
  );
}
/** Sends a message to a session waiting at its prompt, as a new turn in its
 *  own terminal. */
export function messageSession(agent: string, sessionId: string, text: string) {
  return request<{ sent: boolean }>(
    `api/live-sessions/${encodeURIComponent(agent)}/${encodeURIComponent(sessionId)}/message`,
    { text },
  );
}
/** Stops a waiting or quiet session's agent, as if its user quit it. */
export function endSession(agent: string, sessionId: string) {
  return request<{ ending: boolean }>(
    `api/live-sessions/${encodeURIComponent(agent)}/${encodeURIComponent(sessionId)}/end`,
    {},
  );
}
export function saveAgentSettings(settings: AgentSettings) {
  return request<AgentSettings>("api/agent-requests/settings", settings, "PUT");
}
/** Sessions that are not over and belong to the pull request, matched by
 * repository across clones as jobs are. */
export function liveFor(sessions: LiveSession[], pr: Pick<PR, "repository" | "number">) {
  return listedFor(sessions, pr).filter((s) => s.state !== "ended");
}
/** Every session the daemon lists on the pull request, ended ones too. */
export function listedFor(sessions: LiveSession[], pr: Pick<PR, "repository" | "number">) {
  return sessions.filter(
    (s) => s.pr === pr.number && s.repository.toLowerCase() === pr.repository.toLowerCase(),
  );
}
/** A decision captured from an agent session, from `api/decisions`. */
export type CapturedDecision = {
  decision_id: string;
  title?: string;
  summary: string;
  category: string;
  who: string;
  rationale?: string;
  rejected_alternative?: string;
  superseded: boolean;
  files: string[];
  decided_at: string;
  /** On a pull request: dated after its saved review was generated. */
  provisional?: boolean;
};
/** What decision capture holds of one session. */
export type SessionDecisions = {
  /** Filtering state for a PR; absent on a full session read. */
  relevance?: {
    pending: number;
    unrelated: number;
    uncertain: number;
    unavailable: number;
    failed: number;
  };
  agent: string;
  session_id: string;
  /** Why capture does not run for the session now: "paused", "off",
   *  "repository_off" or "not_picked"; absent when it does. Only the
   *  per-session answer carries it. */
  capture_off?: string;
  /** Empty for a session never captured. */
  coverage: "extracted" | "skipped" | "";
  skip_reason?: string;
  updated_at: string | null;
  /** A model call for the session is in flight. */
  capturing: boolean;
  decisions: CapturedDecision[];
};
/** The sessions of a pull request with their decisions. */
export type PullRequestDecisions = {
  sessions: (SessionDecisions & { title?: string; live: boolean })[];
  review_generated_at: string | null;
};
/** The global data extraction settings (decision capture and the feature
 *  log), from `api/settings/decisions`. An empty `backend` follows the
 *  reviews' harness; an empty `model` is the harness's default. */
export type DecisionSettings = {
  enabled: boolean;
  /** Whether the goal of each agent session is extracted, for session
   *  units; absent (an older daemon) is on. */
  scope?: boolean;
  backend: string;
  model: string;
  /** The reasoning effort; empty or absent is the agent's own. */
  effort?: string;
  /** Extraction's own Claude Code configuration directory, empty while it
   *  follows the reviews' or uses the environment's. */
  claude_config_dir?: string;
  /** Extraction's own Codex home, likewise. */
  codex_home?: string;
  /** What the daemon makes of them: the harness extraction resolves to, its
   *  model, and whether `model` is ignored. */
  effective_backend?: string;
  /** The harness's checks did not answer in time, so it is unknown. */
  backend_undetermined?: boolean;
  effective_model?: string;
  model_ignored?: boolean;
};
const skipReasons: Record<string, string> = {
  too_large: "The session is too large to capture.",
  unreadable: "The session's transcript could not be read.",
  session_mismatch: "The transcript belongs to another session.",
  generation_run: "baum's own runs are not captured.",
  over_token_cap: "The session is too long for one capture.",
  extraction_failed: "Capture failed three times; it tries again when the session changes.",
  backend_unsupported:
    "Decisions are captured with Claude Code or Codex only. Choose one of them for reviews or data extraction.",
  backend_unavailable: "No harness that can capture decisions is available on this computer.",
};
/** Why a session's decisions were not captured, in words. */
export function skipReasonText(reason: string | undefined): string {
  return (reason && skipReasons[reason]) ?? "Not captured.";
}
export type Snapshot = { entries: Entry[]; problems: { clone_id: string; reason: string }[] };
/** The server serves the app only under its session namespace,
 * `/s/<namespace>/`: the first two segments of the page's path. The session
 * cookie is scoped to that path and nothing outside it accepts the cookie, so
 * every API, event stream and in-app URL is built from this base. The tour's
 * sample project is served under `sample/` within it, which the base keeps. */
export function appBase(pathname = location.pathname): string {
  return /^\/s\/[^/]+\/(sample\/)?/.exec(pathname)?.[0] ?? "/";
}
/** Whether the app is showing the tour's sample project. */
export const inSample = (pathname = location.pathname) => appBase(pathname).endsWith("/sample/");
/** The base of the person's own data, outside the sample project. */
export const ownBase = () => appBase().replace(/sample\/$/, "");
/** A URL under the namespace; `path` is relative to it, as `api/repos` or
 * `?page=jobs`. The app routes with query strings on the base itself. */
export function appURL(path = ""): string {
  return appBase() + path;
}
/** What the app keeps in each of its history entries: how many of its own
 *  entries lie behind it (`depth`), the place it shows (`place`), and the
 *  depth of the entry it was opened from (`back`), the last one that showed
 *  another place. Moves within a place (such as the Ask panel)
 *  keep their `back`, so going back leaves the place in one step. */
type AppHistory = { depth: number; place: string; back?: number };

/** The place an address shows: the pull request, group, job transcript or
 *  session open in it, else its page and inbox. */
function placeOf(search: URLSearchParams): string {
  const detail = ["pr", "clone", "repository", "group", "job", "session"]
    .map((key) => (search.get(key) ? `${key}=${search.get(key)}` : ""))
    .filter(Boolean);
  if (search.get("pr") || search.get("group") || search.get("job") || search.get("session"))
    return detail.join("&");
  return `page=${search.get("page") ?? "inbox"}&inbox=${search.get("inbox") ?? ""}`;
}

function currentHistory(): AppHistory {
  const state = history.state as Partial<AppHistory> | null;
  return typeof state?.depth === "number" && typeof state.place === "string"
    ? (state as AppHistory)
    : { depth: 0, place: placeOf(new URLSearchParams(location.search)) };
}

/** Adds a history entry for one of the app's addresses, or with `replace`
 *  takes the current one's place, remembering where it was opened from. */
export function writeHistory(href: string, replace = false) {
  const current = currentHistory();
  const place = placeOf(new URL(href, location.href).searchParams);
  if (replace) {
    history.replaceState({ ...current, place } satisfies AppHistory, "", href);
    return;
  }
  const back = place === current.place ? current.back : current.depth;
  history.pushState({ depth: current.depth + 1, place, back } satisfies AppHistory, "", href);
}

/** Goes back to the entry the current place was opened from, past any moves
 *  within the place; false when this window opened on it, with nowhere to
 *  go back to. */
export function backToOpener(): boolean {
  const { depth, back } = currentHistory();
  if (back == null || back >= depth) return false;
  history.go(back - depth);
  return true;
}

/** Opens one of the app's own addresses in place, as a link in it does. */
export function navigate(href: string) {
  writeHistory(href);
  dispatchEvent(new PopStateEvent("popstate"));
}
/** Opens one of the app's own addresses in the current entry's place, so
 *  Back skips the address it replaces. */
export function redirect(href: string) {
  writeHistory(href, true);
  dispatchEvent(new PopStateEvent("popstate"));
}
/** Opens a page outside the app, as a link to it would. */
export { openExternal } from "./outside-links";
/** A job's own page: everything kept about it and its transcript. */
export function jobHref(job: Job) {
  return appURL(`?page=jobs&job=${encodeURIComponent(job.id)}`);
}
/** Where a pull request or group page goes back to: Pull requests, with its
 *  view, when the page was opened from there, else the Inbox. `prefix` starts
 *  the query of a link that should go back to the same place. */
export function backTo(search: URLSearchParams): { href: string; label: string; prefix: string } {
  if (search.get("page") !== "pulls") {
    // Back to the inbox it was opened from; the root opens the first one.
    const inbox = search.get("inbox");
    return inbox
      ? {
          href: appURL(`?inbox=${encodeURIComponent(inbox)}`),
          label: "Inbox",
          prefix: `inbox=${encodeURIComponent(inbox)}&`,
        }
      : { href: appURL(), label: "Inbox", prefix: "" };
  }
  const back = new URLSearchParams({ page: "pulls" });
  const filter = search.get("filter");
  if (filter) back.set("filter", filter);
  return { href: appURL(`?${back}`), label: "Pull requests", prefix: "page=pulls&" };
}
/** The daemon answers `api/index`, `api/prs` and `api/document` with an ETag
 *  and 304 for an unchanged snapshot.
 *  The app revalidates them itself (see `request`); no answer goes through the
 *  webview's HTTP cache, which leaks memory in WebKitGTK 2.50. */
function revalidated(path: string): boolean {
  const [pathname] = path.split("?");
  return pathname === "api/index" || pathname === "api/prs" || pathname === "api/document";
}

/** The last answers of revalidated paths, query included, with their ETags.
 *  A document is keyed by its clone, pull request and version, so the set of
 *  paths is not fixed: this is a small LRU. A hit is re-inserted as the newest
 *  and the oldest entry goes once there are more than `KEPT_LIMIT`. */
export const KEPT_LIMIT = 16;
const kept = new Map<string, { etag: string; value: unknown }>();

function keptGet(path: string) {
  const entry = kept.get(path);
  if (entry) {
    kept.delete(path);
    kept.set(path, entry);
  }
  return entry;
}

function keptSet(path: string, entry: { etag: string; value: unknown }) {
  kept.delete(path);
  kept.set(path, entry);
  while (kept.size > KEPT_LIMIT) kept.delete(kept.keys().next().value!);
}

/** Forgets every kept answer. For tests. */
export function resetRevalidation(): void {
  kept.clear();
}

/** Says which pull requests need their own review before a review that
 *  builds on them can be written. */
export function membersNeedReviews(numbers: number[]): string {
  const named = numbers.map((n) => `#${n}`);
  const list =
    named.length > 1 ? `${named.slice(0, -1).join(", ")} and ${named.at(-1)}` : (named[0] ?? "");
  return `${list} ${named.length > 1 ? "need their" : "needs its"} own review first: this review builds on ${named.length > 1 ? "them" : "it"}. Generate ${named.length > 1 ? "them" : "it"}, then retry.`;
}

async function failure(response: Response): Promise<LocalRequestError> {
  const text = await response.text();
  let body: {
    code?: string;
    message?: string;
    error?: string;
    needs_clone?: boolean;
    blocked_reason?: string;
    isolation_required?: boolean;
    members_need_reviews?: number[];
  } = {};
  try {
    body = JSON.parse(text);
  } catch {
    /* The daemon also returns plain text. */
  }
  // A run the daemon will not start (a fix of a fork, with nothing to
  // fix…) names its reason, which is said in words.
  return new LocalRequestError(
    body.needs_clone
      ? "Needs a local clone"
      : body.blocked_reason
        ? jobReasonText(body.blocked_reason)
        : Array.isArray(body.members_need_reviews)
          ? membersNeedReviews(body.members_need_reviews)
          : (body.message ??
            body.error ??
            `Local request failed (${response.status}): ${text.slice(0, 240)}`),
    body.needs_clone
      ? "needs_clone"
      : body.isolation_required
        ? "isolation_required"
        : (body.blocked_reason ??
          body.code ??
          (Array.isArray(body.members_need_reviews) ? "members_need_reviews" : undefined)),
    response.status,
    body,
  );
}

let inFlight = 0;
export function pendingRequests() {
  return inFlight;
}

/** Requests `path`, relative to the namespace, as `api/repos`. `cache` applies
 *  to every request but a GET of `api/index`, `api/prs` or `api/document`: those are always
 *  `no-store`, and the app sends `If-None-Match` with the ETag of the answer it
 *  kept. A 304 returns that same value object, so callers can tell it did not
 *  change. */
export async function request<T>(
  path: string,
  body?: unknown,
  method = body === undefined ? "GET" : "POST",
  signal?: AbortSignal,
  cache: RequestCache = "no-store",
): Promise<T> {
  inFlight++;
  try {
    const conditional = method === "GET" && revalidated(path);
    const send = (etag?: string) => {
      const headers: Record<string, string> = {};
      if (etag) headers["If-None-Match"] = etag;
      if (body !== undefined) headers["Content-Type"] = "application/json";
      return fetch(appURL(path), {
        method,
        signal,
        cache: conditional ? "no-store" : cache,
        ...(Object.keys(headers).length > 0 ? { headers } : {}),
        ...(body === undefined ? {} : { body: JSON.stringify(body) }),
      });
    };
    const entry = conditional ? keptGet(path) : undefined;
    let response = await send(entry?.etag);
    if (response.status === 304) {
      if (entry) return entry.value as T;
      // Nothing kept to answer with: ask again without the condition.
      response = await send();
    }
    if (!response.ok) throw await failure(response);
    if (response.status === 204) return undefined as T;
    const value = await response.json();
    if (conditional) {
      const etag = response.headers.get("ETag");
      if (etag) keptSet(path, { etag, value });
      else kept.delete(path);
    }
    return value;
  } finally {
    inFlight--;
  }
}
/** The jobs a page of `api/jobs?limit=` holds, newest first, and the id to
 *  pass as `before` for the next older page; absent when there is none. */
export type JobPage = { jobs: Job[]; next?: string };
export async function readJobPage(
  before: string | undefined,
  limit: number,
  signal?: AbortSignal,
): Promise<JobPage> {
  const query = new URLSearchParams({ limit: String(limit) });
  if (before) query.set("before", before);
  const answer = await request<{ jobs?: Job[]; next?: string | null }>(
    `api/jobs?${query}`,
    undefined,
    "GET",
    signal,
  );
  return { jobs: answer.jobs ?? [], ...(answer.next ? { next: answer.next } : {}) };
}
/** Every loaded job of one pull request, oldest first (`api/jobs` without
 *  the group's jobs, which belong to the group). */
export async function readPullRequestJobs(
  repository: string,
  pr: number,
  signal?: AbortSignal,
): Promise<Job[]> {
  const query = new URLSearchParams({ repository, pr: String(pr) });
  const answer = await request<{ jobs?: Job[] }>(`api/jobs?${query}`, undefined, "GET", signal);
  return answer.jobs ?? [];
}
/** One loaded job wherever it is in the history, or null when the daemon
 *  does not have it (it may be archived). */
export async function readJob(id: string, signal?: AbortSignal): Promise<Job | null> {
  try {
    return await request<Job>(`api/jobs/${encodeURIComponent(id)}`, undefined, "GET", signal);
  } catch (e) {
    if (e instanceof LocalRequestError && e.status === 404) return null;
    throw e;
  }
}
/** Queues reviews of these pull requests at once. A fork or an author
 *  without known write access needs the user's confirmation first: then
 *  nothing is queued and the answer is "isolation". */
export async function generateReviews(
  items: { clone: string; pr: number }[],
  mode: "single" | "batch",
  confirmIsolation = false,
): Promise<"queued" | "isolation" | "needs_clone"> {
  const response = await fetch(appURL("api/jobs"), {
    method: "POST",
    cache: "no-store",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ items, mode, confirm_isolation: confirmIsolation }),
  });
  const body = await answered(response);
  if (response.status === 409) {
    if (body?.isolation_required) return "isolation";
    if (body?.needs_clone) return "needs_clone";
  }
  if (!response.ok) throw refused(response, body);
  return "queued";
}
/** Queues the review of a group. Besides the answers of `generateReviews`,
 *  a group whose members lack a saved review answers with the numbers. */
export async function generateGroup(
  clone: string,
  group: string,
  confirmIsolation = false,
): Promise<"queued" | "isolation" | "needs_clone" | { missing: number[] }> {
  const response = await fetch(appURL("api/jobs"), {
    method: "POST",
    cache: "no-store",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({
      items: [{ clone, group }],
      mode: "single",
      confirm_isolation: confirmIsolation,
    }),
  });
  const body = await answered(response);
  if (response.status === 409) {
    if (body?.isolation_required) return "isolation";
    if (body?.needs_clone) return "needs_clone";
    if (Array.isArray(body?.members_need_reviews)) return { missing: body.members_need_reviews };
  }
  if (!response.ok) throw refused(response, body);
  return "queued";
}
/** A failed queueing's JSON answer, read once, or null for any other. */
async function answered(response: Response): Promise<Record<string, unknown> | null> {
  if (response.ok) return null;
  const text = await response.text();
  try {
    return { ...JSON.parse(text), text };
  } catch {
    return { text };
  }
}
/** The error of a failed queueing: the daemon's words when it gave them. */
function refused(response: Response, body: Record<string, unknown> | null) {
  return Error(
    typeof body?.message === "string"
      ? body.message
      : `Local request failed (${response.status}): ${String(body?.text ?? "").slice(0, 240)}`,
  );
}
export function selector(clone: string, pr: number, version?: number) {
  return new URLSearchParams({
    clone,
    pr: String(pr),
    ...(version ? { version: String(version) } : {}),
  }).toString();
}
function validDocument(doc: ReviewDocument) {
  if (doc.schema !== "baum.review/1" || !doc.review || !Array.isArray(doc.sections) || !doc.summary)
    throw Error("Invalid review document.");
  return doc;
}
/** A saved review or a draft as the app's lists, previews and chrome read
 *  it: a baum.review/1 document as served, a baum.review/2 one as the review
 *  it makes (its summary, risk and sections). */
export function readableDocument(doc: ReviewDocument | ReviewV2 | Record<string, unknown>) {
  if ((doc as { schema?: unknown }).schema === REVIEW_V2) {
    const review = parseReviewV2(doc);
    if (!review) throw Error("Invalid review document.");
    return chromeOf(review);
  }
  return validDocument(doc as ReviewDocument);
}
export function documentRequest(clone: string, pr: number, version?: number, signal?: AbortSignal) {
  return request<ReviewDocument | ReviewV2>(
    `api/document?${selector(clone, pr, version)}`,
    undefined,
    "GET",
    signal,
  ).then(readableDocument);
}
/** A version of the review as the review page reads it. A baum.review/1
 *  version is read as stored (its own document, which the viewer's Summary
 *  and section pages draw in the page's shell); a baum.review/2 one through
 *  the tile route, with the tiles the person added. */
export function shellRequest(
  clone: string,
  pr: number,
  version?: number,
  signal?: AbortSignal,
  onTiles?: () => void,
) {
  return request<ReviewDocument | ReviewV2 | Record<string, unknown>>(
    `api/document?${selector(clone, pr, version)}`,
    undefined,
    "GET",
    signal,
  ).then((doc) => {
    if ((doc as { schema?: unknown }).schema !== REVIEW_V2)
      return validDocument(doc as ReviewDocument);
    onTiles?.();
    return tilesRequest(clone, pr, version, signal);
  });
}
/** A version of the review as the review page's tabs read it: the review the
 *  page's chrome reads, carrying the baum.review/2 document the tabs read. */
export function tilesRequest(clone: string, pr: number, version?: number, signal?: AbortSignal) {
  return request<TilesAnswer>(
    `api/tiles?${selector(clone, pr, version)}`,
    undefined,
    "GET",
    signal,
  ).then(tiledDocument);
}
/** The daemon's answer for a review's tiles (and a draft's, `?tiles=1`): the
 *  review as a baum.review/2 document, and the pending cards of tiles being
 *  made in the session panel (latest version only). A baum.review/1 version
 *  is answered as stored. */
export type TilesAnswer = {
  document: ReviewDocument | ReviewV2 | Record<string, unknown>;
  problem?: string;
  drafts?: unknown;
};
/** The tile route's answer as both of the page's documents: the
 *  baum.review/2 document the tabs read, and the review the chrome reads
 *  (made from it). A baum.review/1 answer has no baum.review/2 document: its
 *  chrome is the stored review, which the page draws with its built-in
 *  baum.review/1 view. */
export function tilesAnswer(body: TilesAnswer): {
  chrome: ReviewDocument;
  review: ReviewV2 | null;
} {
  const served = body.document as { schema?: unknown } | undefined;
  if (served?.schema === REVIEW_V2) {
    const review = parseReviewV2(served, body.drafts);
    if (!review) throw Error("Invalid review document.");
    return { chrome: chromeOf(review), review };
  }
  return { chrome: validDocument(body.document as ReviewDocument), review: null };
}
/** The review the page's chrome reads, carrying the baum.review/2 document
 *  the tabs read. */
export function tiledDocument(body: TilesAnswer): ReviewDocument {
  const { chrome, review } = tilesAnswer(body);
  return review ? withReview(chrome, review) : chrome;
}
/** Removes a tile the person added from every version of a pull request, or
 *  puts it back where it was. */
export function addedTileRequest(
  clone: string,
  pr: number,
  tile: string,
  action: "remove" | "restore",
) {
  return request<{ tile: string; action: string }>("api/tiles/added", {
    clone,
    pr,
    tile,
    action,
  });
}
/** A version of a group's or review unit's review as its page reads it: a
 *  baum.review/1 version as stored, a baum.review/2 one as the review the
 *  chrome reads carrying the document the tabs read, as a pull request's. */
export function groupDocumentRequest(id: string, version?: number, signal?: AbortSignal) {
  return request<ReviewDocument | ReviewV2>(
    `api/groups/${encodeURIComponent(id)}/document${version ? `?version=${version}` : ""}`,
    undefined,
    "GET",
    signal,
  ).then((doc) => tiledDocument({ document: doc }));
}
export function rowKey(row: Entry) {
  return `${row.clone_id ?? ""}:${row.pull_request.repository}:${row.pull_request.number}`;
}
/** A Pull requests view's pull requests: `history` those closed, merged or no
 *  longer listed whose reviews were saved, any other the open ones. */
export function filtered(entries: Entry[], filter: string) {
  return entries.filter((e) => (filter === "history" ? e.historical : !e.historical));
}
export function cost(value: number | null | undefined) {
  return formatUSD(value);
}

export function isActiveJob(job: Job | undefined): boolean {
  return job?.state === "queued" || job?.state === "running";
}
/** A queue entry belongs to the PR, including its GitHub host, across clones.
 * Active work takes precedence over earlier terminal attempts. A fix and an
 * earlier question to the review's agent are not reviews: see fixJob. */
export function reviewJob(entry: Entry, jobs: Job[]): Job | undefined {
  return prJob(entry, jobs, (job) => !job.kind);
}
/** The PR's latest retry of a review's details, an active one first. */
export function detailsJob(entry: Entry, jobs: Job[]): Job | undefined {
  return prJob(entry, jobs, (job) => job.kind === "details");
}
/** The jobs by PR (repository lower-cased, with its host, and number), built
 *  once per jobs array: the workspace asks about every PR on each render, and
 *  a scan of every job for each would grow with both. */
const jobIndexes = new WeakMap<Job[], Map<string, Job[]>>();
function jobsOf(entry: Pick<Entry, "pull_request">, jobs: Job[]): Job[] {
  let index = jobIndexes.get(jobs);
  if (!index) {
    index = new Map();
    for (const job of jobs) {
      const key = `${job.repository.toLowerCase()}#${job.pr}`;
      const bucket = index.get(key);
      if (bucket) bucket.push(job);
      else index.set(key, [job]);
    }
    jobIndexes.set(jobs, index);
  }
  const { repository, number } = entry.pull_request;
  return index.get(`${repository.toLowerCase()}#${number}`) ?? [];
}
/** What a fix or chat job is called: the Jobs list and transcript page title. */
export function jobName(job: Job): string {
  if (job.kind === "details")
    return `Details of ${job.group ? job.group_name || job.group : `#${job.pr}`}`;
  return job.kind === "chat" ? `Question on #${job.pr}` : fixName(job.fix ?? {});
}
/** The PR's latest fix job, an active one first. */
export function fixJob(entry: Entry, jobs: Job[]): Job | undefined {
  return prJob(entry, jobs, (job) => job.kind === "fix");
}
/** Every fix job of the PR, newest first. */
export function fixJobs(entry: Entry, jobs: Job[]): Job[] {
  return jobsOf(entry, jobs)
    .filter((job) => job.kind === "fix" && ofPR(entry, job))
    .reverse();
}
/** The fix whose transcript `t` opens: the running one, else the latest that
 *  kept a transcript. */
export function watchableFix(entry: Entry, jobs: Job[]): Job | undefined {
  return [fixJob(entry, jobs), ...fixJobs(entry, jobs)].find((job) => job?.has_transcript);
}
function ofPR(entry: Entry, job: Job) {
  return (
    !job.group &&
    job.pr === entry.pull_request.number &&
    job.repository.toLowerCase() === entry.pull_request.repository.toLowerCase()
  );
}
function prJob(entry: Entry, jobs: Job[], kind: (job: Job) => boolean): Job | undefined {
  const matches = (job: Job) => kind(job) && ofPR(entry, job);
  const ofThePR = jobsOf(entry, jobs);
  return ofThePR.findLast((job) => matches(job) && isActiveJob(job)) ?? ofThePR.findLast(matches);
}
/** The group's latest active review job, else its latest one. A retry of its
 *  review's details is not one: see groupDetailsJob. */
export function groupJob(group: Pick<ReviewGroup, "id">, jobs: Job[]): Job | undefined {
  return ofGroup(group, jobs, (job) => !job.kind);
}
/** The group's latest retry of its review's details, an active one first. */
export function groupDetailsJob(group: Pick<ReviewGroup, "id">, jobs: Job[]): Job | undefined {
  return ofGroup(group, jobs, (job) => job.kind === "details");
}
function ofGroup(group: Pick<ReviewGroup, "id">, jobs: Job[], kind: (job: Job) => boolean) {
  const matches = (job: Job) => job.group === group.id && kind(job);
  return jobs.findLast((job) => matches(job) && isActiveJob(job)) ?? jobs.findLast(matches);
}
/** "a", "a and b", "a, b and c". */
export function joinAnd(parts: string[]): string {
  return parts.length < 2
    ? (parts[0] ?? "")
    : `${parts.slice(0, -1).join(", ")} and ${parts[parts.length - 1]}`;
}
/** The name of a fix, by what it fixes. */
export function fixName(fix: {
  conflicts?: boolean;
  checks?: boolean;
  threads?: string | boolean;
  chat?: string | boolean;
}): string {
  const parts = [
    fix.conflicts ? "conflicts" : "",
    fix.checks ? "CI" : "",
    fix.threads ? "review comments" : "",
  ].filter(Boolean);
  // A fix from an answer makes that change only; it is never combined.
  if (fix.chat) return "Fix from this answer";
  return `Fix ${joinAnd(parts.length ? parts : ["CI"])}`;
}
/** Whether a fix may be offered at all: an open pull request whose branch is in
 *  the repository itself, in a repository the signed-in account may push to,
 *  with a local clone. A fix from a conversation needs nothing else; the daemon
 *  checks it all again against GitHub. */
export function fixEligible(entry: Entry): boolean {
  const pr = entry.pull_request;
  if (entry.historical || entry.needs_clone || pr.fork || pr.viewer_can_push !== true) return false;
  return !pr.state || pr.state.toUpperCase() === "OPEN";
}
/** The fix a pull request offers, or null: only an open pull request whose
 *  branch is in the repository itself (not a fork), in a repository the
 *  signed-in account may push to, with a merge conflict, failing checks or,
 *  on the person's own pull request, unresolved review threads or a review
 *  requesting changes. The daemon
 *  checks all of it again against GitHub before anything runs. */
export function fixLabel(entry: Entry): string | null {
  if (!fixEligible(entry)) return null;
  const pr = entry.pull_request;
  const conflicts = entry.merge === "conflict";
  const checks = entry.checks === "failing";
  // A review that requests changes counts as review comments even with no
  // unresolved thread: its summary is the agent's task.
  const threads =
    pr.authored_by_me && ((entry.unresolved ?? 0) > 0 || entry.review === "changes_requested");
  return conflicts || checks || threads ? fixName({ conflicts, checks, threads }) : null;
}
const threadOutcomes: Record<ThreadOutcome["outcome"], string> = {
  resolved: "Replied and resolved",
  replied: "Replied, not resolved",
  skipped: "Left open",
  already_resolved: "Already resolved",
  failed: "Reply failed",
};
/** What became of one review thread, in a few words. */
export function threadOutcomeText(outcome: ThreadOutcome["outcome"]): string {
  return threadOutcomes[outcome] ?? outcome.replaceAll("_", " ");
}
/** A fix's replies in one line: "Replied and resolved 3 of 4 threads". */
export function threadOutcomesSummary(outcomes: ThreadOutcome[] | undefined): string | null {
  if (!outcomes?.length) return null;
  const resolved = outcomes.filter((o) => o.outcome === "resolved").length;
  const replied = outcomes.filter((o) => o.outcome === "replied").length;
  const failed = outcomes.filter((o) => o.outcome === "failed").length;
  const total = `${outcomes.length} ${outcomes.length === 1 ? "thread" : "threads"}`;
  let text = `Replied and resolved ${resolved} of ${total}`;
  if (replied) text += `; replied on ${replied} more without resolving`;
  if (failed) text += `; ${failed} ${failed === 1 ? "reply" : "replies"} failed`;
  return text;
}
/** Starts a feature build of the clone's repository at once, as every run
 *  the person asks for starts: its first build, or the rest of one that
 *  stopped. One the daemon will not run is refused with its reason as the
 *  `LocalRequestError`'s code. */
export async function startFeatureBuild(clone: string, mode?: "fresh"): Promise<Job[]> {
  const answer = await request<{ jobs: Job[] }>("api/jobs", {
    items: [{ clone, pr: 0, kind: "feature_build", ...(mode ? { feature_build_mode: mode } : {}) }],
    mode: "single",
  });
  return answer.jobs;
}
/** What a fix may be limited to: "checks" fixes the failing checks alone,
 *  leaving conflicts and review comments. */
export type FixOnly = "checks";
/** Starts a fix of the pull request at once: the daemon checks GitHub, picks
 *  the review's harness and model and queues it, with nothing to confirm. A
 *  fix it will not run (a fork, no push access, nothing to fix) is refused
 *  with its reason in words, as a `LocalRequestError` whose code is the
 *  reason. `only` limits it, as Fix CI on the Inbox's failing checks does. */
export async function startFix(clone: string, pr: number, only?: FixOnly): Promise<Job[]> {
  const answer = await request<{ jobs: Job[] }>("api/jobs", {
    items: [{ clone, pr, kind: "fix", ...(only ? { only } : {}) }],
    mode: "single",
  });
  return answer.jobs;
}

/** Safe daemon-owned GitHub connection state; credentials never reach the app. */
export type GitHubConnection = {
  state: string;
  host: string;
  login?: string;
  source?: string;
  override: boolean;
  saved: boolean;
  /** The saved connection was granted workflow access, which merging a pull
   *  request that changes GitHub Actions workflows needs. Opt-in. */
  workflow?: boolean;
  pending?: {
    id: string;
    user_code: string;
    verification_uri: string;
    expires_at: string;
    interval: number;
    /** This sign-in asks GitHub for workflow access too. */
    workflow?: boolean;
  };
  error?: string;
  message?: string;
  organization_access?: OrganizationAccess;
};

/** Organizations the person belongs to that the GitHub sign-in cannot reach,
 *  usually because they restrict OAuth app access until an owner approves baum. */
export type OrganizationAccess = { hidden: string[]; approval_url: string };

/** What an Ask is about: a section of the review or the pull request as a
 *  whole. The session panel carries it in the page
 *  context's focus; an earlier question to the review's agent stored it. */
export type ChatFocus = {
  kind: "section" | "overview" | "tile";
  id?: string;
  title?: string;
  anchors?: ChatAnchor[];
};
/** A file, or lines of it, that a focus points at. */
export type ChatAnchor = { path: string; start_line?: number; end_line?: number };
export type ChatCitation = { path: string; start_line: number; end_line: number };
export type ChatAnswer = {
  answer_markdown: string;
  citations: ChatCitation[];
  suggests_fix: { summary: string } | null;
};
export type ChatTurnState =
  | "queued"
  | "running"
  | "completed"
  | "failed"
  | "cancelled"
  | "interrupted";
export type ChatTurn = {
  seq: number;
  question: string;
  focus?: ChatFocus | null;
  answer?: ChatAnswer;
  job_id: string;
  state: ChatTurnState;
  reason?: string;
  note?: string;
  cost_usd?: number | null;
  cost_reason?: string;
  created: string;
  finished?: string;
};
export type ChatConversation = {
  id: string;
  /** The review version the conversation is about. */
  version: number;
  backend: string;
  model: string;
  /** It started without the review's own agent session. */
  seeded: boolean;
  created: string;
  updated: string;
  turns: ChatTurn[];
};
/** A turn that has not settled. */
export const chatTurnActive = (turn: ChatTurn) =>
  turn.state === "queued" || turn.state === "running";
/** The pull request's earlier conversations with the review's agent, newest
 *  first and read-only (no new questions are asked); null when the daemon has
 *  no chat. */
export async function listChats(
  clone: string,
  pr: number,
  signal?: AbortSignal,
): Promise<ChatConversation[] | null> {
  try {
    const body = await request<{ conversations?: ChatConversation[] | null }>(
      `api/prs/chat?${selector(clone, pr)}`,
      undefined,
      "GET",
      signal,
    );
    return body.conversations ?? [];
  } catch (e) {
    // Without the capability the daemon answers 503 {code: "chat_unavailable"}.
    if (e instanceof LocalRequestError && e.code === "chat_unavailable") return null;
    throw e;
  }
}
