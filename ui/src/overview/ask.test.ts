import { expect, it, vi } from "vitest";
import { MAX_GET_ADDRESS, queryPaths, setGetAddressLimitForTest } from "../api/v1/query";
import { savedViews } from "../views/model";
import { answerQuery, readView, viewSearch } from "./ask";

/** viewsFixture is a storage root's views as the record stores them: in the current form, and one in the older. */
const viewsFixture = {
  "ui.view.failed-runs": JSON.stringify({ title: "Failed runs, largest first", question: "Which runs failed and still hold the most data?", answer: "499 run folders", order: 1, query: "view=paths&q=@nextflow.latest-status:* direct:nextflow.run-outcome:failed&sort=-size&cols=t:my-core.pipeline,a:error.process" }),
  "ui.view.by-pipeline": JSON.stringify({ title: "Where the space goes", note: "Each pipeline's storage.", order: 2, query: "view=paths&group=t:my-core.pipeline&across=t:area" }),
  "ui.view.old-form": JSON.stringify({ title: "Old failed runs", note: "Stored before the query language.", order: 3, query: "view=paths&ahas=nextflow.latest-status&dt.nextflow.run-outcome=failed&sort=size-desc&cols=t:my-core.pipeline,size" }),
};

it("reads a view's question and answer beside its title and note", () => {
  const [failed, grouped] = savedViews(viewsFixture);
  expect(failed).toMatchObject({ slug: "failed-runs", question: "Which runs failed and still hold the most data?", answer: "499 run folders" });
  expect(grouped.question).toBeUndefined();
  expect(savedViews({ "ui.view.a": JSON.stringify({ title: "A", query: "", question: " ", answer: 3 }) })).toEqual([{ slug: "a", title: "A", query: "" }]);
});

it("reads a view in the current form as a list or a grouping", () => {
  const [failed, grouped] = savedViews(viewsFixture).map((view) => readView(view.query));
  expect(failed).toMatchObject({
    kind: "list",
    query: "@nextflow.latest-status:* direct:nextflow.run-outcome:failed",
    sort: { field: "size", dir: "desc" },
    columns: [{ kind: "tag", key: "my-core.pipeline" }, { kind: "attribute", key: "error.process" }],
  });
  expect(grouped).toMatchObject({ kind: "group", query: "", key: "my-core.pipeline", order: "size" });
  expect(readView("")).toMatchObject({ kind: "list", query: "", columns: [] });
  expect(readView("q=area:work&group=t:tool&measure=paths")).toMatchObject({ kind: "group", key: "tool", order: "paths" });
  expect(readView("sort=-@task.peak-rss-bytes")).toMatchObject({ kind: "list", sort: { field: "@task.peak-rss-bytes", dir: "desc" } });
});

it("gives no answer for a view it does not read exactly, the older form among them", () => {
  const old = savedViews(viewsFixture)[2];
  expect(readView(old.query)).toBeUndefined();
  // It still opens, as the page reads its address today.
  expect(viewSearch(old.query)).toMatchObject({ view: "paths" });

  for (const address of [
    "view=paths&t.folder.kind=output&group=t:data.genome",
    "view=paths&sort=size-desc",
    "view=paths&sort=a:nextflow.cpu-hours:desc",
    "view=paths&cols=t:tool,size",
    "view=overview&o.q=ext:bam",
    "view=inside",
    "q=%22unclosed",
    "group=tool",
    "group=t:tool&measure=a:nextflow.cpu-hours:sum",
    "group=t:tool&measure=cost",
    "group=t:tool&sort=-size",
    "measure=files",
    "nest=1",
  ]) expect(readView(address), address).toBeUndefined();
});

it("asks a saved view's answer with no attribute column with GET", async () => {
  setGetAddressLimitForTest(MAX_GET_ADDRESS);
  const fetcher = vi.fn(async (_input: string, _init?: RequestInit) => Response.json({ items: [], total: 0, next_cursor: null }));
  vi.stubGlobal("fetch", fetcher);
  try {
    await queryPaths({ ...answerQuery({ pathPrefix: "", storageIDs: ["bk_1"] }, readView("q=area:work&sort=-size&cols=t:tool")!, false)!, limit: 1 });
  } finally {
    vi.unstubAllGlobals();
  }
  expect(fetcher.mock.calls[0]?.[0]).toBe("/api/v1/paths?storage_ids=bk_1&query=area%3Awork&under_path=&strictly_under=true&sort=file_size&direction=desc&item_attributes=&limit=1");
  expect(fetcher.mock.calls[0]?.[1]?.method).toBeUndefined();
});

it("asks one small read for an answer, of the paths inside the location", () => {
  const scope = { pathPrefix: "sigma/", storageIDs: ["bk_1"] };
  expect(answerQuery(scope, readView("q=area:work&sort=-size&cols=t:tool,a:error.process")!, false)).toEqual({
    filter: { storage_ids: ["bk_1"], under_path: "sigma/", strictly_under: true, query: "area:work" },
    sort: "file_size", direction: "desc", item_attributes: ["error.process"], limit: 5,
  });
  expect(answerQuery(scope, readView("sort=-size")!, true)).toMatchObject({ sort: "on_disk" });
  expect(answerQuery({ pathPrefix: "", storageIDs: ["bk_1"] }, readView("group=t:tool&measure=files")!, false)).toEqual({
    filter: { storage_ids: ["bk_1"], under_path: "", strictly_under: true },
    include: ["groups"], group_by: ["tool"], group_sort: "files", group_limit: 6,
  });
  expect(answerQuery({ storageIDs: [] }, readView("")!, false)).toBeNull();
});
