import { useEffect, useState } from "react";
import { SettingsService } from "../bindings/github.com/DingVersion3/zelverra/internal/services";

// Placeholder until the app shell lands (phase 0, built by OpenCode).
// It proves the frontend can call the Go backend through the generated bindings.
export default function App() {
  const [theme, setTheme] = useState<string>("loading");

  useEffect(() => {
    SettingsService.GetTheme()
      .then(setTheme)
      .catch((err: unknown) => setTheme(`error: ${String(err)}`));
  }, []);

  return (
    <main style={{ fontFamily: "system-ui, sans-serif", padding: 32 }}>
      <h1>Zelverra</h1>
      <p>Saved theme: {theme}</p>
    </main>
  );
}
