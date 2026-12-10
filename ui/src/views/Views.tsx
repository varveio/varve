import { Dialog } from "@base-ui/react/dialog";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useRouter } from "@tanstack/react-router";
import { Bookmark, BookmarkPlus, ChevronDown } from "lucide-react";
import { Fragment, useRef, useState } from "react";
import { updatePath } from "../api/v1/paths";
import { ownError } from "../api/v1/request";
import { LocationLink } from "../components/LocationLink";
import { Button } from "../components/ui/button";
import { DropdownMenu, DropdownMenuContent, DropdownMenuGroup, DropdownMenuItem, DropdownMenuLabel, DropdownMenuSeparator, DropdownMenuSub, DropdownMenuSubContent, DropdownMenuSubTrigger, DropdownMenuTrigger } from "../components/ui/dropdown-menu";
import { Input } from "../components/ui/input";
import { BELOW_TRIGGER } from "../components/ui/popover";
import { Notice } from "../components/ui/region";
import { Textarea } from "../components/ui/textarea";
import { useFirstLine } from "../lib/useFirstLine";
import { parseRecordSearch, parseSearch, recordHref, type RecordSearch } from "../navigation";
import { applyPathWrite } from "../paths/pathMetadataCache";
import { type SavedView, VIEW_PREFIX, VIEW_QUERY_MAX, viewAttribute, viewSlug, viewSummary } from "./model";

/** viewHref opens a saved view on its storage's root page, `base`. */
function viewHref(base: string, view: SavedView) {
  return recordHref(parseRecordSearch(parseSearch(view.query)), base);
}

/** openedView is the saved view the address shows: the first whose query spells the same search. */
export function openedView(views: SavedView[], search: RecordSearch): SavedView | undefined {
  const shown = recordHref(search, "");
  return views.find((view) => viewHref("", view) === shown);
}

/**
 * OpenedView names the saved view the page shows and says its note, on one quiet line above the
 * list: the note is what its author wrote for whoever opens it, and it is shown nowhere else in full.
 */
export function OpenedView({ view }: { view: SavedView }) {
  return <p className="opened-view" data-testid="opened-view" title={view.note}>
    <span className="opened-view-label">Saved view</span> · <span className="opened-view-title">{view.title}</span>
    {view.note && <span className="opened-view-note"> · {view.note}</span>}
  </p>;
}

/** Saving is what the dialog is open for: a new view of `query`, or editing `view`. */
type Saving = { query: string; view?: SavedView };

/**
 * ViewsMenu opens the storage's saved views, each with its note as its hover, and, with
 * `canSave`, saves the view on screen and edits or removes a saved view. It sits at the end of the
 * location's tab row on every tab; without `canSave` and with no saved view it is absent. A new
 * view's slug avoids `taken`, every `ui.view.` key on the root, so saving never overwrites one.
 */
export function ViewsMenu({ base, canSave, query, registered, storageID, taken, views }: { base: string; canSave: boolean; query: string; registered?: boolean; storageID: string; taken: string[]; views: SavedView[] }) {
  const [saving, setSaving] = useState<Saving>();
  const router = useRouter();
  if (!canSave && views.length === 0) return null;

  return <>
    <DropdownMenu>
      <DropdownMenuTrigger render={<Button aria-label={views.length ? `Views, ${views.length} saved` : "Views"} className="filter-select-trigger" variant="ghost" />}>
        <Bookmark aria-hidden />Views<ChevronDown aria-hidden />
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" aria-label="Views" className="views-menu" collisionAvoidance={BELOW_TRIGGER}>
        {views.length > 0 && <DropdownMenuGroup>
          <DropdownMenuLabel>Saved on this storage</DropdownMenuLabel>
          {views.map((view) => <DropdownMenuItem key={view.slug} onClick={() => void router.navigate({ href: viewHref(base, view) })} title={view.note}>{view.title}</DropdownMenuItem>)}
        </DropdownMenuGroup>}
        {canSave && views.length > 0 && <DropdownMenuSeparator />}
        {canSave && <DropdownMenuItem onClick={() => setSaving({ query })}><BookmarkPlus aria-hidden />Save this view…</DropdownMenuItem>}
        {canSave && views.length > 0 && <DropdownMenuSub>
          <DropdownMenuSubTrigger>Edit or remove</DropdownMenuSubTrigger>
          <DropdownMenuSubContent aria-label="Edit or remove">
            {views.map((view) => <DropdownMenuItem key={view.slug} onClick={() => setSaving({ query: view.query, view })}>{view.title}</DropdownMenuItem>)}
          </DropdownMenuSubContent>
        </DropdownMenuSub>}
      </DropdownMenuContent>
    </DropdownMenu>
    {saving && <SaveViewDialog key={saving.view?.slug ?? "new"} onClose={() => setSaving(undefined)} saving={saving} registered={registered} storageID={storageID} taken={taken} />}
  </>;
}

/**
 * SaveViewDialog names a view and saves it on the storage's root path (`ui.view.<slug>`), where
 * everyone who opens the storage sees it; editing a view can also remove it. A root that is not registered
 * has nowhere to keep a view, and the dialog says so and writes nothing.
 */
function SaveViewDialog({ onClose, saving, registered, storageID, taken }: { onClose(): void; saving: Saving; registered?: boolean; storageID: string; taken: string[] }) {
  const queryClient = useQueryClient();
  const editing = saving.view;
  const [title, setTitle] = useState(editing?.title ?? "");
  const [note, setNote] = useState(editing?.note ?? "");
  const tooLong = new Blob([saving.query]).size > VIEW_QUERY_MAX;
  const [removing, setRemoving] = useState(false);
  const write = useMutation({
    mutationFn: (attributes: Record<string, string | null>) => updatePath(storageID, "", { attributes }),
    onMutate: (attributes) => setRemoving(Object.values(attributes).every((value) => value === null)),
    onSuccess: (result) => {
      void applyPathWrite(queryClient, storageID, result);
      onClose();
    },
  });

  function save() {
    // An edit keeps the view's place among the others, and its question and answer.
    const view: SavedView = { slug: editing?.slug ?? viewSlug(title, taken), title: title.trim(), note: note.trim() || undefined, order: editing?.order, query: saving.query, question: editing?.question, answer: editing?.answer };
    write.mutate(viewAttribute(view));
  }

  return <Dialog.Root open onOpenChange={(open) => { if (!open) onClose(); }}>
    <Dialog.Portal>
      <Dialog.Backdrop className="fixed inset-0 z-50 bg-black/10" />
      <Dialog.Popup className="view-dialog">
        <Dialog.Title className="view-dialog-title">{editing ? "Edit saved view" : "Save this view"}</Dialog.Title>
        {registered === false
          ? <Dialog.Description>Saved views are kept on the storage's root path, which is not registered yet. Register the root, for example with <code>varve register</code> and the storage's address, then save views here.</Dialog.Description>
          : <form className="view-dialog-form" onSubmit={(event) => { event.preventDefault(); save(); }}>
            <Dialog.Description>Everyone who opens this storage sees its saved views above its listing and in Views.</Dialog.Description>
            <label className="view-dialog-field">Title<Input autoFocus maxLength={80} onChange={(event) => setTitle(event.target.value)} required value={title} /></label>
            <label className="view-dialog-field"><span>Note <span className="secondary">(optional)</span></span><Textarea maxLength={280} onChange={(event) => setNote(event.target.value)} rows={2} value={note} /></label>
            <dl aria-label="What the view shows" className="view-dialog-summary" title={saving.query}>{viewSummary(saving.query).map(([label, value]) => <Fragment key={label}><dt>{label}</dt><dd>{value}</dd></Fragment>)}</dl>
            {tooLong && <Notice kind="error">This view's address is longer than {VIEW_QUERY_MAX.toLocaleString()} bytes; remove some filters or columns to save it.</Notice>}
            {ownError(write.error) && <Notice kind="error">The view could not be {removing ? "removed" : "saved"}: {write.error!.message}</Notice>}
            <div className="view-dialog-actions">
              {editing && <Button className="mr-auto" disabled={write.isPending} onClick={() => write.mutate({ [`${VIEW_PREFIX}${editing.slug}`]: null })} type="button" variant="ghost">Remove</Button>}
              <Dialog.Close render={<Button type="button" variant="ghost" />}>Cancel</Dialog.Close>
              <Button disabled={registered !== true || !title.trim() || tooLong || write.isPending} type="submit">Save</Button>
            </div>
          </form>}
        {registered === false && <div className="view-dialog-actions"><Dialog.Close render={<Button type="button" />}>Close</Dialog.Close></div>}
      </Dialog.Popup>
    </Dialog.Portal>
  </Dialog.Root>;
}

/**
 * ViewsStrip is the storage's saved views on one line above its registered paths, a card each,
 * the note in its title. The cards that do not fit fold into `+N`, which lists them. The view
 * the address shows (`opened`) is marked as the current one.
 */
export function ViewsStrip({ base, opened, views }: { base: string; opened?: SavedView; views: SavedView[] }) {
  const line = useRef<HTMLDivElement>(null);
  const visible = useFirstLine(line, views.length, views.map((view) => view.slug).join("\u0000"));
  const router = useRouter();
  const hidden = views.slice(visible);

  return <section aria-label="Saved views" className="views-strip" data-testid="views-strip">
    <span className="views-strip-label">Saved views</span>
    <div className="views-strip-cards" ref={line}>
      {views.map((view, index) => <LocationLink aria-current={view.slug === opened?.slug ? "true" : undefined} className="view-card" href={viewHref(base, view)} inert={index >= visible || undefined} key={view.slug} title={[view.title, view.note].filter(Boolean).join("\n")}>{view.title}</LocationLink>)}
    </div>
    {hidden.length > 0 && <DropdownMenu>
      <DropdownMenuTrigger render={<Button aria-label={`${hidden.length} more views`} size="sm" variant="ghost" />}>+{hidden.length}</DropdownMenuTrigger>
      <DropdownMenuContent align="end" aria-label="More views" className="views-menu" collisionAvoidance={BELOW_TRIGGER}>
        {hidden.map((view) => <DropdownMenuItem key={view.slug} onClick={() => void router.navigate({ href: viewHref(base, view) })} title={view.note}>{view.title}</DropdownMenuItem>)}
      </DropdownMenuContent>
    </DropdownMenu>}
  </section>;
}
