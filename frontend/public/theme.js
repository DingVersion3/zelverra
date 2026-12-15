// Default to the system theme before the app loads so the first paint never
// flashes the wrong theme. GetTheme() corrects it once it answers.
// Kept as a separate file (not inline) so the Content Security Policy can use
// `script-src 'self'` without hashes.
(function () {
  try {
    if (window.matchMedia("(prefers-color-scheme: dark)").matches) {
      document.documentElement.classList.add("dark");
    }
  } catch (error) {
    /* ignore */
  }
})();
