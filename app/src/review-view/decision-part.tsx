import pluralize from "pluralize";
import { useId, useRef, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { cn } from "@baum/viewer/components/classnames";
import { InlineMarkdown, Markdown } from "@baum/viewer/components/markdown";
import { JumpLink } from "@baum/viewer/components/review-parts";
import { RiskMeter } from "@baum/viewer/components/review-summary";
import { Badge, type BadgeTone } from "@baum/viewer/components/ui";
import {
  riskScoreTone,
  riskScoreView,
  type RecommendationDecision,
  type ReviewDocument,
  type Tone,
} from "@baum/viewer/review-document";
import type { Selection } from "@baum/viewer/review-selection";
import { citesData } from "../comment-at";
import { MenuButton, useContextMenu, type MenuItem } from "../context-menu";
import { firstSentence } from "../pending-review-model";
import { useTileHost } from "../tiles/host";
import { useAfterSteps } from "../up-next";
import {
  decisionChecks,
  repositoryLink,
  riskSummary,
  type CheckedRisk,
  type ReviewV2,
  type V2VerdictPoint,
} from "./model";

const SCORE_INK: Record<Tone, string> = {
  neutral: "text-primary",
  info: "text-status-info",
  positive: "text-status-positive",
  caution: "text-status-caution",
  critical: "text-status-critical",
};

/** The verdict in two words, as the pill that opens the strip. */
const DECISION: Record<RecommendationDecision, { label: string; tone: BadgeTone }> = {
  approve: { label: "Safe to merge", tone: "positive" },
  look_first: { label: "Look first", tone: "caution" },
  request_changes: { label: "Changes needed", tone: "critical" },
};

const TIER: Record<string, { label: string; ink: string }> = {
  critical: { label: "Critical", ink: "text-status-critical" },
  high: { label: "High", ink: "text-status-critical" },
  medium: { label: "Medium", ink: "text-status-caution" },
  low: { label: "Low", ink: "text-tertiary" },
};

/** A row of the list: what it is, what it says, and where to read on. */
const ROW =
  "grid gap-x-4 gap-y-0.5 px-4 py-2.5 @2xl:grid-cols-[7rem_minmax(0,1fr)_auto] @2xl:items-baseline";
const ROW_LABEL = "text-xs font-medium tracking-[0.08em] uppercase";

/** A point or a risk of the list. Its menu (the ⋯, or a right click) offers
 *  Add as comment: a comment on it (a risk, or a point's section, placed on
 *  the code it cites, as `commentAt` reads the row's marks) written with its
 *  text, in the Comments tab, to edit before saving. */
function CheckRow({
  check,
  label,
  ink,
  text,
  marks,
  commentable,
  link,
}: {
  check: "point" | "risk";
  label: string;
  ink: string;
  text: string;
  /** The row's `data-comment-*` marks. */
  marks: Record<`data-comment-${string}`, string | undefined>;
  commentable: boolean;
  link: ReactNode;
}) {
  const host = useTileHost();
  const menu = useContextMenu();
  const row = useRef<HTMLLIElement>(null);
  const hasMenu = commentable && Boolean(host.commentAt);
  const items = (at: Element | null = row.current): MenuItem[] => {
    const start = hasMenu && at ? host.commentAt?.(at) : null;
    return start ? [{ label: "Add as comment", onSelect: () => start(text) }] : [];
  };
  const name = firstSentence(text.trim()) || label;
  return (
    <li
      ref={row}
      data-check={check}
      data-list-row=""
      {...marks}
      className={ROW}
      onContextMenu={
        hasMenu ? (event) => menu.open(event, items(event.target as Element), name) : undefined
      }
    >
      <span className={cn(ROW_LABEL, ink)}>{label}</span>
      <span className="min-w-0 text-base leading-[1.55] text-primary">
        <InlineMarkdown>{text}</InlineMarkdown>
      </span>
      {link || hasMenu ? (
        <span className="flex items-center gap-1 justify-self-start @2xl:justify-self-end">
          {link}
          {hasMenu ? (
            <span className="-my-1.5 inline-flex">
              <MenuButton label={name} items={() => items()} menu={menu} />
            </span>
          ) : null}
        </span>
      ) : null}
      {menu.menu ? createPortal(menu.menu, document.body) : null}
    </li>
  );
}

/** What to decide, first on the Overview: the verdict (its two words and its
 *  sentence) beside the risk score, then what to check before merging (the
 *  verdict's points and the open risks of the sections rated medium or
 *  higher, each leading to its section, the low ones folded under their
 *  count), and why the score is what it is. Every review with a verdict
 *  shows it, points or not.
 *
 *  `listed` is false on a brief, whose one section is on the Overview
 *  itself: its risks are right below, so the list keeps to the points.
 *  `commentable` is false on an earlier version, which takes no comment. */
export function DecisionPart({
  review,
  listed,
  commentable,
  titleOf,
  select,
}: {
  review: ReviewV2;
  listed: boolean;
  commentable: boolean;
  titleOf: (id: string) => string | undefined;
  select: (selection: Selection) => void;
}) {
  const score = riskScoreView({
    summary: { risk_score: review.summary.risk_score },
    sections: review.sections,
  } as unknown as Pick<ReviewDocument, "summary" | "sections">);
  const why = riskSummary(review);
  const verdict = review.summary.verdict;
  const decision = verdict ? DECISION[verdict.decision] : undefined;
  const sentence = verdict?.text.trim() ?? "";
  const checks = decisionChecks(review);
  const risks = listed ? checks.risks : [];
  const low = listed ? checks.low : [];
  const pr = { repository: review.review.repository, number: review.review.pull_request };
  const steps = useAfterSteps(pr);
  const id = useId();
  const afterStep = (step: V2VerdictPoint, at: number) => {
    const done = steps.done.has(step.text);
    const link = step.link && repositoryLink(step.link.url, pr.repository) ? step.link : undefined;
    const title = listed && step.section ? titleOf(step.section) : "";
    return (
      <li
        key={`after-${at}`}
        data-step=""
        data-done={done ? "" : undefined}
        className="grid grid-cols-[auto_minmax(0,1fr)] items-baseline gap-x-2.5 gap-y-0.5 @2xl:grid-cols-[auto_minmax(0,1fr)_auto]"
      >
        <input
          id={`${id}-${at}`}
          type="checkbox"
          className="relative top-0.5"
          checked={done}
          disabled={!steps.ready}
          onChange={(event) => steps.tick(step.text, event.target.checked)}
        />
        <label htmlFor={`${id}-${at}`} className="min-w-0 cursor-pointer text-base leading-[1.55]">
          <span
            className={cn("font-semibold", done ? "text-tertiary line-through" : "text-primary")}
          >
            <InlineMarkdown>{step.text}</InlineMarkdown>
          </span>
          {step.detail ? (
            <span className="block text-secondary">
              <InlineMarkdown>{step.detail}</InlineMarkdown>
            </span>
          ) : null}
        </label>
        {link ? (
          <a
            className="col-start-2 justify-self-start text-base whitespace-nowrap text-status-info hover:underline @2xl:col-start-3 @2xl:row-start-1 @2xl:justify-self-end"
            href={link.url}
            target="_blank"
            rel="noreferrer"
          >
            {link.label} ↗
          </a>
        ) : title && step.section ? (
          <JumpLink
            className="col-start-2 justify-self-start @2xl:col-start-3 @2xl:row-start-1 @2xl:justify-self-end"
            onClick={() => select({ kind: "section", id: step.section! })}
          >
            <InlineMarkdown>{title}</InlineMarkdown> →
          </JumpLink>
        ) : null}
      </li>
    );
  };
  // The steps after merging are one group under one label, a checklist.
  const afterGroup =
    checks.after.length > 0 ? (
      <li
        key="after"
        data-check="after"
        className="grid gap-x-4 gap-y-1.5 bg-status-info-bg px-4 py-2.5 @2xl:grid-cols-[7rem_minmax(0,1fr)] @2xl:items-baseline"
      >
        <span className={cn(ROW_LABEL, "text-status-info")}>After merging</span>
        <ol aria-label="Steps after merging" className="grid gap-y-2.5">
          {checks.after.map(afterStep)}
        </ol>
      </li>
    ) : null;
  const listedChecks = checks.after.length + checks.points.length + risks.length;
  const riskRow = ({ risk, section }: CheckedRisk) => {
    const tier = TIER[risk.tier] ?? TIER.low!;
    const title = titleOf(section);
    return (
      <CheckRow
        key={risk.id}
        check="risk"
        label={tier.label}
        ink={tier.ink}
        text={risk.text}
        marks={{
          "data-comment-risk": risk.id,
          "data-comment-title": firstSentence(risk.text.trim()),
          "data-comment-cites": citesData(risk.cites),
        }}
        commentable={commentable}
        link={
          title ? (
            <JumpLink onClick={() => select({ kind: "risk", section, id: risk.id })}>
              <InlineMarkdown>{title}</InlineMarkdown> →
            </JumpLink>
          ) : null
        }
      />
    );
  };
  return (
    <section
      aria-label="Risk"
      data-review-block=""
      className="overflow-hidden rounded-lg border border-default bg-surface-card outline-none data-[review-block-active]:border-strong"
    >
      <div className="flex flex-wrap items-center gap-x-6 gap-y-3 p-4">
        <p className="flex min-w-0 flex-[1_1_24rem] flex-wrap items-baseline gap-x-3 gap-y-1.5">
          {decision ? <Badge tone={decision.tone}>{decision.label}</Badge> : null}
          {checks.after.length > 0 ? (
            <Badge tone="info">{pluralize("step", checks.after.length, true)} after merging</Badge>
          ) : null}
          {sentence ? (
            <span data-verdict="" className="min-w-0 text-base leading-[1.5] font-semibold">
              <InlineMarkdown>{sentence}</InlineMarkdown>
            </span>
          ) : null}
        </p>
        <p className="flex flex-none flex-wrap items-center gap-x-3 gap-y-1">
          <span className="text-xs font-medium tracking-[0.08em] text-tertiary uppercase">
            Risk
          </span>
          {score.assessed ? (
            <>
              <span
                className={cn(
                  "text-2xl font-medium tabular-nums",
                  SCORE_INK[riskScoreTone(score.score)],
                )}
              >
                {score.lowerBound ? `≥ ${score.score}` : score.score}
                <span className="text-base text-tertiary"> of 5</span>
              </span>
              <RiskMeter
                score={score.score}
                lowerBound={score.lowerBound}
                tone={riskScoreTone(score.score)}
              />
              {score.lowerBound ? null : (
                <span className="text-base text-secondary">{score.meaning}</span>
              )}
            </>
          ) : (
            <span className="text-base font-medium text-primary">Not assessed</span>
          )}
        </p>
      </div>
      {listedChecks + low.length > 0 ? (
        <div className="border-t border-default">
          {listedChecks > 0 ? (
            <ul aria-label="Check these" className="divide-y divide-subtle">
              {afterGroup}
              {checks.points.map((point, at) => {
                // A section several points name is linked once, after the
                // last of them.
                const later = checks.points
                  .slice(at + 1)
                  .some((next) => next.section === point.section);
                const title = listed && point.section && !later ? titleOf(point.section) : "";
                return (
                  <CheckRow
                    key={`point-${at}`}
                    check="point"
                    label="Before merging"
                    ink="text-status-caution"
                    text={point.text}
                    marks={{ "data-comment-section": point.section }}
                    commentable={commentable}
                    link={
                      title && point.section ? (
                        <JumpLink onClick={() => select({ kind: "section", id: point.section! })}>
                          <InlineMarkdown>{title}</InlineMarkdown> →
                        </JumpLink>
                      ) : null
                    }
                  />
                );
              })}
              {risks.map(riskRow)}
            </ul>
          ) : null}
          {low.length > 0 ? (
            <details data-check-low="" className={cn(listedChecks > 0 && "border-t border-subtle")}>
              <summary className="cursor-pointer px-4 py-2.5 text-base text-secondary hover:text-primary">
                {pluralize("low risk", low.length, true)} in{" "}
                {pluralize("section", new Set(low.map((each) => each.section)).size, true)}
              </summary>
              <ul aria-label="Low risks" className="divide-y divide-subtle border-t border-subtle">
                {low.map(riskRow)}
              </ul>
            </details>
          ) : null}
        </div>
      ) : null}
      {why ? (
        <div className="border-t border-default px-4 py-3">
          <Markdown className="max-w-[80ch] text-base leading-[1.6] text-secondary">{why}</Markdown>
        </div>
      ) : !score.assessed ? (
        <p className="border-t border-default px-4 py-3 text-base text-secondary">
          {score.legacy
            ? "This review was generated before risk scores. Regenerate it to assess."
            : "No current section of this review was rated."}
        </p>
      ) : null}
    </section>
  );
}
