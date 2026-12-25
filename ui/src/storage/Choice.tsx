/** Choice is a native radio drawn as a segment, so arrow keys move between the options. */
export function Choice({ checked, label, name, onChoose }: { checked: boolean; label: string; name: string; onChoose(): void }) {
  return <label className="segment segment-choice"><input checked={checked} className="sr-only" name={name} onChange={onChoose} type="radio" />{label}</label>;
}
