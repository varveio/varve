import { ValueLink } from "../attributes/AttributeValue";
import { factLabel, formatAttribute, useLinkResolver } from "../attributes/format";
import { isReservedKey } from "../record/keyOrder";
import { useStorageDisplay } from "../views/model";

/** LONG_VALUE is the length past which a value is the one that gives way: it is cut, at its end, before the row wraps. */
const LONG_VALUE = 24;

/** factWords reads a key as a fact's label: its leaf without a unit suffix, in words; one of the `error.` namespace keeps that word, which says what its leaf is of. */
export function factWords(key: string) {
  const words = factLabel(key).replaceAll(/[-_]/g, " ");
  return key.startsWith("error.") ? `error ${words}` : words;
}

/**
 * FactsLine is a registered path's key facts, a row of small labeled values that closes its
 * header under its figures. One rule: the keys the storage's owner lists in
 * `ui.header-attributes`, on the storage's root, that this path carries, in that order, the first
 * `limit` of them, each under its label, the key read as words, with its value as the record
 * formats it. A key the path lacks is skipped; a value that names a place is left to the related
 * paths, which show it; with no such key, or no setting, there is no row. A value whose label
 * already names its unit, as "cpu hours" does, is written without it. Each fact's hover names its
 * attribute key and its whole value. A key of the `error.` namespace is marked as one, as a
 * related path's is; nothing else is colored.
 */
export function FactsLine({ attributes, limit, storageID }: { attributes?: Record<string, unknown> | null; limit?: number; storageID: string }) {
  const { headerAttributes } = useStorageDisplay(storageID);
  const links = useLinkResolver(storageID);
  const facts = (headerAttributes ?? []).flatMap((key) => {
    if (isReservedKey(key) || attributes?.[key] === undefined || attributes[key] === null) return [];
    const value = formatAttribute(key, attributes[key], links);
    return value.href && !value.external ? [] : [{ key, value }];
  }).slice(0, limit);
  if (facts.length === 0) return null;

  return <dl aria-label="Key facts" className="facts-row">
    {facts.map(({ key, value }) => {
      const label = factWords(key);
      const text = /\bhours\b/.test(label) ? value.text.replace(/ h$/, "") : value.text;
      return <div className="fact" data-kind={key.startsWith("error.") ? "error" : undefined} data-long={text.length > LONG_VALUE || undefined} key={key} title={`${key}: ${value.title ?? value.text}`}>
        <dt>{label}</dt>
        <dd>{value.href ? <ValueLink value={{ ...value, text }} /> : text}</dd>
      </div>;
    })}
  </dl>;
}
