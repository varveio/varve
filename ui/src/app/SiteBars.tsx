import { Link, useRouterState } from "@tanstack/react-router";
import { Menu } from "lucide-react";
import { useEffect, useState, useSyncExternalStore } from "react";
import { site, type SiteLink } from "../api/site";
import { getConnectionState, subscribeToConnection } from "../api/v1/request";
import { Button } from "../components/ui/button";
import { DropdownMenu, DropdownMenuContent, DropdownMenuLinkItem, DropdownMenuTrigger } from "../components/ui/dropdown-menu";
import { useHomeHref } from "./frame";
import { ReadOnlyBadge, ServerStatus } from "./ServerStatus";
import { VarveLogo } from "./VarveLogo";

/** DOCS_URL is Varve's documentation, which the sidebar and, without one, the top bar link to. */
export const DOCS_URL = "https://varve.io/docs";

/** EXTERNAL opens a link in a new tab without a referrer or an opener. */
const EXTERNAL = { rel: "noopener noreferrer", target: "_blank" } as const;

/** SiteAnchor is one link of the site file, which the server checked: its label as text, opening its address in a new tab. */
function SiteAnchor({ className, link }: { className?: string; link: SiteLink }) {
  return <a className={className} href={link.url} {...EXTERNAL}>{link.label}</a>;
}

/** SiteLinks is a row of the site file's links, named for what they belong to. */
function SiteLinks({ label, links = [] }: { label: string; links?: SiteLink[] }) {
  if (links.length === 0) return null;

  return <ul aria-label={label} className="site-links">
    {links.map((link, index) => <li key={index}><SiteAnchor link={link} /></li>)}
  </ul>;
}

/**
 * SiteNotice is the host's notice as a strip above every page: one line of text, then its links
 * and its button's link at the end of the line. It is a note, not an alert, so it is read in its
 * place. Under the top bar, which carries the links itself, the strip is the text alone.
 */
export function SiteNotice({ textOnly = false }: { textOnly?: boolean }) {
  const notice = site().notice;
  if (!notice) return null;

  return <div aria-label="Notice" className="site-notice" role="note">
    <span className="site-text">{notice.text}</span>
    {!textOnly && <SiteLinks label="Notice links" links={[...notice.links ?? [], ...notice.button ? [notice.button] : []]} />}
  </div>;
}

/** useScrolled says that the page is scrolled from its top, where the top bar casts its shadow. */
function useScrolled() {
  const [scrolled, setScrolled] = useState(false);

  useEffect(() => {
    const read = () => setScrolled(window.scrollY > 0);
    read();
    window.addEventListener("scroll", read, { passive: true });

    return () => window.removeEventListener("scroll", read);
  }, []);

  return scrolled;
}

/**
 * SiteTopBar is the one bar above every page where there is no sidebar, and it stays at the top
 * as the page scrolls under it. At its start: the logo, which opens home, the Read-only badge, and
 * the connection once it is lost. At its end: the Docs link, the notice's links and its button.
 * The style sheet moves the links below 1024 px, and the button below 600 px, into the menu at the
 * bar's end. The notice's text is a strip under the bar, which scrolls away with the page.
 */
export function SiteTopBar() {
  const notice = site().notice;
  const links: SiteLink[] = [{ label: "Docs", url: DOCS_URL }, ...notice?.links ?? []];
  const button = notice?.button;
  const offline = useSyncExternalStore(subscribeToConnection, getConnectionState) === "offline";
  const home = useHomeHref();
  // Home fills in its own search, so a press of the logo there replaces the entry it would repeat.
  const atHome = useRouterState({ select: (state) => state.location.pathname }) === home;

  return <>
    <header className="site-top-bar" data-scrolled={useScrolled() || undefined}>
      <div className="site-top-brand">
        <Link to={home} replace={atHome} aria-label="Varve"><VarveLogo /></Link>
        <ReadOnlyBadge className="site-top-badge" />
        {/* Beside the site's button a phone has no room for the word: the lock says it, with the same name and note. */}
        {button && <ReadOnlyBadge className="site-top-lock" icon />}
        {offline && <ServerStatus />}
      </div>
      <nav aria-label="Site" className="site-top-nav">
        <ul className="site-top-links">
          {links.map((link, index) => <li key={index}><SiteAnchor className="site-top-link" link={link} /></li>)}
        </ul>
        {button && <SiteAnchor className="site-top-button" link={button} />}
      </nav>
      {/* Without anything of the site's, Docs alone always fits and there is no menu. */}
      {links.length > 1 && <DropdownMenu>
        <DropdownMenuTrigger render={<Button aria-label="Menu" className="site-top-menu" size="icon" variant="ghost" />}><Menu aria-hidden /></DropdownMenuTrigger>
        <DropdownMenuContent align="end" className="site-top-popup">
          {links.map((link, index) => <DropdownMenuLinkItem closeOnClick href={link.url} key={index} {...EXTERNAL}>{link.label}</DropdownMenuLinkItem>)}
        </DropdownMenuContent>
      </DropdownMenu>}
    </header>
    <SiteNotice textOnly />
  </>;
}

/** SiteFooter is the row under every page: the host's text and links from the site file, and nothing of Varve's own. */
export function SiteFooter() {
  const footer = site().footer;
  if (!footer) return null;

  return <footer className="site-footer">
    {footer.text && <span className="site-text">{footer.text}</span>}
    <SiteLinks label="Links" links={footer.links} />
  </footer>;
}
