/**
 * Copies text. The hidden textarea goes first because it runs inside the
 * click itself, which every browser allows, also over plain HTTP (an IP and
 * a port). The async clipboard API exists only on HTTPS and localhost, and
 * some browsers refuse it once the click has passed.
 */
export async function copyText(text: string): Promise<boolean> {
  if (copyFromTextarea(text)) return true;
  if (window.isSecureContext && navigator.clipboard) {
    try {
      await navigator.clipboard.writeText(text);
      return true;
    } catch {
      return false;
    }
  }
  return false;
}

function copyFromTextarea(text: string): boolean {
  const area = document.createElement("textarea");
  area.value = text;
  area.setAttribute("readonly", "");
  area.style.cssText = "position:fixed;top:0;left:0;opacity:0;pointer-events:none";
  const active = document.activeElement as HTMLElement | null;
  // Inside an open dialog, so a focus trap or an inert page can't keep the selection out
  const home = active?.closest<HTMLElement>("[role=dialog]") ?? document.body;
  home.appendChild(area);
  area.focus({ preventScroll: true });
  area.select();
  area.setSelectionRange(0, text.length);
  try {
    return document.execCommand("copy");
  } catch {
    return false;
  } finally {
    home.removeChild(area);
    active?.focus?.({ preventScroll: true });
  }
}
