import { useLayoutEffect, useRef, useState } from "react";
import { Button } from "@baum/viewer/components/ui";
import type { DecisionData, DecisionRow } from "../model";
import { Mark, ordinal, Text } from "./common";
import "./decision.css";

function Condition({ row }: { row: DecisionRow }) {
  return (
    <span className="rule-test">
      <Text>{row.when}</Text>
      {row.when_note ? (
        <span className="rule-note">
          <Text>{row.when_note}</Text>
        </span>
      ) : null}
    </span>
  );
}

function Outcome({ row }: { row: DecisionRow }) {
  return (
    <span className="rule-result" data-tone={row.tone}>
      <span className="rule-answer">
        <Text>{row.then}</Text>
        {row.tone !== "muted" ? <Mark tone={row.tone} /> : null}
      </span>
      {row.then_note ? (
        <span className="rule-note">
          <Text>{row.then_note}</Text>
        </span>
      ) : null}
    </span>
  );
}

// Share an answer only when every detail agrees. The walk always uses
// the individual rows, in their original order.
function byOutcome(rows: DecisionRow[]) {
  const groups: { start: number; answer: DecisionRow; cases: DecisionRow[] }[] = [];
  for (const [index, row] of rows.entries()) {
    const last = groups.at(-1);
    if (
      last &&
      row.then === last.answer.then &&
      row.then_note === last.answer.then_note &&
      row.tone === last.answer.tone &&
      row.when.trim().toLowerCase() !== "otherwise"
    ) {
      last.cases.push(row);
    } else groups.push({ start: index, answer: row, cases: [row] });
  }
  return groups;
}

function Ledger({ rows }: { rows: DecisionRow[] }) {
  return (
    <ol className="rules-list" aria-label="First match wins">
      {byOutcome(rows).map(({ start, answer, cases }) => (
        <li key={start} data-added={answer.tone === "new" || undefined}>
          <div className="rule-conditions">
            {cases.map((row, index) => (
              <div className="rule-line" key={index}>
                <span className="rule-order" aria-hidden="true">
                  {ordinal(start + index + 1)}
                </span>
                {index > 0 ? <span className="sr-only">Or</span> : null}
                <Condition row={row} />
              </div>
            ))}
          </div>
          <span
            className="rule-link"
            aria-hidden="true"
            data-joined={cases.length > 1 || undefined}
          >
            <svg className="rule-arrow" viewBox="0 0 32 16">
              <path d="M2 8h27m-5-5 5 5-5 5" />
            </svg>
          </span>
          <span className="sr-only">Then</span>
          <Outcome row={answer} />
        </li>
      ))}
    </ol>
  );
}

/** The reader supplies each answer. Only the schema's explicit final
 * "otherwise" can conclude the walk without one. */
function Walk({ rows }: { rows: DecisionRow[] }) {
  const [at, go] = useState(0);
  const [chosen, match] = useState(false);
  const row = rows[at];
  const fallback = at === rows.length - 1 && row?.when.trim().toLowerCase() === "otherwise";
  const done = chosen || fallback || !row;
  // The answer buttons disappear on a match. Put keyboard users on
  // the next action instead of leaving focus on the document body.
  const actions = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    const buttons = actions.current;
    if (
      buttons &&
      (!buttons.contains(document.activeElement) || document.activeElement?.matches(":disabled"))
    ) {
      buttons
        .querySelector<HTMLButtonElement>("button:enabled:last-child")
        ?.focus({ preventScroll: true });
    }
  }, [done, at]);
  const jump = (i: number) => {
    match(false);
    go(i);
  };
  return (
    <div className="walk">
      <div className="walk-progress" aria-hidden="true">
        {rows.map((_, i) => (
          <span key={i} data-current={i === at || undefined} data-past={i < at || undefined} />
        ))}
      </div>
      <div aria-live="polite" aria-atomic="true">
        {row ? (
          <div className="walk-test">
            <div className="walk-order">
              <span
                className="rule-order"
                aria-current="step"
                aria-label={"Condition " + (at + 1) + " of " + rows.length}
              >
                {ordinal(at + 1)}
              </span>
              <span className="viz-kicker">
                {done ? (fallback ? "No earlier match" : "First match") : "Does this apply?"}
              </span>
            </div>
            <Condition row={row} />
            {done ? <Outcome row={row} /> : null}
          </div>
        ) : (
          <div className="walk-test">
            None of these conditions matched. No further outcome is listed.
          </div>
        )}
      </div>
      <div ref={actions} className="walk-buttons">
        <button
          type="button"
          className="viz-link"
          disabled={!chosen && !at}
          onClick={() => jump(chosen ? at : at - 1)}
        >
          ← Back
        </button>
        {done ? (
          <Button variant="secondary" size="compact" onClick={() => jump(0)}>
            Start over
          </Button>
        ) : (
          <>
            <Button variant="secondary" size="compact" onClick={() => jump(at + 1)}>
              No, continue
            </Button>
            <Button variant="primary" size="compact" onClick={() => match(true)}>
              Yes, matches
            </Button>
          </>
        )}
      </div>
      {at > 0 && (
        <div className="walk-trail" role="group" aria-label="Earlier answers">
          {rows.slice(0, at).map((r, i) => (
            <button
              key={i}
              type="button"
              aria-label={"Revisit condition " + (i + 1) + ", " + r.when + ". Answered no"}
              title="Change this answer"
              onClick={() => jump(i)}
            >
              <span>{ordinal(i + 1)}</span>
              <span>
                <Text>{r.when}</Text>
              </span>
              <strong>No</strong>
              <span aria-hidden="true">↶</span>
            </button>
          ))}
        </div>
      )}
    </div>
  );
}

export function Decision({ data }: { data: DecisionData }) {
  const [trace, toggle] = useState(false);
  return (
    <div className="viz rules">
      <div className="viz-actions">
        <span>First match wins</span>
        <button
          type="button"
          className="viz-link"
          aria-pressed={trace}
          onClick={() => toggle(!trace)}
        >
          {trace ? (
            "All conditions"
          ) : (
            <>
              Step through <span aria-hidden="true">→</span>
            </>
          )}
        </button>
      </div>
      {data.subject ? (
        <div className="rules-heading">
          <Text>{data.subject}</Text>
        </div>
      ) : null}
      {trace ? <Walk rows={data.rows} /> : <Ledger rows={data.rows} />}
    </div>
  );
}
