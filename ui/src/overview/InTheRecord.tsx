import { useQuery } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { LocationLink } from "../components/LocationLink";
import type { RecordSearch } from "../navigation";
import { tagField } from "../record/query";
import { scopeCountQuery } from "../record/reads";
import { Panel } from "./charts";
import { useStorageDisplay } from "../views/model";
import { useTagGroups } from "./TagsPanel";
import { shareLabel } from "../paths/metrics";

/** EMPTY_KEYS is how many keys of the key order Tags with no value names. */
const EMPTY_KEYS = 3;

/** RecordPart is one titled part of In the record. */
export function RecordPart({ children, title }: { children: ReactNode; title: string }) {
  return <section aria-label={title} className="overview-part">
    <h3 className="overview-part-title">{title}</h3>
    {children}
  </section>;
}

/**
 * InTheRecord says what the record holds here, from the reads the page already makes: how many
 * paths are registered, the parts it is given (`children`), and, for the first keys of the key
 * order, the share of the registered paths with no value, each opening Registered paths with
 * `-KEY:*`. `paths` builds a link to this location's Registered paths; `location` is false
 * across several storages, as on a machine's Overview, whose key order features none.
 */
export function InTheRecord({ children, location, path, paths, storageIDs }: { children: ReactNode; location: boolean; path: string; paths(state: RecordSearch): string; storageIDs: string[] }) {
  const count = useQuery(scopeCountQuery({ pathPrefix: path, storageIDs })).data;
  const { featuredTags } = useStorageDisplay(location ? storageIDs[0] : undefined);
  const { groups } = useTagGroups(storageIDs, path, location, featuredTags);
  const empty = (groups ?? []).filter(({ group }) => group.total_values > 0).slice(0, EMPTY_KEYS).map(({ group, key }) => {
    const none = group.values.find((value) => value.value === null)?.path_count ?? 0;
    const complete = group.values.length === group.total_values;
    const all = complete ? group.values.reduce((sum, value) => sum + value.path_count, 0) : count;
    return { key, share: none === 0 && !complete ? undefined : shareLabel(none, all ?? null) };
  });
  const link = count !== undefined && <LocationLink className="overview-link" href={paths({})}>
    {`${count.toLocaleString()} registered path${count === 1 ? "" : "s"}`}
  </LocationLink>;

  return <Panel control={link} id="overview-record" span={12} testID="in-the-record" title="In the record">
    {children}
    {empty.length > 0 && <RecordPart title="Tags with no value">
      <ul className="overview-record-tags">
        {empty.map(({ key, share }) => <li key={key}>
          <LocationLink className="overview-link" href={paths({ q: `-${tagField(key)}:*` })}>{key}</LocationLink>
          {share === undefined ? " · share of registered paths with no value not known" : ` · ${share} of registered paths have no value`}
        </li>)}
      </ul>
    </RecordPart>}
  </Panel>;
}
