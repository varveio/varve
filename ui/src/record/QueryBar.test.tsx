import { act, cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { afterEach, expect, it, vi } from "vitest";
import { APIFailure } from "../api/v1/request";
import { QueryBar, queryFault, type QueryFault } from "./QueryBar";
import { tokenizeQuery } from "./query";
import fileGolden from "../../../api/v1/spec/api/usage-query.golden.json";

afterEach(cleanup);

/** renderBar shows the bar over a query it applies to itself, as the page does through the URL. */
function renderBar(initial = "", fault?: QueryFault, population?: "files") {
  const applied: string[] = [];
  const replaced: boolean[] = [];
  const onEditTerm = vi.fn();
  function Harness() {
    const [query, setQuery] = useState(initial);
    return <>
      <input aria-label="Elsewhere" />
      <QueryBar fault={fault} onApply={(text, { replace }) => {
        applied.push(text);
        replaced.push(replace);
        setQuery(text);
      }} onEditTerm={population ? undefined : onEditTerm} population={population} query={query} short={false} />
    </>;
  }
  render(<Harness />);
  return { applied, onEditTerm, replaced };
}

const bar = () => screen.getByTestId("query-bar");
const input = () => screen.getByRole("searchbox", { name: "Search and filter paths" }) as HTMLInputElement;
const pills = () => screen.queryAllByTestId("query-pill");

it("shows one pill for each item of the query and nothing else", () => {
  for (const query of ["", "sigma", "env:prod -owner:* size:>1GiB", "(a OR b) direct:kind:run \"two words\" @x:1"]) {
    renderBar(query);
    const { tokens } = tokenizeQuery(query);
    expect(pills().map((pill) => pill.title)).toEqual(tokens.map((token) => query.slice(token.start, token.end)));
    expect(bar().dataset.state).toBe("pills");
    cleanup();
  }
});

it("names each pill by its key and value, drawn as two spans the pill spaces apart", () => {
  renderBar("folder.kind:output my-core.pipeline:sigma size:>1GiB");
  // A space between them as text would be dropped by the flex body, so there is none.
  const parts = pills().map((pill) => [...pill.querySelector(".query-pill-body")!.childNodes].map((node) => [(node as Element).className, node.textContent]));
  expect(parts).toEqual([
    [["query-pill-key", "folder.kind:"], ["query-pill-value", "output"]],
    [["query-pill-key", "my-core.pipeline:"], ["query-pill-value", "sigma"]],
    [["query-pill-key", "size >"], ["query-pill-value", "1.0 GiB"]],
  ]);
  expect(input().value).toBe("");
  expect(input().placeholder).toBe("");
});

it("opens a term's picker step from its pill, and puts a word in the text with it selected", async () => {
  const user = userEvent.setup();
  const { onEditTerm } = renderBar("env:prod sigma");
  await user.click(screen.getByRole("button", { name: "Edit filter env: prod" }));
  expect(onEditTerm).toHaveBeenCalledOnce();
  await user.click(screen.getByRole("button", { name: "Edit filter \"sigma\"" }));
  expect(bar().dataset.state).toBe("text");
  expect(input().value.slice(input().selectionStart!, input().selectionEnd!)).toBe("sigma");
});

it("cuts one term with its ×, and moves focus to the pill before it", async () => {
  const user = userEvent.setup();
  const { applied } = renderBar("env:prod -stage:tmp size:>1GiB");
  await user.click(screen.getByRole("button", { name: "Remove filter not stage: tmp" }));
  expect(applied).toEqual(["env:prod size:>1GiB"]);
  expect(document.activeElement).toBe(screen.getByRole("button", { name: "Edit filter env: prod" }));
});

it("moves between pills with the arrows and removes one with Backspace", async () => {
  const user = userEvent.setup();
  const { applied } = renderBar("a:1 b:2 c:3");
  const group = screen.getByRole("group", { name: "Filters" });
  expect(within(group).getAllByRole("button", { name: /^Edit filter/ }).map((pill) => pill.tabIndex)).toEqual([0, -1, -1]);
  screen.getByRole("button", { name: "Edit filter a: 1" }).focus();
  await user.keyboard("{ArrowRight}{ArrowRight}");
  expect(document.activeElement).toBe(screen.getByRole("button", { name: "Edit filter c: 3" }));
  await user.keyboard("{ArrowLeft}{Backspace}");
  expect(applied).toEqual(["a:1 c:3"]);
});

it("shows the text on a press in the box, and the pills again on Escape", async () => {
  const user = userEvent.setup();
  const { applied } = renderBar("env:prod");
  fireEvent.mouseDown(bar());
  expect(document.activeElement).toBe(input());
  expect(bar().dataset.state).toBe("text");
  expect(input().value).toBe("env:prod");
  expect(pills()).toEqual([]);
  expect(bar().querySelector(".q-key")!.textContent).toBe("env:");
  await user.keyboard("{Escape}");
  expect(bar().dataset.state).toBe("pills");
  expect(applied).toEqual([]);
  // The keyboard stays in the bar, on its pill.
  expect(document.activeElement).toBe(screen.getByRole("button", { name: "Edit filter env: prod" }));
});

it("keeps a draft that is not whole as text when the bar is left, and says it is not applied", async () => {
  const user = userEvent.setup();
  const { applied } = renderBar();
  await user.type(input(), "env:");
  await user.click(screen.getByRole("textbox", { name: "Elsewhere" }));
  expect(bar().dataset.state).toBe("text");
  expect(input().value).toBe("env:");
  expect(screen.getByText("Not applied")).toBeTruthy();
  expect(applied).toEqual([]);
});

it("applies a whole draft when the bar is left", async () => {
  const user = userEvent.setup();
  const { applied } = renderBar();
  await user.type(input(), "env:prod");
  await user.click(screen.getByRole("textbox", { name: "Elsewhere" }));
  expect(applied).toEqual(["env:prod"]);
  expect(bar().dataset.state).toBe("pills");
});

it("shows a refused query as text with its fault marked, and no pill", () => {
  renderBar("a b OR c", { start: 4, end: 6, message: "OR is not mixed" });
  expect(bar().dataset.state).toBe("text");
  expect(bar().hasAttribute("data-invalid")).toBe(true);
  expect(input().getAttribute("aria-invalid")).toBe("true");
  expect(bar().querySelector(".q-fault")!.textContent).toBe("OR");
  expect(pills()).toEqual([]);
});

it("draws the text state's backdrop with every character of the draft, spaces included", () => {
  for (const [query, fault] of [["folder.kind:output  my-core.pipeline:sigma,omega size:>1GiB -area:work tail ", undefined], ["a b OR c", { start: 4, end: 6, message: "OR is not mixed" }]] as const) {
    renderBar(query, fault);
    fireEvent.mouseDown(bar());
    expect(bar().dataset.state).toBe("text");
    expect(bar().querySelector(".query-backdrop")!.textContent).toBe(input().value);
    expect(input().value).toBe(query);
    cleanup();
  }
});

it("applies a pause in typing once the draft is whole, replacing the entry after the first, and never a trailing join", () => {
  vi.useFakeTimers();
  try {
    const { applied, replaced } = renderBar();
    const typeAndWait = (value: string, wait = 300) => {
      fireEvent.change(input(), { target: { value } });
      act(() => vi.advanceTimersByTime(wait));
    };
    fireEvent.focus(input());
    typeAndWait("a:1", 100);
    expect(applied).toEqual([]);
    act(() => vi.advanceTimersByTime(200));
    expect(applied).toEqual(["a:1"]);
    typeAndWait("a:1 b:2");
    for (const draft of ["a:1 b:2 OR", "a:1 b:2 OR ", "a:1 b:2 AND", "a:1 b:2 (", "a:1 b:2 -"]) typeAndWait(draft, 2000);
    expect(applied).toEqual(["a:1", "a:1 b:2"]);
    expect(replaced).toEqual([false, true]);
    expect(screen.getByText("Enter ↵")).toBeTruthy();
    typeAndWait("a:1 b:2 OR c:3");
    expect(applied.at(-1)).toBe("a:1 b:2 OR c:3");
  } finally {
    vi.useRealTimers();
  }
});

it("focuses the bar on /, but types / in another field", async () => {
  const user = userEvent.setup();
  renderBar();
  await user.keyboard("/");
  expect(document.activeElement).toBe(input());
  expect(input().value).toBe("");
  const elsewhere = screen.getByRole("textbox", { name: "Elsewhere" }) as HTMLInputElement;
  await user.click(elsewhere);
  await user.keyboard("/");
  expect(elsewhere.value).toBe("/");
});

it("takes a pasted link's query, its earlier parameters folded in, and joins pasted lines", async () => {
  const user = userEvent.setup();
  renderBar();
  await user.click(input());
  await user.paste("http://127.0.0.1:8085/s/my-core-archive?view=paths&t.folder.kind=task");
  expect(input().value).toBe("folder.kind:task");
  await user.paste(" a\nb\tc");
  expect(input().value).toBe("folder.kind:task a b c");
});

it("filters files under its own name and example, reads a pasted link's files query, and edits a term in the text", async () => {
  const user = userEvent.setup();
  renderBar("ext:bam env:prod", undefined, "files");
  const field = screen.getByRole("searchbox", { name: "Filter files" }) as HTMLInputElement;
  await user.click(screen.getByRole("button", { name: "Edit filter env: prod" }));
  expect(document.activeElement).toBe(field);
  expect([field.selectionStart, field.selectionEnd]).toEqual([8, 16]);
  await user.clear(field);
  expect(field.placeholder).toBe("Filter files, as env:prod ext:bam modified:<now-90d");
  await user.paste("http://127.0.0.1:8085/s/archive?view=overview&q=%40x%3A1&o.q=ext%3Abam");
  expect(field.value).toBe("ext:bam");
  // A link to Registered paths gives its tag terms; a link with no query, its text.
  await user.clear(field);
  await user.paste("http://127.0.0.1:8085/s/archive?view=paths&q=area%3Aresults%20%40x%3A1");
  expect(field.value).toBe("area:results");
  await user.clear(field);
  await user.paste("https://example.org/?a=1");
  expect(field.value).toBe("https://example.org/?a=1");
  expect(bar().querySelector(".query-population")?.textContent).toBe("Files");
});

it("says a refusal as a sentence, but keeps a field it starts with as written", () => {
  const refusal = (text: string) => queryFault("x", undefined, new APIFailure({ code: "INVALID_REQUEST", message: text, details: {}, request_id: null }, 400))?.message;
  expect(refusal("query: path: is not read for files; the request's path says where to look")).toBe("path: is not read for files; the request's path says where to look");
  expect(refusal("query: size is a built-in field (at character 1)")).toBe("size is a built-in field");
  expect(refusal("query: free text is not read for files; write a condition, as ext:bam")).toBe("Free text is not read for files; write a condition, as ext:bam");
});

it("offers as its files example only terms the server's files grammar accepts", () => {
  renderBar("", undefined, "files");
  const example = (screen.getByRole("searchbox", { name: "Filter files" }) as HTMLInputElement).placeholder.replace(/^Filter files, as /, "");
  // The golden table's offsets are characters; its accepted queries are ASCII, as the example is.
  const accepted = new Set(fileGolden.rows.flatMap((row) => "error" in row ? [] : (row.tokens ?? []).map((token) => row.query.slice(token.start, token.end))));
  const terms = tokenizeQuery(example).tokens.map((token) => example.slice(token.start, token.end));
  expect(terms).toHaveLength(3);
  expect(terms.filter((term) => !accepted.has(term))).toEqual([]);
});

it("follows Back and Forward to a query it applied itself", async () => {
  const user = userEvent.setup();
  let go: (query: string) => void = () => {};
  function Harness() {
    const [query, setQuery] = useState("");
    go = setQuery;
    return <>
      <input aria-label="Elsewhere" />
      <QueryBar onApply={setQuery} query={query} short={false} />
    </>;
  }
  render(<Harness />);
  const field = screen.getByRole("searchbox");
  await user.type(field, "area:results{Enter}");
  await user.type(field, " data.kind:alignments{Enter}");
  await user.click(screen.getByRole("textbox", { name: "Elsewhere" }));
  const pills = () => within(bar()).getAllByTestId("query-pill").map((pill) => pill.title);
  expect(pills()).toEqual(["area:results", "data.kind:alignments"]);

  act(() => go("area:results"));
  expect(pills()).toEqual(["area:results"]);
  act(() => go("area:results data.kind:alignments"));
  expect(bar().dataset.state).toBe("pills");
  expect(pills()).toEqual(["area:results", "data.kind:alignments"]);
  await user.click(field);
  expect((field as HTMLInputElement).value).toBe("area:results data.kind:alignments");
});
