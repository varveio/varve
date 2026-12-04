import { type ReactNode, useState } from "react";
import { copyText } from "../lib/clipboard";
import { Button } from "./ui/button";

/**
 * CommandLineOnly stands where the browser leaves something to the command line by design: a
 * plain sentence saying what needs the command line and why, then the command itself, with the
 * values the person has already typed, and a Copy button. It replaces a control the browser does
 * not offer, so nothing is a dead control or silently absent.
 */
export function CommandLineOnly({ children, command }: { children: ReactNode; command: string }) {
  // The outcome is kept with the command it was for, so it says nothing once the command changes.
  const [attempt, setAttempt] = useState<{ command: string; outcome: "copied" | "failed" }>();
  const copied = attempt?.command === command ? attempt.outcome : undefined;

  async function copy() {
    try {
      await copyText(command);
      setAttempt({ command, outcome: "copied" });
    } catch {
      setAttempt({ command, outcome: "failed" });
    }
  }

  return <div className="flex flex-col gap-1 text-sm" role="note">
    <p>{children}</p>
    <pre className="font-mono whitespace-pre-wrap break-all"><code>{command}</code></pre>
    <div className="flex items-center gap-2">
      <Button onClick={() => void copy()} size="sm" type="button" variant="outline">Copy command</Button>
      <span aria-live="polite" className="meta">
        {copied === "copied" ? "Copied." : copied === "failed" ? "Could not copy; select the command and copy it." : ""}
      </span>
    </div>
  </div>;
}
