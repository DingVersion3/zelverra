/**
 * The backend wraps validation errors with "invalid source settings:". Strip
 * that prefix for inline display, falling back to the full message otherwise.
 * The pasted-link path reuses the same prefix, so this is shared by sources
 * and postings.
 */
export function cleanError(error: unknown): string {
  const message = error instanceof Error ? error.message : String(error);
  const prefix = "invalid source settings:";
  if (message.toLowerCase().startsWith(prefix)) {
    return message.slice(prefix.length).trim();
  }
  return message;
}
