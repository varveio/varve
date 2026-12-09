import { Dialog } from "@base-ui/react/dialog";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useRouter } from "@tanstack/react-router";
import { Bookmark, ChevronDown, Pin } from "lucide-react";
import { Fragment, useRef, useState } from "react";
import { updatePath } from "../api/v1/paths";
import { LocationLink } from "../components/LocationLink";
import { Button } from "../components/ui/button";
import { DropdownMenu, DropdownMenuContent, DropdownMenuGroup, DropdownMenuItem, DropdownMenuLabel, DropdownMenuSeparator, DropdownMenuSub, DropdownMenuSubContent, DropdownMenuSubTrigger, DropdownMenuTrigger } from "../components/ui/dropdown-menu";
import { Input } from "../components/ui/input";
import { BELOW_TRIGGER } from "../components/ui/popover";
import { Notice } from "../components/ui/region";
import { Textarea } from "../components/ui/textarea";
import { useFirstLine } from "../lib/useFirstLine";
import { parseRecordSearch, parseSearch, recordHref } from "../navigation";
import { applyPathWrite } from "../paths/pathMetadataCache";
import { type PinnedView, VIEW_PREFIX, VIEW_QUERY_MAX, viewAttribute, viewSlug, viewSummary } from "./model";

/** viewHref opens a pinned view on its storage's root page, `base`. */
function viewHref(base: string, view: PinnedView) {
  return recordHref(parseRecordSearch(parseSearch(view.query)), base);
}

/** Pinning is what the Pin dialog is open for: a new view of `query`, or editing `view`. */
type Pinning = { query: string; view?: PinnedView };

/**
 * ViewsMenu opens the storage's pinned views and, with `canPin`, pins the view on screen and edits
 * or unpins a view. It sits at the end of the location's tab row on every tab; without `canPin`
 * and with no view pinned it is absent. A new view's slug avoids `taken`, every `ui.view.` key on
 * the root, so pinning never overwrites one.
 */
export function ViewsMenu({ base, canPin, query, registered, storageID, taken, views }: { base: string; canPin: boolean; query: string; registered?: boolean; storageID: string; taken: string[]; views: PinnedView[] }) {
  const [pinning, setPinning] = useState<Pinning>();
  const router = useRouter();
  if (!canPin && views.length === 0) return null;

  return <>
    <DropdownMenu>
      <DropdownMenuTrigger render={<Button aria-label={views.length ? `Views, ${views.length} pinned` : "Views"} className="filter-select-trigger" variant="ghost" />}>
        <Bookmark aria-hidden />Views<ChevronDown aria-hidden />
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" aria-label="Views" className="views-menu" collisionAvoidance={BELOW_TRIGGER}>
        {views.length > 0 && <DropdownMenuGroup>
          <DropdownMenuLabel>Pinned on this storage</DropdownMenuLabel>
          {views.map((view) => <DropdownMenuItem key={view.slug} onClick={() => void router.navigate({ href: viewHref(base, view) })} title={view.note}>{view.title}</DropdownMenuItem>)}
        </DropdownMenuGroup>}
        {canPin && views.length > 0 && <DropdownMenuSeparator />}
        {canPin && <DropdownMenuItem onClick={() => setPinning({ query })}><Pin aria-hidden />Pin this view…</DropdownMenuItem>}
        {canPin && views.length > 0 && <DropdownMenuSub>
          <DropdownMenuSubTrigger>Edit or unpin</DropdownMenuSubTrigger>
          <DropdownMenuSubContent aria-label="Edit or unpin">
            {views.map((view) => <DropdownMenuItem key={view.slug} onClick={() => setPinning({ query: view.query, view })}>{view.title}</DropdownMenuItem>)}
          </DropdownMenuSubContent>
        </DropdownMenuSub>}
      </DropdownMenuContent>
    </DropdownMenu>
    {pinning && <PinDialog key={pinning.view?.slug ?? "new"} onClose={() => setPinning(undefined)} pinning={pinning} registered={registered} storageID={storageID} taken={taken} />}
  </>;
}

/**
 * PinDialog names a view and pins it on the storage's root path (`ui.view.<slug>`), where everyone
 * who opens the storage sees it; editing a view can also unpin it. A root that is not registered
 * has nowhere to keep a view, and the dialog says so and writes nothing.
 */
function PinDialog({ onClose, pinning, registered, storageID, taken }: { onClose(): void; pinning: Pinning; registered?: boolean; storageID: string; taken: string[] }) {
  const queryClient = useQueryClient();
  const editing = pinning.view;
  const [title, setTitle] = useState(editing?.title ?? "");
  const [note, setNote] = useState(editing?.note ?? "");
  const tooLong = new Blob([pinning.query]).size > VIEW_QUERY_MAX;
  const write = useMutation({
    mutationFn: (attributes: Record<string, string | null>) => updatePath(storageID, "", { attributes }),
    onSuccess: (result) => {
      void applyPathWrite(queryClient, storageID, result);
      onClose();
    },
  });

  function save() {
    // An edit keeps the view's place among the others, and its question and answer.
    const view: PinnedView = { slug: editing?.slug ?? viewSlug(title, taken), title: title.trim(), note: note.trim() || undefined, order: editing?.order, query: pinning.query, question: editing?.question, answer: editing?.answer };
    write.mutate(viewAttribute(view));
  }

  return <Dialog.Root open onOpenChange={(open) => { if (!open) onClose(); }}>
    <Dialog.Portal>
      <Dialog.Backdrop className="fixed inset-0 z-50 bg-black/10" />
      <Dialog.Popup className="pin-dialog">
        <Dialog.Title className="pin-dialog-title">{editing ? "Edit pinned view" : "Pin this view"}</Dialog.Title>
        {registered === false
          ? <Dialog.Description>Pinned views are kept on the storage's root path, which is not registered yet. Register the root, for example with <code>varve register</code> and the storage's address, then pin views here.</Dialog.Description>
          : <form className="pin-dialog-form" onSubmit={(event) => { event.preventDefault(); save(); }}>
            <Dialog.Description>Everyone who opens this storage sees its pinned views above its registered paths and in Views.</Dialog.Description>
            <label className="pin-dialog-field">Title<Input autoFocus maxLength={80} onChange={(event) => setTitle(event.target.value)} required value={title} /></label>
            <label className="pin-dialog-field"><span>Note <span className="secondary">(optional)</span></span><Textarea maxLength={280} onChange={(event) => setNote(event.target.value)} rows={2} value={note} /></label>
            <dl aria-label="What the view shows" className="pin-dialog-summary" title={pinning.query}>{viewSummary(pinning.query).map(([label, value]) => <Fragment key={label}><dt>{label}</dt><dd>{value}</dd></Fragment>)}</dl>
            {tooLong && <Notice kind="error">This view's address is longer than {VIEW_QUERY_MAX.toLocaleString()} bytes; remove some filters or columns to pin it.</Notice>}
            {write.isError && <Notice kind="error">The view could not be saved: {write.error.message}</Notice>}
            <div className="pin-dialog-actions">
              {editing && <Button className="mr-auto" disabled={write.isPending} onClick={() => write.mutate({ [`${VIEW_PREFIX}${editing.slug}`]: null })} type="button" variant="ghost">Unpin</Button>}
              <Dialog.Close render={<Button type="button" variant="ghost" />}>Cancel</Dialog.Close>
              <Button disabled={registered !== true || !title.trim() || tooLong || write.isPending} type="submit">{editing ? "Save" : "Pin"}</Button>
            </div>
          </form>}
        {registered === false && <div className="pin-dialog-actions"><Dialog.Close render={<Button type="button" />}>Close</Dialog.Close></div>}
      </Dialog.Popup>
    </Dialog.Portal>
  </Dialog.Root>;
}

/**
 * ViewsStrip is the storage's pinned views on one line above its registered paths, a card each,
 * the note in its title. The cards that do not fit fold into `+N`, which lists them.
 */
export function ViewsStrip({ base, views }: { base: string; views: PinnedView[] }) {
  const line = useRef<HTMLDivElement>(null);
  const visible = useFirstLine(line, views.length, views.map((view) => view.slug).join("\u0000"));
  const router = useRouter();
  const hidden = views.slice(visible);

  return <section aria-label="Pinned views" className="views-strip" data-testid="views-strip">
    <span className="views-strip-label">Views</span>
    <div className="views-strip-cards" ref={line}>
      {views.map((view, index) => <LocationLink className="view-card" href={viewHref(base, view)} inert={index >= visible || undefined} key={view.slug} title={[view.title, view.note].filter(Boolean).join("\n")}>{view.title}</LocationLink>)}
    </div>
    {hidden.length > 0 && <DropdownMenu>
      <DropdownMenuTrigger render={<Button aria-label={`${hidden.length} more views`} size="sm" variant="ghost" />}>+{hidden.length}</DropdownMenuTrigger>
      <DropdownMenuContent align="end" aria-label="More views" className="views-menu" collisionAvoidance={BELOW_TRIGGER}>
        {hidden.map((view) => <DropdownMenuItem key={view.slug} onClick={() => void router.navigate({ href: viewHref(base, view) })} title={view.note}>{view.title}</DropdownMenuItem>)}
      </DropdownMenuContent>
    </DropdownMenu>}
  </section>;
}
