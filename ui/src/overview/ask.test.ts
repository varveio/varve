import { expect, it } from "vitest";
import { pinnedViews } from "../views/model";
import { answerQuery, findCommand, readView, viewSearch } from "./ask";

/** viewsFixture is a storage root's views as the record stores them: in the current form, and one in the older. */
const viewsFixture = {
  "ui.view.failed-runs": JSON.stringify({ title: "Failed runs, largest first", question: "Which runs failed and still hold the most data?", answer: "499 run folders", order: 1, query: "view=paths&q=@nextflow.latest-status:* direct:nextflow.run-outcome:failed&sort=-size&cols=t:my-core.pipeline,a:error.process" }),
  "ui.view.by-pipeline": JSON.stringify({ title: "Where the space goes", note: "Each pipeline's storage.", order: 2, query: "view=paths&group=t:my-core.pipeline&across=t:area" }),
  "ui.view.old-form": JSON.stringify({ title: "Old failed runs", note: "Stored before the query language.", order: 3, query: "view=paths&ahas=nextflow.latest-status&dt.nextflow.run-outcome=failed&sort=size-desc&cols=t:my-core.pipeline,size" }),
};

it("reads a view's question and answer beside its title and note", () => {
  const [failed, grouped] = pinnedViews(viewsFixture);
  expect(failed).toMatchObject({ slug: "failed-runs", question: "Which runs failed and still hold the most data?", answer: "499 run folders" });
  expect(grouped.question).toBeUndefined();
  expect(pinnedViews({ "ui.view.a": JSON.stringify({ title: "A", query: "", question: " ", answer: 3 }) })).toEqual([{ slug: "a", title: "A", query: "" }]);
});

it("reads a view in the current form as a list or a grouping", () => {
  const [failed, grouped] = pinnedViews(viewsFixture).map((view) => readView(view.query));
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
  const old = pinnedViews(viewsFixture)[2];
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

it("writes the varve find command that gives a view's answer", () => {
  const command = (target: string, address: string) => findCommand(target, readView(address)!);
  expect(command("archive:", "view=paths&q=@nextflow.latest-status:* direct:nextflow.run-outcome:failed&sort=-size&cols=t:my-core.pipeline"))
    .toBe("varve find archive: -q '@nextflow.latest-status:* direct:nextflow.run-outcome:failed' --sort size --reverse -L 5");
  expect(command("archive:sigma/", "q=folder.kind:task&sort=-@task.peak-rss-bytes")).toBe("varve find archive:sigma/ -q folder.kind:task --sort @task.peak-rss-bytes --reverse -L 5");
  // The path ascending is the command's own order; a tag named like a built-in word is quoted as the query quotes it, and again for the shell.
  expect(command("archive:", "")).toBe("varve find archive: -L 5");
  expect(command("archive:", "sort=-path")).toBe("varve find archive: --sort path --reverse -L 5");
  expect(command("archive:", "sort=my-core.pipeline")).toBe("varve find archive: --sort my-core.pipeline -L 5");
  expect(command("archive:", "sort=%22size%22")).toBe(`varve find archive: --sort '"size"' -L 5`);
  expect(command("archive:", "group=t:my-core.pipeline&across=t:area")).toBe("varve find archive: --group-by my-core.pipeline --group-limit 6");
  expect(command("archive:", "q=my-core.release-status:superseded&group=t:nextflow.failure&measure=paths"))
    .toBe("varve find archive: -q my-core.release-status:superseded --group-by nextflow.failure --group-sort paths --group-limit 6");
  // A shell reads neither the target nor the query.
  expect(command("archive:my runs/it's/", `q=owner:"o'brien" size:>1GiB`)).toBe(`varve find 'archive:my runs/it'\\''s/' -q 'owner:"o'\\''brien" size:>1GiB' -L 5`);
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
