import React from "react";
import ReactDOM from "react-dom/client";
import "@fontsource-variable/inter";

import App from "./App";
import "./index.css";

// A link or text dragged in from another app must never navigate the
// app's own window to that page. The app takes no drops yet.
for (const type of ["dragover", "drop"] as const) {
  window.addEventListener(type, (event) => event.preventDefault());
}

// The webview's own menu on a link offers "Open Link", which loads the page
// inside the app with no way back. Wails hides it only in production
// builds, and then not over selected text, so it is blocked on every link
// here; ExternalLink offers its own menu instead.
window.addEventListener("contextmenu", (event) => {
  if (event.target instanceof Element && event.target.closest("a")) {
    event.preventDefault();
  }
});

ReactDOM.createRoot(document.getElementById("root") as HTMLElement).render(
  <React.StrictMode>
    <App />
  </React.StrictMode>,
);
