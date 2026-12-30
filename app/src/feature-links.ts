import { useEffect, useState, useSyncExternalStore } from "react";
import {
  type DecisionSummary,
  featureStatusLabel,
  type FeatureSummary,
  personLabel,
  WHO_OPTIONS,
} from "@baum/viewer/decision-log";
import type { UrlState } from "@baum/viewer/navigation";
import { appURL, request } from "./api";
import type { GoToItem } from "./go-to";

/** How the app opens a feature, kept apart from the Features page so Go to
 *  can offer features without loading the page. */

/** The view the Features page opens on before the repository shown has
 *  areas. */
export const DEFAULT_VIEW = "in_progress";

/** The view the Features page opens on, the one place that decides it: All
 *  once the repository shown has areas (the directory is then an overview
 *  of the product), else In progress. */
export function defaultView(tree: boolean): "all" | typeof DEFAULT_VIEW {
  return tree ? "all" : DEFAULT_VIEW;
}

/** Whether the Features page shows the area tree, as the page context reads
 *  it to say the view an address without one shows. */
let treeShown = false;
const treeListeners = new Set<() => void>();
export function setTreeShown(shown: boolean) {
  if (shown === treeShown) return;
  treeShown = shown;
  for (const listener of treeListeners) listener();
}
export function useTreeShown(): boolean {
  return useSyncExternalStore(
    (listener) => {
      treeListeners.add(listener);
      return () => treeListeners.delete(listener);
    },
    () => treeShown,
  );
}

/** The address's name for the tab of a feature's page; `tab` is the Features
 *  page's own. */
export const FEATURE_TAB = "feature_tab";

/** The address without an opened feature: its tab and open decision go with
 *  it. */
export function withoutFeature(search?: URLSearchParams): URLSearchParams {
  const next = new URLSearchParams(search);
  for (const key of ["feature", FEATURE_TAB, "open"]) next.delete(key);
  return next;
}

/** The address a feature opens at, from the address it is opened from
 *  (whose view and filters stay) or from nowhere. Every way to open a
 *  feature goes through here: its row, its card, its menu, its copied link
 *  and Go to. */
export function featureSearch(id: string, from?: URLSearchParams): URLSearchParams {
  const next = withoutFeature(from);
  next.set("page", "features");
  next.delete("tab");
  next.set("feature", id);
  return next;
}

export function featureHref(id: string, from?: URLSearchParams): string {
  return appURL(`?${featureSearch(id, from)}`);
}

/** Opens a feature's page, as its row's link does; the directory it was
 *  opened from stays underneath, as it was. */
export function openFeature(url: UrlState, id: string) {
  url.update((current) => featureSearch(id, current), { preventScrollReset: true });
}

/** Who made a decision, in a word or a name. */
export function whoOf(who: DecisionSummary["who"], person: DecisionSummary["person"]): string {
  if (who === "agent") return "Agent";
  return person
    ? personLabel(person)
    : (WHO_OPTIONS.find((each) => each.value === who)?.label ?? "Person");
}

/** How a feature is named in its menu and to assistive technology. */
export function featureName(feature: Pick<FeatureSummary, "title">): string {
  return feature.title || "Untitled change";
}

/** The features Go to offers, all of the repositories' by title, read when
 *  it opens; each is found by its description and its Linear issue keys. */
export function useFeatureGoTo(open: boolean): GoToItem[] {
  const [items, setItems] = useState<GoToItem[]>([]);
  useEffect(() => {
    if (!open) return;
    const abort = new AbortController();
    request<{ features?: FeatureSummary[] }>(
      "api/timeline/features?sort=title&limit=500",
      undefined,
      "GET",
      abort.signal,
    ).then(
      (body) =>
        setItems(
          (body.features ?? []).map((feature) => ({
            id: `feature:${feature.id}`,
            kind: "Change" as const,
            label: featureName(feature),
            detail: [feature.repository?.full_name, featureStatusLabel(feature.status)]
              .filter(Boolean)
              .join(" · "),
            keywords: [feature.description, ...(feature.issue_keys ?? [])]
              .filter(Boolean)
              .join(" "),
            href: featureHref(feature.id),
          })),
        ),
      () => {},
    );
    return () => abort.abort();
  }, [open]);
  return items;
}
