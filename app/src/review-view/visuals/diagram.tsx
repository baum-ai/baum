import { useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { FitScreenIcon } from "@baum/viewer/components/icons";
import { InlineMarkdown } from "@baum/viewer/components/markdown";
import { dialogClassName } from "@baum/viewer/components/primitive-classes";
import { IconButton, CloseButton } from "@baum/viewer/components/ui";
import { useModal } from "../../modal";

export function EnlargeButton({ title, open }: { title: string; open: () => void }) {
  return (
    <IconButton
      label={"Enlarge " + title}
      className="-my-0.5"
      aria-haspopup="dialog"
      onClick={open}
    >
      <FitScreenIcon className="size-4" />
    </IconButton>
  );
}

/** One live diagram, even while enlarged. Move its portal container
 * instead of remounting the component, so a comparison, selected node
 * or decision in progress survives both transitions. */
export function Diagram({
  title,
  caption,
  expanded,
  close,
  children,
}: {
  title: string;
  caption?: string | null;
  expanded: boolean;
  close: () => void;
  children: ReactNode;
}) {
  const inline = useRef<HTMLDivElement>(null);
  const large = useRef<HTMLDivElement>(null);
  const dialog = useModal(expanded);
  const dismiss = () => {
    // Let the browser restore focus before React detaches the dialog.
    dialog.current?.close();
    close();
  };
  const [surface] = useState(() => document.createElement("div"));
  useLayoutEffect(() => {
    const slot = inline.current;
    if (!slot) return;
    const destination = large.current;
    if (expanded && destination) {
      // Protect the reading position behind the dialog.
      slot.style.height = slot.offsetHeight + "px";
      destination.append(surface);
    } else {
      slot.style.height = "";
      slot.append(surface);
    }
  }, [expanded, surface]);
  return (
    <>
      <div ref={inline} className="min-w-0" />
      {expanded ? (
        <dialog
          ref={dialog}
          aria-label={title}
          className={dialogClassName({ size: "wide" }) + " diagram-room"}
          onCancel={(e) => {
            e.preventDefault();
            dismiss();
          }}
          onContextMenu={(e) => e.stopPropagation()}
        >
          <div className="flex items-start gap-4">
            <div className="flex-1 min-w-0">
              <div className="text-lg font-semibold leading-tight">
                <InlineMarkdown>{title}</InlineMarkdown>
              </div>
              {caption && caption !== title ? (
                <InlineMarkdown className="mt-2 block max-w-[85ch] text-base text-secondary">
                  {caption}
                </InlineMarkdown>
              ) : null}
            </div>
            <CloseButton label="Close enlarged diagram" onClick={dismiss} />
          </div>
          <div ref={large} className="diagram-scroll min-w-0" />
        </dialog>
      ) : null}
      {createPortal(<div className="@container min-w-0">{children}</div>, surface)}
    </>
  );
}
