/**
 * MiddleText is one line of text that is cut in its middle, once, to the width it is given: its
 * last `tail` characters always show, and what comes before them ends in the ellipsis where it
 * does not fit. The cut is the layout's, so it follows the width; the text is whole for a copy of
 * the selection. A short text is one run, with nothing to cut.
 */
export function MiddleText({ tail, text }: { tail: number; text: string }) {
  if (text.length <= tail + 16) return <span className="middle-whole">{text}</span>;
  return <span className="middle-text"><span className="middle-head">{text.slice(0, -tail)}</span><span className="middle-tail">{text.slice(-tail)}</span></span>;
}
