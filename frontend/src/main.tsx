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

ReactDOM.createRoot(document.getElementById("root") as HTMLElement).render(
  <React.StrictMode>
    <App />
  </React.StrictMode>,
);
