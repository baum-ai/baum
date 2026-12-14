import { useState, type CSSProperties } from "react";
import { Toggle } from "@baum/viewer/components/ui";
import type { SequenceData } from "../model";
import { Mark, ordinal, Text } from "./common";
import "./sequence.css";

type Message = SequenceData["steps"][number];
const changeOf = (m: Message) =>
  m.change === "added" || m.change === "changed"
    ? m.change
    : m.tone === "new"
      ? "added"
      : undefined;

// Each lane belongs to a sender. Keep a real arrow head even on short
// distances. A loop on the final lane turns inward so it cannot hit the text.
function Signal({ message: m, count }: { message: Message; count: number }) {
  const self = m.from === m.to;
  const backwards = self ? m.to === count - 1 : m.from > m.to;
  const start = ((Math.min(m.from, m.to) + 0.5) / count) * 100;
  const width = (Math.abs(m.from - m.to) / count) * 100;
  return (
    <div className="signal-lanes" aria-hidden="true">
      {Array.from({ length: count }, (_, i) => (
        <span key={i} data-actor={i} className="signal-lane" />
      ))}
      <div
        className="signal-line"
        data-reply={m.reply || undefined}
        data-actor={m.from}
        data-back={backwards || undefined}
        style={{ left: start + "%", width: width + "%" }}
      >
        {self ? (
          <svg className="signal-loop" viewBox="0 0 28 28">
            <path d="M0 6h14a8 8 0 0 1 0 16H1" />
            <path d="m7 17-6 5 6 5" />
          </svg>
        ) : (
          <>
            <span className="signal-stroke" />
            <svg className="signal-head" viewBox="0 0 12 14">
              <path d="m4 2 6 5-6 5" />
            </svg>
          </>
        )}
      </div>
    </div>
  );
}

function Address({ message: m, actors }: { message: Message; actors: string[] }) {
  return (
    <span className="signal-address">
      <span data-actor={m.from}>
        <Text>{actors[m.from] ?? ""}</Text>
      </span>
      {m.from !== m.to ? (
        <>
          <span>{m.reply ? " replies to " : " → "}</span>
          <span data-actor={m.to}>
            <Text>{actors[m.to] ?? ""}</Text>
          </span>
        </>
      ) : null}
    </span>
  );
}

function MessageText({ message: m }: { message: Message }) {
  return (
    <span className="signal-label" data-tone={m.tone}>
      <Text>{m.text}</Text>
      {m.tone !== "new" && m.tone !== "muted" ? <Mark tone={m.tone} /> : null}
      {m.was && m.was !== m.text ? (
        <span className="signal-was">
          Before · <Text>{m.was}</Text>
        </span>
      ) : null}
    </span>
  );
}

export function Sequence({ data }: { data: SequenceData }) {
  const { actors, steps } = data;
  const [actor, pick] = useState<number | null>(null);
  const [point, pointTo] = useState<number | null>(null);
  const [focus, show] = useState(false);
  const changed = steps.filter(changeOf);
  const uniform = steps.length > 0 && steps.every((m) => changeOf(m) === "added");
  const canFocus = changed.length > 0 && changed.length < steps.length;
  const adds = changed.filter((m) => changeOf(m) === "added").length,
    changes = changed.length - adds;
  const matches = (m: Message) => actor === null || m.from === actor || m.to === actor;
  const visible = steps.map((m, i) => ({ m, i })).filter(({ m }) => !focus || changeOf(m));
  const active = point !== null ? steps[point] : null;
  return (
    <div
      className="viz signals"
      style={
        {
          "--actors": actors.length,
          "--track-width": actors.length === 4 ? "42%" : actors.length === 3 ? "34%" : "29%",
        } as CSSProperties
      }
    >
      <div className="signal-grid signal-top">
        <div className="signal-actors">
          {actors.map((name, i) => (
            <button
              key={i}
              type="button"
              data-actor={i}
              aria-pressed={actor === i}
              onClick={() => pick(i === actor ? null : i)}
              title={"Highlight steps involving " + name}
              data-live={Boolean(active && (active.from === i || active.to === i)) || undefined}
            >
              <Text>{name}</Text>
            </button>
          ))}
        </div>
        <div className="signal-detail">
          <div className="signal-status">
            {uniform ? (
              "All " + steps.length + " steps are new"
            ) : changed.length ? (
              <>
                {adds ? (
                  <span>
                    <b>+</b> {adds} new
                  </span>
                ) : null}
                {changes ? (
                  <span>
                    <b>~</b> {changes} changed
                  </span>
                ) : null}
              </>
            ) : (
              steps.length + " steps"
            )}
            {canFocus ? (
              <Toggle checked={focus} onChange={show} className="text-xs">
                Show only changes
              </Toggle>
            ) : null}
          </div>
          <div className="signal-explain">
            {active ? (
              <Address message={active} actors={actors} />
            ) : actor !== null ? (
              <button type="button" className="viz-link" onClick={() => pick(null)}>
                Clear highlight
              </button>
            ) : (
              <div className="signal-legend" aria-hidden="true">
                {steps.some((m) => m.reply) ? (
                  <span>
                    <span className="signal-reply" />
                    Reply
                  </span>
                ) : null}
                {steps.some((m) => m.from === m.to) ? (
                  <span>
                    <svg viewBox="0 0 26 24">
                      <path d="M1 3h12a8 8 0 0 1 0 16H2m5-4-5 4 5 4" />
                    </svg>
                    Within one actor
                  </span>
                ) : null}
              </div>
            )}
          </div>
        </div>
      </div>
      <ol onMouseLeave={() => pointTo(null)}>
        {visible.map(({ m, i }) => (
          <li
            className="signal-grid"
            key={i}
            data-picked={(actor !== null && matches(m)) || undefined}
            data-current={point === i || undefined}
            onMouseEnter={() => pointTo(i)}
          >
            <span className="signal-n" data-change={uniform ? undefined : changeOf(m)}>
              {!uniform && changeOf(m) ? (
                <>
                  <span className="sr-only">{changeOf(m) === "added" ? "New" : "Changed"}</span>
                  <b aria-hidden="true">{changeOf(m) === "added" ? "+" : "~"}</b>
                </>
              ) : null}
              {ordinal(i + 1)}
            </span>
            <Signal message={m} count={actors.length} />
            <div className="signal-content">
              <Address message={m} actors={actors} />
              <MessageText message={m} />
            </div>
          </li>
        ))}
      </ol>
    </div>
  );
}
