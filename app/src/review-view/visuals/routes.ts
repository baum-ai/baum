import type { FlowData, FlowStep, PathBand, PathData, PathExit, PathSkip } from "../model";

type Track = FlowData["lanes"][number];
export type Branch = {
  from: number;
  label: string;
  steps: FlowStep[];
  exit?: PathExit;
  skip?: PathSkip;
};

export type MapData = {
  tracks: Track[];
  branches: Branch[];
  band?: PathBand;
};

export function flowMap({ lanes }: FlowData): MapData {
  const tracks: Track[] = [];
  const branches: Branch[] = [];
  for (const [at, lane] of lanes.entries()) {
    const from = lane.from;
    if (at && from && Number.isInteger(from) && lanes[0]?.steps[from - 1]) {
      branches.push({ from, label: lane.label ?? "", steps: lane.steps });
    } else if (lane.steps.length) tracks.push(lane);
  }
  // The main steps have a fixed order. Sort only the detached paths so
  // their connectors cannot cross. A separate lane never gains a parent.
  branches.sort((a, b) => a.from - b.from);
  return { tracks, branches };
}

export function pathMap({ steps, exits = [], skips = [], band }: PathData): MapData {
  const branches: Branch[] = [
    ...exits.map((exit) => ({ from: exit.after, label: exit.label, steps: [], exit })),
    ...skips.map((skip) => ({ from: skip.from, label: skip.label, steps: [], skip })),
  ];
  branches.sort((a, b) => a.from - b.from);
  return { tracks: [{ steps }], branches, band };
}

/** Each branch wants its label level with the step it leaves. Measure
 * offsets from a tightly stacked list, so any nondecreasing set of
 * offsets keeps the cards apart. Where two would collide, pool their
 * offsets and move the group together (isotonic regression). */
export function branchOffsets(desired: number[], room: number): number[] {
  const offsets: number[] = [];
  for (const [i, target] of desired.entries()) {
    let start = i;
    let mean = target;
    while (start > 0 && offsets[start - 1]! > mean) {
      const count = i - start + 1;
      start -= 1;
      mean = (mean * count + offsets[start]!) / (count + 1);
    }
    for (let j = start; j <= i; j++) offsets[j] = mean;
  }
  return offsets.map((offset) => Math.max(0, Math.min(room, offset)));
}
