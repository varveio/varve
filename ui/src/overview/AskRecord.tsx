import { queryOptions, useQuery } from "@tanstack/react-query";
import { useRouter } from "@tanstack/react-router";
import { ChevronDown, ChevronRight } from "lucide-react";
import { Fragment, type ReactNode } from "react";
import { queryPaths, type PathQueryResult } from "../api/v1/query";
import { ValueLink } from "../attributes/AttributeValue";
import { factLabel, formatAttribute, type LinkResolver, useLinkResolver } from "../attributes/format";
import { LocationLink } from "../components/LocationLink";
import { CopySelector, pathSelector, SizeText } from "../components/PathRowParts";
import { Skeleton } from "../components/ui/skeleton";
import type { StorageResource } from "../explorer/StorageExplorer";
import { type RecordSearch, recordHref, resourceHref } from "../navigation";
import { formatBytes } from "../paths/metrics";
import { type Field, keyLeaf } from "../record/fields";
import { drilled, measureText, measureValue, type Measure, type PathGroup } from "../record/group";
import { rowDisplaySize, rowFields, type RecordFilters } from "../record/model";
import { recordKeys } from "../record/reads";
import { sortKey, sortOn } from "../record/sort";
import { linkAddress, rowAddress } from "../storage/addresses";
import { type PinnedView, useStorageDisplay } from "../views/model";
import { ASK_VIEWS, type Asked, answerQuery, findCommand, readView, viewSearch } from "./ask";
import { micros } from "./cost";
import { navigateTo } from "./filters";

type Kind = "filesystem" | "bucket";

/** NONE is the `ask` of an address with every question closed. */
const NONE = "-";

/** LIST_COLUMNS is the most key columns a list's answer shows beside the path and its size. */
const LIST_COLUMNS = 4;

/** answerRead reads one question's answer, kept with the record's reads, which a path write marks stale. */
function answerRead(scope: RecordFilters, asked: Asked | undefined, onDisk: boolean) {
  const query = asked ? answerQuery(scope, asked, onDisk) : null;
  return queryOptions({
    queryKey: [...recordKeys.all, "answer", query] as const,
    queryFn: ({ signal }): Promise<PathQueryResult> => query ? queryPaths(query, signal) : Promise.resolve({ items: [], total: 0, next_cursor: null, groups: {} }),
    staleTime: 60_000,
  });
}

/** shortName is a path under the location as an answer names it: its folders above, and its own name. */
function shortName(path: string, scope: string): [parent: string, name: string] {
  const relative = path.startsWith(scope) ? path.slice(scope.length) : path;
  const end = relative.endsWith("/") ? relative.length - 1 : relative.length;
  const cut = relative.lastIndexOf("/", end - 1) + 1;
  return [relative.slice(0, cut), relative.slice(cut)];
}

/**
 * listColumns are the key columns a list's answer shows: the view's, then the key it is ordered by
 * where none of them is it, at most LIST_COLUMNS. A column whose values lead somewhere (`leads`),
 * as a work directory's do, comes first, and the key the list is ordered by is always among them.
 */
function listColumns(asked: Extract<Asked, { kind: "list" }>, leads: (column: Field) => boolean): Field[] {
  const on = asked.sort ? sortOn(asked.sort.field) : "builtin";
  const sorted: Field | undefined = asked.sort && on !== "builtin" ? { kind: on, key: sortKey(asked.sort.field) } : undefined;
  const same = (column: Field) => sorted !== undefined && column.kind === sorted.kind && column.key === sorted.key;
  const all = sorted && !asked.columns.some(same) ? [...asked.columns, sorted] : asked.columns;
  const columns = [...all.filter(leads), ...all.filter((column) => !leads(column))];
  return columns.length <= LIST_COLUMNS || !sorted ? columns.slice(0, LIST_COLUMNS) : [...columns.filter((column) => !same(column)).slice(0, LIST_COLUMNS - 1), sorted];
}

type Item = PathQueryResult["items"][number];

/** cellValue is a path's value in a key column: a tag's effective value, or an attribute as its key reads. */
function Cell({ column, item, links }: { column: Field; item: Item; links: LinkResolver }) {
  if (column.kind === "tag") return <>{item.effective_tags[column.key]?.value ?? <span className="dim">—</span>}</>;
  const value = formatAttribute(column.key, item.attributes?.[column.key], links);
  return <span title={value.title ?? value.text}><ValueLink value={value} /></span>;
}

/**
 * ListAnswer is a list's answer: its first paths in the view's order, each opening its own page,
 * with its description's first line, the view's key columns and its size.
 */
function ListAnswer({ answer, asked, kind, links, resource, scope }: { answer: PathQueryResult; asked: Extract<Asked, { kind: "list" }>; kind: Kind; links: LinkResolver; resource: StorageResource; scope: string }) {
  const columns = listColumns(asked, (column) => column.kind === "attribute" && answer.items.some((item) => formatAttribute(column.key, item.attributes?.[column.key], links).href !== undefined));
  // A column of numbers reads from the right, as its heading does; one of text from the left.
  const numeric = (column: Field) => column.kind === "attribute" && answer.items.some((item) => formatAttribute(column.key, item.attributes?.[column.key]).numeric);

  return <div className="ask-scroll">
    <table className="ask-table" data-columns={columns.length}>
      <thead>
        <tr>
          <th scope="col">Path</th>
          {columns.map((column) => <th className={numeric(column) ? "ask-number" : undefined} key={`${column.kind}:${column.key}`} scope="col" title={column.key}>{column.kind === "attribute" ? factLabel(column.key) : keyLeaf(column.key)}</th>)}
          <th className="ask-number" scope="col">Size</th>
        </tr>
      </thead>
      <tbody>
        {answer.items.map((item) => {
          const [parent, name] = shortName(item.path, scope);
          const size = rowDisplaySize(rowFields(item));
          return <tr key={item.path}>
            <td className="ask-path">
              <LocationLink className="ask-path-link" href={resourceHref(kind, linkAddress(resource, item.path), item.path)} title={item.path}><span className="ask-parent">{parent}</span><span>{name}</span></LocationLink>
              {item.description && <small title={item.description}>{item.description}</small>}
            </td>
            {columns.map((column) => <td className={numeric(column) ? "ask-number" : undefined} key={`${column.kind}:${column.key}`}><Cell column={column} item={item} links={links} /></td>)}
            <td className="ask-number">{size === null ? <span className="dim">—</span> : <SizeText value={formatBytes(size)} />}</td>
          </tr>;
        })}
      </tbody>
    </table>
  </div>;
}

/** groupFigures are the columns of a grouping's answer, as `varve find --group-by` prints them. */
const GROUP_FIGURES: [string, Measure][] = [["Paths", { kind: "paths" }], ["Files", { kind: "files" }], ["Size", { kind: "size" }], ["Est. / month", { kind: "cost" }]];

/**
 * GroupAnswer is a grouping's answer: the leading values of its key, each opening the paths that
 * have it, with a bar of the figure the view orders by against the largest shown, and the figures
 * the command prints. The paths with no value are a row of their own.
 */
function GroupAnswer({ asked, base, group, kind }: { asked: Extract<Asked, { kind: "group" }>; base: string; group: PathGroup; kind: Kind }) {
  const basis = kind === "filesystem" ? "allocated" : "length";
  const measure: Measure = { kind: asked.order };
  const largest = Math.max(...group.values.map((value) => measureValue(value, measure, basis) ?? 0), 0);
  const priced = group.values.some((value) => micros(value.estimated_storage_cost) !== undefined);
  // An amount under a dollar is said so, as the command says it, never rounded to nothing.
  const under = (value: PathGroup["values"][number]) => { const amount = measureValue(value, { kind: "cost" }, basis); return amount !== null && amount > 0 && amount < 1; };
  const figures = GROUP_FIGURES.filter(([, figure]) => figure.kind !== "cost" || priced);

  return <div className="ask-scroll">
    <table className="ask-table ask-groups">
      <thead>
        <tr>
          <th scope="col" title={asked.key}>{keyLeaf(asked.key)}</th>
          <th aria-hidden className="ask-bar" />
          {figures.map(([label]) => <th className="ask-number" key={label} scope="col">{label}</th>)}
        </tr>
      </thead>
      <tbody>
        {group.values.map((value) => {
          const amount = measureValue(value, measure, basis);
          return <tr key={value.value ?? "\u0000"}>
            <td><LocationLink href={recordHref({ ...drilled(asked.search, [[asked.key, value.value]]), view: "paths" }, base)}>{value.value ?? "No value"}</LocationLink></td>
            <td aria-hidden className="ask-bar"><span className="overview-track">{amount !== null && amount > 0 && <span className="overview-fill" data-tone={value.value === null ? "muted" : undefined} style={{ width: `${Math.min(100, (amount / (largest || 1)) * 100)}%` }} />}</span></td>
            {figures.map(([label, figure]) => <td className="ask-number" key={label}>{figure.kind === "size" ? <SizeText value={measureText(value, figure, basis)} /> : figure.kind === "cost" && under(value) ? "<$1" : measureText(value, figure, basis)}</td>)}
          </tr>;
        })}
      </tbody>
    </table>
  </div>;
}

/** countText is how many of a thing: `1 path`, `499 paths`. */
function countText(count: number, one: string, many: string) {
  return `${count.toLocaleString()} ${count === 1 ? one : many}`;
}

/**
 * computedLine is a read answer in one line: for a list how many paths match and the first of
 * them, for a grouping its two leading values and how many more there are.
 */
function computedLine(asked: Asked, answer: PathQueryResult, kind: Kind, scope: string): ReactNode {
  if (asked.kind === "list") {
    if (answer.total === 0) return "No registered path here matches";
    const first = answer.items[0];
    const size = first && rowDisplaySize(rowFields(first));
    const largest = asked.sort?.field === "size" && asked.sort.dir === "desc" && first && size !== null;
    return <><b>{countText(answer.total, "registered path", "registered paths")}</b>{largest && <> · the largest {shortName(first.path, scope).join("")}, {formatBytes(size)}</>}</>;
  }

  const group = answer.groups?.[asked.key];
  if (!group || group.values.length === 0) return "No registered path here matches";
  const basis = kind === "filesystem" ? "allocated" : "length";
  const text = (index: number) => `${group.values[index].value ?? "no value"} ${measureText(group.values[index], { kind: asked.order }, basis)}${asked.order === "paths" ? " paths" : asked.order === "files" ? " files" : ""}`;
  const more = group.total_values - Math.min(2, group.values.length);
  return <><b>{text(0)}</b>{group.values.length > 1 && <> · {text(1)}</>}{more > 0 && <> · {more.toLocaleString()} more</>}</>;
}

/** AnswerSkeleton holds an answer's place while it is read. */
function AnswerSkeleton() {
  return <div aria-label="Reading the answer" className="ask-skeleton" role="status">
    {[0, 1, 2, 3, 4].map((line) => <Skeleton className="ask-skeleton-line" key={line} />)}
  </div>;
}

/**
 * Question is one pinned view as a question: its title, or its `question`, with one line of
 * answer, and under it once open the answer itself, the command that prints the same, and a link
 * to all of it in Registered paths. Only an open question reads; a closed one says the line its
 * view stores, `answer` at the storage's root, or what was read before, or its note. A view whose
 * address is not understood has no answer here, and says so.
 */
function Question({ base, kind, links, onToggle, open, relativePath, resource, view }: { base: string; kind: Kind; links: LinkResolver; onToggle(): void; open: boolean; relativePath: string; resource: StorageResource; view: PinnedView }) {
  const asked = readView(view.query);
  const scope: RecordFilters = { pathPrefix: relativePath, storageIDs: [resource.id] };
  const read = useQuery({ ...answerRead(scope, asked, kind === "filesystem"), enabled: open && asked !== undefined });
  const answer = asked && read.data;
  const all = recordHref(viewSearch(view.query), base);
  const command = asked && findCommand(pathSelector(kind, rowAddress(resource, relativePath), relativePath, resource.id), asked);
  const line = (relativePath === "" ? view.answer : undefined) ?? (asked && answer ? computedLine(asked, answer, kind, relativePath) : view.note);
  const group = asked?.kind === "group" ? answer?.groups?.[asked.key] : undefined;
  const count = asked?.kind === "list" ? answer?.total : group?.total_values;
  const id = `ask-${view.slug}`;
  const titled = (view.question ?? view.title) !== view.title;

  return <li className="ask-row" data-open={open || undefined}>
    <h3 className="ask-head">
      <button aria-controls={open ? id : undefined} aria-expanded={open} className="ask-toggle" onClick={onToggle} type="button">
        {open ? <ChevronDown aria-hidden /> : <ChevronRight aria-hidden />}
        <span className="ask-question">{view.question ?? view.title}</span>
        {line && <span className="ask-line">{line}</span>}
      </button>
    </h3>
    {open && <div className="ask-body" id={id}>
      {!asked && <p className="ask-note">{view.note ? `${view.note} ` : ""}This view is stored in a form this page does not read, so its answer is not shown here.</p>}
      {asked && read.isPending && <AnswerSkeleton />}
      {asked && read.isError && <p className="ask-note" role="alert">The answer could not be read: {read.error.message}</p>}
      {asked?.kind === "list" && answer && (answer.items.length > 0
        ? <ListAnswer answer={answer} asked={asked} kind={kind} links={links} resource={resource} scope={relativePath} />
        : <p className="ask-note">No registered path here matches.</p>)}
      {asked?.kind === "group" && answer && (group && group.values.length > 0
        ? <GroupAnswer asked={asked} base={base} group={group} kind={kind} />
        : <p className="ask-note">No registered path here matches.</p>)}
      {command && <div className="ask-command">
        <code title={command}><span aria-hidden className="inside-prompt">$ </span>{command}</code>
        <CopySelector label="Copy command" value={command} />
      </div>}
      <div className="ask-foot">
        <LocationLink href={all}>{count !== undefined && count > 0
          ? asked?.kind === "group" ? `Open all ${countText(count, "value", "values")} in Registered paths →` : `Open all ${count.toLocaleString()} in Registered paths →`
          : asked ? "Open in Registered paths →" : "Open the view →"}</LocationLink>
        {asked?.kind === "group" && asked.search.across && <span className="ask-source">The view also splits by {keyLeaf(asked.search.across.slice(2))}; that shows once opened.</span>}
        <span className="ask-source">
          {group && group.values.some((value) => value.truncated_count > 0) && "≥ marks a figure some paths are not counted in · "}
          {titled ? `saved view “${view.title}”` : view.note}
        </span>
      </div>
    </div>}
  </li>;
}

/**
 * AskRecord leads a location's Overview with its storage's pinned views, each as a question in
 * the views' order, answered of the registered paths inside the location: the first ASK_VIEWS of
 * them, the rest behind a link to Registered paths, which lists every view. One question is open
 * at a time, the first unless the address names another in `ask` or none with `-`; pressing a
 * question opens it or closes it and writes that to the address, so a link opens the question it
 * shows. It is absent where the storage pins no view.
 */
export function AskRecord({ base, kind, relativePath, resource, search }: { base: string; kind: Kind; relativePath: string; resource: StorageResource; search: RecordSearch }) {
  const pinned = useStorageDisplay(resource.id).views;
  const links = useLinkResolver(resource.id);
  const router = useRouter();
  if (pinned.length === 0) return null;

  const views = pinned.slice(0, ASK_VIEWS);
  const more = pinned.length - views.length;
  const first = views[0].slug;
  const opened = search.ask === NONE ? undefined : views.find((view) => view.slug === search.ask)?.slug ?? first;
  const toggle = (slug: string) => navigateTo(router, recordHref({ ...search, ask: slug === opened ? NONE : slug === first ? undefined : slug, view: "overview" }, base), true);

  return <section aria-label="Ask this record" className="ask">
    <div className="overview-heading">
      <h2>Ask this record</h2>
      <span className="overview-heading-note">Each answer comes from the record, and from the same command in your terminal</span>
      <LocationLink className="overview-heading-end" href={recordHref({ inventory: search.inventory, view: "paths" }, base)}>Ask your own in Registered paths →</LocationLink>
    </div>
    <ul className="ask-list panel">
      {views.map((view) => <Fragment key={view.slug}>
        <Question base={base} kind={kind} links={links} onToggle={() => toggle(view.slug)} open={view.slug === opened} relativePath={relativePath} resource={resource} view={view} />
      </Fragment>)}
    </ul>
    {more > 0 && <p className="ask-more">+ {more.toLocaleString()} more pinned {more === 1 ? "view" : "views"} · <LocationLink href={recordHref({ inventory: search.inventory, view: "paths" }, base)}>open Registered paths</LocationLink> to see every view</p>}
  </section>;
}
