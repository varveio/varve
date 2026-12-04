/**
 * copyText writes text to the clipboard. The async Clipboard API exists only in a secure
 * context, and the UI is often opened over plain HTTP on a LAN address, so it falls back to
 * a hidden textarea and the legacy copy command. Call it from a user gesture; the promise
 * rejects when neither mechanism copied.
 */
export async function copyText(text: string): Promise<void> {
  if (navigator.clipboard) {
    try {
      await navigator.clipboard.writeText(text);
      return;
    } catch {
      // A denied or unavailable permission still leaves the legacy command to try.
    }
  }

  if (!copyWithCommand(text)) throw new Error("clipboard copy failed");
}

function copyWithCommand(text: string) {
  const focused = document.activeElement instanceof HTMLElement ? document.activeElement : null;
  const area = document.createElement("textarea");
  area.value = text;
  area.setAttribute("readonly", "");
  area.style.position = "fixed";
  area.style.top = "0";
  area.style.left = "0";
  area.style.opacity = "0";
  document.body.append(area);
  area.select();

  try {
    return document.execCommand("copy");
  } catch {
    return false;
  } finally {
    area.remove();
    focused?.focus();
  }
}
