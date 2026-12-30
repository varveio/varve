import { Check, Copy } from "lucide-react";
import { type ReactNode, useEffect, useState } from "react";
import type { Command } from "../lib/command";
import { copyText } from "../lib/clipboard";
import { MiddleText } from "./MiddleText";

/** COMMAND_TAIL is how much of a command's end always shows: the last of its target. */
const COMMAND_TAIL = 18;

/** COPIED_FOR is how long, in milliseconds, a strip says that it copied. */
const COPIED_FOR = 2000;

/**
 * CommandStrip is a command as every page shows it: one line, a prompt and the short form, cut in
 * its middle once where the strip is too narrow, the full form in its hover. The whole strip is
 * one button that copies the full form, by a click or by Enter or Space, and says so for a moment
 * where its copy mark stands; where the full form names this server, it says that too. A drag
 * that selects text copies nothing, and a copy of that selection is the full form as well, so
 * what reaches the clipboard always runs. `children` stand between the command and the mark.
 */
export function CommandStrip({ children, className, command }: { children?: ReactNode; className: string; command: Command }) {
  const [copied, setCopied] = useState(false);
  useEffect(() => {
    if (!copied) return;
    const timer = window.setTimeout(() => setCopied(false), COPIED_FOR);
    return () => window.clearTimeout(timer);
  }, [copied]);
  const copy = () => void copyText(command.full).then(() => setCopied(true), () => undefined);
  if (command.untypable) return <div className={`command-strip ${className}`}><span className="meta">{command.full}</span>{children}</div>;

  return <div
    aria-label={`Copy command: ${command.full}`}
    className={`command-strip ${className}`}
    onClick={() => { if (window.getSelection()?.isCollapsed ?? true) copy(); }}
    onCopy={(event) => {
      event.clipboardData.setData("text/plain", command.full);
      event.preventDefault();
    }}
    onKeyDown={(event) => {
      if (event.key !== "Enter" && event.key !== " ") return;
      event.preventDefault();
      copy();
    }}
    role="button"
    tabIndex={0}
    title={command.full}
  >
    <code><span aria-hidden className="inside-prompt">$ </span><MiddleText tail={COMMAND_TAIL} text={command.shown} /></code>
    {children}
    <span aria-live="polite" className="command-copied">{copied ? <><Check aria-hidden />{command.remote ? "Copied, with --endpoint for this server" : "Copied"}</> : <Copy aria-hidden />}</span>
  </div>;
}
