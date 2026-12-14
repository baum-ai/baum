import { StrictMode } from "react";
import { createRoot } from "react-dom/client";

import { Gallery } from "./gallery";
import "./gallery.css";

const root = createRoot(document.getElementById("root")!);
const render = (Page: typeof Gallery) =>
  root.render(
    <StrictMode>
      <Page />
    </StrictMode>,
  );
render(Gallery);

// Edits to a diagram, its styles or the samples redraw the gallery.
// The address preserves the controls across reloads.
if (import.meta.hot) {
  import.meta.hot.accept("./gallery", (next) => {
    if (next) render(next.Gallery as typeof Gallery);
  });
}
