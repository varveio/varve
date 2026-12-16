/** SiteLink is a labeled link to an `https://` address. */
export type SiteLink = { label: string; url: string };

/**
 * Site is what the host of this instance says to its visitors: the `site` member of `/ui/config`,
 * which `varve ui --site FILE` fills from its file, as the server checked and sent it. Every part
 * is shown as text, never as markup.
 */
export type Site = {
  notice?: { text: string; links?: SiteLink[]; button?: SiteLink };
  footer?: { text?: string; links?: SiteLink[] };
  /** The server writes this into the document's title and description; the page does not read it. */
  page?: { title?: string; description?: string };
  read_only?: { controls?: "hide" | "show"; save_message?: string };
};

let current: Site = {};

/** site is this page's site content: empty until the configuration is read, and without a site file. */
export function site(): Site {
  return current;
}

/** setSite keeps the site content the configuration gave; a test sets its own. */
export function setSite(next: Site): void {
  current = next;
}
