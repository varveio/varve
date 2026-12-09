import { Combobox } from "@base-ui/react/combobox";
import { Check } from "lucide-react";
import type { ReactNode } from "react";
import { Button } from "../components/ui/button";
import { Skeleton } from "../components/ui/skeleton";
import { focusOnMount } from "../lib/utils";
import type { Field } from "./fields";
import { byCount, isReservedKey } from "./keyOrder";
import type { KeyKind, Keys } from "./useKeys";

/** KeyOption is one choice of a key picker: a key from the key list, or a fixed field the caller offers. */
export type KeyOption = { kind: KeyKind; key: string } | { kind: "field"; key: string; label: string };

/** KeySection is one labelled group of a key picker's choices. */
export type KeySection = { label: string; items: KeyOption[] };

/** SKELETON_ROWS is how many placeholder rows stand in for the keys while they are read. */
const SKELETON_ROWS = 8;

/** optionID names a choice uniquely across its kinds. */
function optionID(option: KeyOption) {
  return `${option.kind}:${option.key}`;
}

function optionLabel(option: KeyOption) {
  return option.kind === "field" ? option.label : option.key;
}

/**
 * keySections groups a picker's choices: the caller's fixed fields, then Tags in the key list's
 * order, then Attributes by how many paths carry them, most first.
 * Keys the caller already uses (`include`), such as a column or a filter from another scope, are
 * listed even when the key list lacks them, so they can be cleared; keys reserved for display
 * settings never are.
 */
function keySections(keys: Keys, fields: KeySection[] = [], include: Field[] = [], labels: Partial<Record<KeyKind, string>> = {}): KeySection[] {
  const extra = (kind: KeyKind) => include.filter((item) => item.kind === kind).map((item) => item.key);
  const tags = [...new Set([...keys.tags.map((entry) => entry.key), ...extra("tag")])].filter((key) => !isReservedKey(key));
  const attributes = [...new Set([...[...keys.attributes].sort(byCount).map((entry) => entry.key), ...extra("attribute")])].filter((key) => !isReservedKey(key));
  return [
    ...fields,
    { label: labels.tag ?? "Tags", items: tags.map((key) => ({ kind: "tag" as const, key })) },
    { label: labels.attribute ?? "Attributes", items: attributes.map((key) => ({ kind: "attribute" as const, key })) },
  ].filter((section) => section.items.length > 0);
}

type KeyPickerProps = {
  /** Fixed choices shown first in every state, such as built-in fields, in sections of their own. */
  fields?: KeySection[];
  /** Keys to list even when the key list lacks them, such as keys already filtered on or shown. */
  include?: Field[];
  keys: Keys;
  /** Section headings other than Tags and Attributes, such as ones that say where their counts come from. */
  labels?: Partial<Record<KeyKind, string>>;
  /** The list's accessible name. */
  listLabel: string;
  onEscape?(): void;
  /** The search field's placeholder and accessible name. */
  placeholder: string;
  /** Text after a choice's name, such as how many of its values are selected. */
  trailing?(option: KeyOption): ReactNode;
} & ({ multiple?: false; onSelect(option: KeyOption): void } | { multiple: true; onValueChange(options: KeyOption[]): void; value: KeyOption[] });

/**
 * KeyPicker is the one searchable key list behind the record toolbar's pickers, laid out inside
 * the caller's popover. Its states never mix: placeholder rows while the keys are read, then the
 * keys, "Nothing matches" only once they are read, or the failure with Retry. Fixed fields stay
 * choosable in every state. With `multiple` it toggles several keys, as a Columns menu does.
 */
export function KeyPicker(props: KeyPickerProps) {
  const { fields, include, keys, labels, listLabel, onEscape, placeholder, trailing } = props;
  const sections = keySections(keys, fields, include, labels);
  const selected = props.multiple ? new Set(props.value.map(optionID)) : undefined;

  // Enter takes the first match once something is typed; with nothing typed nothing is taken.
  const shared = {
    autoHighlight: true,
    inline: true,
    open: true,
    items: sections,
    itemToStringLabel: optionLabel,
    isItemEqualToValue: (left: KeyOption, right: KeyOption) => optionID(left) === optionID(right),
  };
  const body = <>
    <Combobox.Input aria-label={placeholder} placeholder={placeholder} className="filter-search" ref={focusOnMount} onKeyDown={(event) => { if (event.key === "Escape") onEscape?.(); }} />
    <div className="key-picker-scroll filter-options">
      <Combobox.List aria-label={listLabel}>{(section: KeySection) => <Combobox.Group key={section.label} items={section.items} className="filter-group">
        <Combobox.GroupLabel className="filter-group-label">{section.label}</Combobox.GroupLabel>
        <Combobox.Collection>{(option: KeyOption) => <Combobox.Item key={optionID(option)} value={option} className="filter-option">
          <span>{optionLabel(option)}</span>
          {trailing && <span className="filter-trailing">{trailing(option)}</span>}
          {selected && <span className="filter-check" aria-hidden>{selected.has(optionID(option)) && <Check size={16} />}</span>}
        </Combobox.Item>}</Combobox.Collection>
      </Combobox.Group>}</Combobox.List>
      {keys.status === "pending" && <div aria-hidden className="key-picker-loading filter-group"><div className="filter-group-label">Tags</div>{Array.from({ length: SKELETON_ROWS }, (_, index) => <div key={index} className="filter-option"><Skeleton className="h-3" style={{ width: `${40 + (index * 23) % 45}%` }} /></div>)}</div>}
      <Combobox.Empty className="filter-note">{keys.status === "success" ? "Nothing matches" : null}</Combobox.Empty>
    </div>
    <Combobox.Status className="visually-hidden">{keys.status === "pending" ? "Loading keys…" : null}</Combobox.Status>
    {keys.status === "error" && <p role="alert" className="filter-note">Keys could not be loaded. <Button size="sm" variant="ghost" onClick={keys.retry}>Retry</Button></p>}
  </>;

  return props.multiple
    ? <Combobox.Root<KeyOption, true> {...shared} multiple value={props.value} onValueChange={props.onValueChange}>{body}</Combobox.Root>
    : <Combobox.Root<KeyOption> {...shared} value={null} onValueChange={(option) => { if (option) props.onSelect(option); }}>{body}</Combobox.Root>;
}
