import { useState } from "react";
import { DialogActions, DialogDetail, DialogTitle } from "@baum/viewer/components/dialog-shell";
import { Field } from "@baum/viewer/components/field";
import { dialogClassName, fieldClassName } from "@baum/viewer/components/primitive-classes";
import { Alert, Button } from "@baum/viewer/components/ui";
import { request } from "./api";
import { type Area, AREA_SET_STAYS, AreaField, type FeatureHome } from "./feature-areas";
import { useModal } from "./modal";

/** A person's rename, description or area of a feature (`PATCH
 *  api/timeline/features/{id}`): the text they set is pinned, so the model
 *  never writes it again, the area they set wins over its code's, and the
 *  change log records each. */

export type FeatureEditField = "title" | "description";

/** The answer of an edit: the feature's text, the fields pinned and its
 *  home. */
export type FeatureEdited = {
  id: string;
  title: string;
  description: string;
  pinned: string[];
} & Partial<FeatureHome>;

/** Sets the feature's area, or with "" gives it back its code's; null when
 *  the feature went with that, as only the area set kept it. */
export async function setFeatureArea(id: string, area: string): Promise<FeatureEdited | null> {
  const answer = await request<FeatureEdited | { id: string; deleted: true }>(
    `api/timeline/features/${encodeURIComponent(id)}`,
    { area_id: area },
    "PATCH",
  );
  return "deleted" in answer ? null : answer;
}

/** Picks the feature's area from the tree, opening on the one it is in. */
export function FeatureAreaDialog({
  id,
  home,
  areas,
  close,
  saved,
}: {
  id: string;
  home: FeatureHome;
  areas: Area[];
  close: () => void;
  saved: (edited: FeatureEdited | null) => void;
}) {
  const dialog = useModal();
  const [area, setArea] = useState(() =>
    areas.some((each) => each.id === home.area_id) ? home.area_id : "",
  );
  const [pending, setPending] = useState(false);
  const [error, setError] = useState("");
  const title = "Set area";
  const save = async () => {
    setPending(true);
    setError("");
    try {
      saved(await setFeatureArea(id, area));
    } catch (e) {
      setError(e instanceof Error ? e.message : "The edit failed.");
    } finally {
      setPending(false);
    }
  };
  return (
    <dialog ref={dialog} onCancel={close} aria-label={title} className={dialogClassName()}>
      <form
        className="flex flex-col gap-4"
        onSubmit={(event) => {
          event.preventDefault();
          void save();
        }}
      >
        <div>
          <DialogTitle>{title}</DialogTitle>
          <DialogDetail>{AREA_SET_STAYS} Map history records it.</DialogDetail>
        </div>
        <AreaField areas={areas} value={area} onChange={setArea} />
        {error ? <Alert>{error}</Alert> : null}
        <DialogActions>
          <Button variant="ghost" size="compact" disabled={pending} onClick={close}>
            Cancel
          </Button>
          <Button
            type="submit"
            size="compact"
            disabled={pending || !area || (home.area_set_by_person && area === home.area_id)}
          >
            Save
          </Button>
        </DialogActions>
      </form>
    </dialog>
  );
}

export function FeatureEditDialog({
  id,
  field,
  value,
  close,
  saved,
}: {
  id: string;
  field: FeatureEditField;
  value: string;
  close: () => void;
  saved: (edited: FeatureEdited) => void;
}) {
  const dialog = useModal();
  const [text, setText] = useState(value);
  const [pending, setPending] = useState(false);
  const [error, setError] = useState("");
  const title = field === "title" ? "Rename change" : "Edit description";
  const save = async () => {
    setPending(true);
    setError("");
    try {
      const edited = await request<FeatureEdited>(
        `api/timeline/features/${encodeURIComponent(id)}`,
        { [field]: text.trim() },
        "PATCH",
      );
      saved(edited);
    } catch (e) {
      setError(e instanceof Error ? e.message : "The edit failed.");
    } finally {
      setPending(false);
    }
  };
  return (
    <dialog ref={dialog} onCancel={close} aria-label={title} className={dialogClassName()}>
      <form
        className="flex flex-col gap-4"
        onSubmit={(event) => {
          event.preventDefault();
          void save();
        }}
      >
        <div>
          <DialogTitle>{title}</DialogTitle>
          <DialogDetail>
            What you set stays: the model no longer rewrites it. Map history records it.
          </DialogDetail>
        </div>
        <Field label={field === "title" ? "Title" : "Description"}>
          {field === "title" ? (
            <input
              className={fieldClassName()}
              maxLength={120}
              value={text}
              onChange={(event) => setText(event.target.value)}
            />
          ) : (
            <textarea
              className={fieldClassName()}
              rows={5}
              maxLength={1000}
              value={text}
              onChange={(event) => setText(event.target.value)}
            />
          )}
        </Field>
        {error ? <Alert>{error}</Alert> : null}
        <DialogActions>
          <Button variant="ghost" size="compact" disabled={pending} onClick={close}>
            Cancel
          </Button>
          <Button
            type="submit"
            size="compact"
            disabled={pending || (field === "title" && !text.trim())}
          >
            Save
          </Button>
        </DialogActions>
      </form>
    </dialog>
  );
}
