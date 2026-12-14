import { useState, type CSSProperties } from "react";
import type { PathData } from "../model";
import { ChevronDownIcon } from "@baum/viewer/components/icons";
import { Mark, ordinal, Text, useRoom } from "./common";
import { pathMap } from "./routes";
import { Lane, RouteActions } from "./route-map";
import "./path.css";

/** A short label can share its space with a longer neighbour. A single
 * unbreakable word has to fit on its own, as does each marked stop. */
export function stationWidths(steps: PathData["steps"]) {
  return steps.map(({ title }) => {
    const widest = Math.max(0, ...title.split(/\s+/).map((word) => word.length));
    return Math.max(106, widest * 9.5 + 24, Math.min(158, title.length * 4.9));
  });
}

export function Path({ data }: { data: PathData }) {
  const { ref, width } = useRoom();
  const [choice, select] = useState<number | null>(null);
  const [hover, point] = useState<number | null>(null);
  const [all, show] = useState(false);
  const { steps, band } = data;
  const { branches } = pathMap(data);
  const active = hover ?? choice;
  const widths = stationWidths(steps);
  const across = width >= widths.reduce((a, b) => a + b, 0);
  const detail = choice && !all ? steps[choice - 1] : undefined;
  const preview = (at: number) => ({
    onMouseEnter: () => point(at),
    onMouseLeave: () => point(null),
    onFocus: () => point(at),
    onBlur: () => point(null),
    "data-active": active === at || undefined,
  });
  return (
    <div className="viz" ref={ref}>
      <div className="routes" data-path={across ? "across" : "down"}>
        <RouteActions
          label={steps.length + " steps"}
          steps={steps}
          legend={across}
          all={all}
          show={(v) => {
            show(v);
            select(null);
          }}
        />
        {across ? (
          <div
            className="route-strip"
            style={{ "--route-columns": widths.map((w) => w + "fr").join(" ") } as CSSProperties}
          >
            <ol className="route-stations" aria-label="Main path">
              {steps.map((step, i) => {
                const at = i + 1;
                const content = (
                  <>
                    <span className="route-point">
                      {ordinal(at)}
                      {step.more && !all ? (
                        <ChevronDownIcon aria-hidden="true" className="size-4" />
                      ) : null}
                    </span>
                    <span className="route-title">
                      <Text>{step.title}</Text>
                    </span>
                    {step.tone === "new" ? (
                      <span className="sr-only">
                        <Mark tone={step.tone} />
                      </span>
                    ) : (
                      <Mark tone={step.tone} />
                    )}
                  </>
                );
                return (
                  <li
                    key={i}
                    data-step={at}
                    data-tone={step.tone}
                    data-traced={(active && at <= active) || undefined}
                    {...preview(at)}
                  >
                    {step.more && !all ? (
                      <button
                        type="button"
                        aria-expanded={choice === at}
                        onClick={() => select(choice === at ? null : at)}
                      >
                        {content}
                      </button>
                    ) : (
                      <div>{content}</div>
                    )}
                  </li>
                );
              })}
            </ol>
            {band && (
              <div className="route-zone">
                <span style={{ gridColumn: band.from + " / " + (band.to + 1) }}>
                  <span>
                    <Text>{band.label}</Text>
                  </span>
                </span>
              </div>
            )}
            {(all || detail?.more) && (
              <div className="route-notes">
                {steps.map(
                  (s, i) =>
                    s.more &&
                    (all || i + 1 === choice) && (
                      <p key={i}>
                        <strong>{ordinal(i + 1)}</strong> <Text>{s.more}</Text>
                      </p>
                    ),
                )}
              </div>
            )}
            {branches.length > 0 && (
              <ol className="route-outcomes" aria-label="Other outcomes">
                {branches.map(({ label, from, exit, skip }, i) => (
                  <li key={i} data-from={from} {...preview(from)}>
                    <span className="route-from">
                      <span className="sr-only">After step </span>
                      {ordinal(from)}
                    </span>
                    <span className="route-condition">
                      <strong>
                        <Text>{label}</Text>
                      </strong>
                      {exit?.why && (
                        <span className="route-note">
                          <Text>{exit.why}</Text>
                        </span>
                      )}
                      {skip?.note && (
                        <span className="route-note">
                          <Text>{skip.note}</Text>
                        </span>
                      )}
                    </span>
                    <span className="route-link" aria-hidden="true">
                      →
                    </span>
                    {exit && (
                      <span className="route-result" data-tone={exit.tone}>
                        <Text>{exit.outcome}</Text> <Mark tone={exit.tone} />
                      </span>
                    )}
                    {skip && (
                      <span className="route-resume">
                        Rejoin at {ordinal(skip.to)} · <Text>{steps[skip.to - 1]!.title}</Text>
                      </span>
                    )}
                  </li>
                ))}
              </ol>
            )}
          </div>
        ) : (
          <Lane
            lane={{ steps }}
            branches={branches}
            band={band}
            all={all}
            selection={{ at: choice, select }}
          />
        )}
      </div>
    </div>
  );
}
