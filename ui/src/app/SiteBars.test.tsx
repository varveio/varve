import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, render, screen, within } from "@testing-library/react";
import { afterEach, expect, it } from "vitest";
import { setSite } from "../api/site";
import { TooltipProvider } from "../components/ui/tooltip";
import { answerRecord } from "../test/v1";
import { SiteFooter, SiteNotice } from "./SiteBars";

afterEach(() => {
  cleanup();
  setSite({});
});

function show() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  answerRecord(client, true);
  return render(<QueryClientProvider client={client}><TooltipProvider><SiteNotice /><SiteFooter /></TooltipProvider></QueryClientProvider>);
}

it("shows nothing without a site file: no notice and no footer row", () => {
  const { container } = show();

  expect(container.innerHTML).toBe("");
  expect(screen.queryByRole("note")).toBeNull();
  expect(screen.queryByRole("contentinfo")).toBeNull();
});

it("shows the notice as a note with its text, its links and its button's link, and the footer's text and links", () => {
  setSite({
    notice: { text: "A public copy of example data.", links: [{ label: "About", url: "https://example.org/about" }], button: { label: "Install", url: "https://example.org/install" } },
    footer: { text: "Hosted by Example.", links: [{ label: "Terms", url: "https://example.org/terms" }, { label: "Source", url: "https://example.org/source" }] },
  });
  show();

  const notice = screen.getByRole("note", { name: "Notice" });
  expect(notice.textContent).toBe("A public copy of example data.AboutInstall");
  // A note is read in its place: it is neither an alert nor a live region.
  expect(screen.queryByRole("alert")).toBeNull();
  expect(notice.getAttribute("aria-live")).toBeNull();
  const noticeLinks = within(within(notice).getByRole("list", { name: "Notice links" })).getAllByRole("link");
  expect(noticeLinks.map((link) => link.getAttribute("href"))).toEqual(["https://example.org/about", "https://example.org/install"]);

  const footer = screen.getByRole("contentinfo");
  expect(footer.textContent).toBe("Hosted by Example.TermsSource");
  const links = within(within(footer).getByRole("list", { name: "Links" })).getAllByRole("link");
  expect(links.map((link) => link.getAttribute("href"))).toEqual(["https://example.org/terms", "https://example.org/source"]);
  for (const link of [...noticeLinks, ...links]) {
    expect(link.getAttribute("rel")).toBe("noopener noreferrer");
    expect(link.getAttribute("target")).toBe("_blank");
    expect(link.tabIndex).toBe(0);
  }
});

it("shows markup in the site file as the text it is", () => {
  const hostile = '<script>window.hacked = true</script><img src=x onerror="window.hacked = true"><b>bold</b>';
  setSite({
    notice: { text: hostile, links: [{ label: hostile, url: "https://example.org/" }] },
    footer: { text: hostile, links: [{ label: hostile, url: "https://example.org/" }] },
  });
  const { container } = show();

  expect(container.querySelector("script, img, b")).toBeNull();
  expect((window as { hacked?: boolean }).hacked).toBeUndefined();
  expect(screen.getByRole("note").textContent).toBe(hostile + hostile);
  expect(screen.getByRole("contentinfo").textContent).toBe(hostile + hostile);
  expect(screen.getAllByRole("link", { name: hostile })).toHaveLength(2);
});
